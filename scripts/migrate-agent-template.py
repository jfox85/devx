#!/usr/bin/env python3
"""Replace hard-coded agent pane commands in DevX session templates with the
session's chosen agent ({{yamlQuote .AgentCommand}}).

    scripts/migrate-agent-template.py [--apply] [TEMPLATE...]

With no TEMPLATE arguments it scans ~/projects/*/.devx/session.yaml.tmpl and
~/.config/devx/session.yaml.tmpl. Without --apply it only prints the diff.

Only whole pane entries are replaced, quoted or not:
    - devx pi -c           - 'devx pi -c'          - pi -c
    - cd {{.Path}} && devx pi -c      (the cd prefix is kept)
Other agent windows (for example a second "codex" window) are left alone.

Requires a DevX build with agent templates (devx session create --agent):
older builds render {{.AgentCommand}} as "<no value>".
"""
import difflib
import glob
import os
import re
import sys

AGENT = "{{yamlQuote .AgentCommand}}"
# "- " list item, optional quote, optional "cd X && ", the Pi command, same quote.
PANE = re.compile(
    r"""^(?P<indent>\s*-\s+)(?P<q>['"]?)(?P<cd>cd\s+(?P<dir>\S+)\s+&&\s+)?(?:devx\s+)?pi\s+(?:-c|--continue)(?P=q)\s*$"""
)
# A template action inside the cd target ({{.Path}}) becomes a printf argument.
ACTION = re.compile(r"^\{\{\s*(\.[A-Za-z]+)\s*\}\}$")


def migrate(text):
    out = []
    changed = 0
    for line in text.splitlines(keepends=True):
        body = line.rstrip("\r\n")
        end = line[len(body):]
        m = PANE.match(body)
        if not m:
            out.append(line)
            continue
        changed += 1
        if m.group("cd"):
            # Keep the cd; quote the whole pane as one YAML scalar via the template.
            d = m.group("dir")
            a = ACTION.match(d)
            target = a.group(1) if a else '"' + d.replace("\\", "\\\\").replace('"', '\\"') + '"'
            out.append(f"{m.group('indent')}{{{{yamlQuote (printf \"cd %s && %s\" {target} .AgentCommand)}}}}{end}")
        else:
            out.append(f"{m.group('indent')}{AGENT}{end}")
    return "".join(out), changed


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
        after, n = migrate(before)
        if not n:
            print(f"skip (no Pi pane): {path}", file=sys.stderr)
            continue
        total += 1
        sys.stdout.writelines(difflib.unified_diff(before.splitlines(True), after.splitlines(True), path, path, n=0))
        if apply:
            with open(path, "w", encoding="utf-8") as f:
                f.write(after)
    print(f"{'migrated' if apply else 'would migrate'} {total} template(s)", file=sys.stderr)


if __name__ == "__main__":
    main(sys.argv[1:])
