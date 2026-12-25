#!/usr/bin/env python3
"""Make DevX session templates start the session's chosen agent
({{yamlQuote .AgentCommand}}) instead of a hard-coded Pi command.

    scripts/migrate-agent-template.py [--apply] [TEMPLATE...]

With no TEMPLATE arguments it scans ~/projects/*/.devx/session.yaml.tmpl and
~/.config/devx/session.yaml.tmpl. Without --apply it only prints the diff.

For the window whose pane runs `devx pi -c`, `pi -c` or `cd X && ...pi -c`:
- If the window's shell_command_before is only `cd ...` and
  `export SESSION_NAME=...`, the pane is replaced in place and the window is
  renamed to {{.AgentName}} when it was named after the agent (pi/agent/chat/
  claude/codex).
- Otherwise a dedicated agent window (cd + SESSION_NAME only) is inserted
  first, and the old pane becomes `exec bash -i`, keeping that window's
  exports/setup. Container targets run `devx pi` as a host wrapper that
  refuses other preludes, so the agent pane must have a minimal prelude.

Other agent windows (for example a second "codex" window) are left alone.
Requires a DevX build with agent templates (devx session create --agent).
"""
import difflib
import glob
import os
import re
import sys

AGENT = "{{yamlQuote .AgentCommand}}"
PANE = re.compile(
    r"""^(?P<indent>\s*-\s+)(?P<q>['"]?)(?P<cd>cd\s+(?P<dir>\S+)\s+&&\s+)?(?:devx\s+)?pi\s+(?:-c|--continue)(?P=q)\s*$"""
)
WINDOW = re.compile(r"^(?P<indent>\s*)-\s+window_name:\s*(?P<name>.*?)\s*$")
SIMPLE_BEFORE = re.compile(r"""^(cd\s+\S+|export\s+SESSION_NAME=\S+)$""")
AGENT_NAMES = {"pi", "agent", "chat", "claude", "codex", "agy", "ai"}


def windows(lines):
    """(start, end) line ranges of each window under `windows:`."""
    starts = [i for i, l in enumerate(lines) if WINDOW.match(l)]
    out = []
    for n, s in enumerate(starts):
        indent = len(WINDOW.match(lines[s]).group("indent"))
        e = starts[n + 1] if n + 1 < len(starts) else len(lines)
        # A window ends at the next line indented at or above its "- " (e.g. a new top-level key).
        for j in range(s + 1, e):
            l = lines[j]
            if l.strip() and not l.strip().startswith("#") and len(l) - len(l.lstrip()) <= indent and not WINDOW.match(l):
                e = j
                break
        out.append((s, e))
    return out


def before_entries(block):
    entries, inb, ind = [], False, None
    for l in block:
        s = l.strip()
        if s.startswith("shell_command_before:"):
            inb, ind = True, None
            continue
        if inb:
            if not s or s.startswith("#"):
                continue
            if s.startswith("- "):
                entries.append(s[2:].strip().strip("'\""))
            else:
                inb = False
    return entries


CODEX_PANE = re.compile(r"""^\s*-\s+['"]?codex resume --last \|\| codex['"]?\s*$""")


def guard_codex_window(text):
    """Wrap a separate `codex` window in {{if ne .AgentName "codex"}} so a
    session whose agent is Codex doesn't start it twice."""
    if 'ne .AgentName "codex"' in text:
        return text
    lines = text.split("\n")
    for s, e in windows(lines):
        m = WINDOW.match(lines[s])
        if m.group("name").strip("'\"") != "codex" or not any(CODEX_PANE.match(l) for l in lines[s:e]):
            continue
        while e > s and not lines[e - 1].strip():
            e -= 1
        ind = m.group("indent")
        lines.insert(e, ind + "{{- end}}")
        lines.insert(s, ind + '{{- if ne .AgentName "codex"}}')
        lines.insert(s, ind + "# Extra Codex window, skipped when Codex is already the session agent.")
        return "\n".join(lines)
    return text


def migrate(text):
    out, mode = _migrate(text)
    if mode and not mode.startswith("unsupported"):
        out = guard_codex_window(out)
    return out, mode


def _migrate(text):
    lines = text.splitlines(keepends=True)
    bare = [l.rstrip("\r\n") for l in lines]
    for s, e in windows(bare):
        pane_idx = next((i for i in range(s, e) if PANE.match(bare[i])), None)
        if pane_idx is None:
            continue
        m = PANE.match(bare[pane_idx])
        nl = lines[pane_idx][len(bare[pane_idx]):] or "\n"
        before = before_entries(bare[s:e])
        win = WINDOW.match(bare[s])
        if m.group("cd") and m.group("dir") not in ("{{.Path}}", "{{ .Path }}"):
            # The agent window always starts in {{.Path}}; don't silently move
            # an agent that ran in a subdirectory.
            return text, "unsupported: pane cds to " + m.group("dir")
        if not m.group("cd") and all(SIMPLE_BEFORE.match(b) for b in before):
            lines[pane_idx] = f"{m.group('indent')}{AGENT}{nl}"
            if win.group("name").strip("'\"").lower() in AGENT_NAMES:
                lines[s] = f"{win.group('indent')}- window_name: {{{{.AgentName}}}}{nl}"
            return "".join(lines), "in-place"
        # Dedicated agent window first; the old pane becomes a shell.
        ind = win.group("indent")
        sub = ind + "  "
        lines[pane_idx] = f"{m.group('indent')}exec bash -i{nl}"
        # The old window no longer runs an agent; don't leave it named after one.
        if win.group("name").strip("'\"").lower() in AGENT_NAMES:
            taken = {WINDOW.match(bare[x]).group("name").strip("'\"") for x, _ in windows(bare)}
            new = "shell" if "shell" not in taken else "env-shell"
            lines[s] = f"{win.group('indent')}- window_name: {new}{nl}"
        block = (
            f"{ind}# Agent pane: runs the agent picked at session creation (devx session create\n"
            f"{ind}# --agent / the New Session form; default_agent in config; Pi by default).\n"
            f"{ind}# Keep shell_command_before to cd + SESSION_NAME: container targets run devx pi\n"
            f"{ind}# as a host wrapper and refuse any other prelude. Port/host vars are in the\n"
            f"{ind}# session's .envrc (source it, or use direnv).\n"
            f"{ind}- window_name: {{{{.AgentName}}}}\n"
            f"{sub}layout: tiled\n"
            f"{sub}shell_command_before:\n"
            f"{sub}  - cd {{{{.Path}}}}\n"
            f"{sub}  - export SESSION_NAME={{{{.Name}}}}\n"
            f"{sub}panes:\n"
            f"{sub}  - {AGENT}\n"
            "\n"
        )
        first = windows(bare)[0][0]
        # Keep any comment lines that sit directly above the first window with it.
        lines.insert(first, block)
        return "".join(lines), "agent-window"
    return text, None


def main(argv):
    apply = "--apply" in argv
    paths = [a for a in argv if not a.startswith("--")]
    if not paths:
        home = os.path.expanduser("~")
        paths = sorted(glob.glob(os.path.join(home, "projects", "*", ".devx", "session.yaml.tmpl")))
        paths.append(os.path.join(home, ".config", "devx", "session.yaml.tmpl"))
    total = 0
    for path in paths:
        if not os.path.isfile(path):
            continue
        with open(path, encoding="utf-8") as f:
            before = f.read()
        if "AgentCommand" in before:
            continue
        after, mode = migrate(before)
        if not mode:
            print(f"skip (no Pi pane): {path}", file=sys.stderr)
            continue
        if mode.startswith("unsupported"):
            print(f"skip ({mode}; migrate by hand): {path}", file=sys.stderr)
            continue
        total += 1
        print(f"# {path}: {mode}", file=sys.stderr)
        sys.stdout.writelines(difflib.unified_diff(before.splitlines(True), after.splitlines(True), path, path, n=1))
        if apply:
            with open(path, "w", encoding="utf-8") as f:
                f.write(after)
    print(f"{'migrated' if apply else 'would migrate'} {total} template(s)", file=sys.stderr)


if __name__ == "__main__":
    main(sys.argv[1:])
