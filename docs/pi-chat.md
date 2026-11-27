# Pi Chat / Terminal vertical slice

DevX can show a structured web conversation for an explicitly connected Pi
pane while keeping the interactive Pi TUI available. Both views use **one Pi
process and the same selected conversation branch**. Other terminals and TUIs
keep their existing behavior.

## Opt in

Build/install the branch's DevX binary, then run this inside an existing,
human-owned host DevX session's tmux pane:

```sh
devx pi
# Or resume your existing Pi conversation:
devx pi --continue
# Pi options are forwarded:
devx pi --model anthropic-cli/claude-opus-5-5
```

Open that session in DevX Web. A compatible connected pane offers **Chat** and
**Terminal**. New Pi connections open in Chat; an explicit view choice is
remembered. Selecting a shell or another TUI returns to the regular terminal.
Existing Pi processes are not restarted or adopted automatically.

To enable Chat on an existing Pi conversation, wait for its turn to finish,
exit Pi normally, then run `devx pi --continue` in the same DevX tmux pane and
working directory. This resumes the most recent conversation in that directory;
use `devx pi --resume` to choose a particular older session instead. Refresh
DevX Web to discover the connection. MCP-managed agents are not supported by
this launcher yet.

The launcher honors `pi_mcp.pi_command` and `pi_mcp.pi_args` and otherwise runs
`pi` from PATH. It adds an explicit extension without changing Pi's settings,
providers, tools or global extension discovery. Stop Pi normally to disconnect.

## Behavior and limits

- Chat shows selected-branch history, streamed assistant text, tool activity and
  visible custom messages. Completed messages are reconstructed from Pi; full
  snapshots replace the browser's state after reconnect, avoiding replay
  duplicates. Context-compaction and branch-summary entries are labeled.
- A live activity row above the composer shows Thinking, Writing or Working,
  with active tool names. Thinking is shown only when Pi emits a thinking
  event; reasoning text is never displayed. Idle and disconnected sessions
  hide the activity row, while input prompts use the existing Terminal banner.
- Responses update live from Pi snapshots (up to four times per second), with
  a streaming marker while connected. Completed user and assistant messages
  offer Copy, preserving the original Markdown text, and show Pi's actual
  timestamp in your local timezone. Historical messages without timestamps
  omit the time. Clipboard failures offer a manual selection hint.
- Send admits text only while Pi is idle, with no queued input, open UI prompt or
  unsent terminal editor text. This slice does not provide busy-time steering,
  attachments or a model picker. Slash commands and custom widgets use Terminal.
- A web Send has a unique request ID. The bridge records it before delivery and
  confirms it when that input reaches a user message. Node async context keeps
  correlation intact if a Pi extension transforms the prompt.
- An interrupted request is reconciled by its original ID. An unknown outcome
  is never automatically resent. Check Terminal before intentionally repeating
  uncertain input. Stop is bound to a particular run, so a delayed click cannot
  interrupt a later run.
- Blocking extension prompts are surfaced as a need for terminal input. Their
  custom interfaces still run in the real TUI.
- This initial implementation supports human-owned host sessions. Container and
  MCP-managed agent sessions retain their terminal experience; the launcher
  rejects them instead of changing an automation lease or resuming a second Pi.
- The displayed transcript is bounded to the newest 200 messages, 64 KiB of
  UTF-8 text per user/assistant message and 8 KiB per tool message, with an
  overall serialized limit. Shortened output is explicitly labeled; shortened
  user/assistant messages offer Copy visible text. The full Pi session remains
  available in Terminal.

## Transport and identity

The extension advertises a private registry at
`<worktree>/.devx/pi-chat/<pane-number>.json` and serves an authenticated Unix
socket. Socket credentials stay on the server and are not returned to browsers.
Registry reads reject symlinks. Discovery and every command validate the DevX
session instance/creation time, active pane in the selected window, Pi session
and launch identity. A pane returning to its shell cannot keep accepting chat
commands. All browser APIs use DevX's existing authenticated web boundary.

SSE sends authoritative snapshots. The Go bridge checks for changes every
250 ms, coalescing token events. Closing/backgrounding the browser does not
stop Pi. Reconnection re-discovers the current capability and reconstructs the
latest output; it does not launch another agent or replay commands.

Private command journals contain hashes and receipts, not a second transcript.
They are scoped to a launch. Do not delete registry/journal files while that
Pi is running. Normal `.devx/` worktree cleanup removes them with the session.

## Verification

The feature has unit tests for bridge state/receipts, API binding/security and
frontend state, plus a real interactive Pi end-to-end fixture using the local
`devx-faux` model. The fixture uses a private tmux socket and fake configuration;
it does not prompt or interrupt the owner's agents.

```sh
# Run bridge and API checks (Node and Pi/tmux needed for full coverage):
GOTOOLCHAIN=go1.26.9 go test -race ./pichat ./web
# Execute the actual launcher/resume and Pi integration fixtures explicitly:
GOTOOLCHAIN=go1.26.9 go test -race ./cmd -run TestPiChatLauncherE2E -count=1 -v
GOTOOLCHAIN=go1.26.9 go test -race ./web -run TestPiChatRealPiE2E -count=1 -v
# Run browser coverage:
cd web/app && npm test && npm run test:ui
```

The optional browser-to-Go-to-Pi path is exercised with
`DEVX_PI_CHAT_BROWSER_E2E=1` when the frontend assets and Playwright Chromium
are installed. Real iOS keyboard and OS-level tab eviction still require device
validation; desktop Chromium's phone viewport does not establish those claims.
