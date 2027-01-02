# Pi Chat / Terminal

DevX shows a structured conversation for a connected Pi pane while preserving
its interactive TUI. Chat and Terminal share one Pi process and selected branch.
Other TUIs retain their normal terminal experience.

## Enable it

Run in a DevX tmux pane:

```sh
devx pi
# Resume the latest conversation in this directory:
devx pi --continue
# Or choose a conversation:
devx pi --resume
```

Pi options are forwarded. The launcher honors `pi_mcp.pi_command` and
`pi_mcp.pi_args`, otherwise using `pi` from PATH. It loads an explicit extension
without changing global Pi settings. A compatible pane offers Chat / Terminal;
your selected view is remembered.

Existing Pi processes are not adopted or restarted. Finish their current turn,
exit normally, and resume through `devx pi --continue` in the same directory.
Refresh DevX after updating. Chat displays an update hint when the running
Pi bridge lacks command or editable-queue capabilities; a frontend update alone
cannot hot-reload an already running Pi process. Startup templates can use `devx pi -c` for future
sessions without interrupting existing ones.

## Automatic bridge updates

Web UI changes arrive on refresh. Pi loads its Chat bridge into memory, so
existing connections need one normal exit/resume to adopt the stable updater:
`devx pi --continue`. After that, routine human-owned host bridge updates are
applied automatically without restarting Pi or creating another conversation.

The main DevX web server selects the installed bridge version after binding its
listener. A private publisher lease prevents another running server from
replacing that selection; opening an older desktop app or starting Pi from an older CLI never changes it.
The stable loader checks private, content-addressed modules and replaces only
DevX's handlers/socket. It does not run `/reload` or refresh other Pi extensions.

Updates wait until Pi settles, with no terminal editor draft, blocking dialog,
queued input, pending command, or uncertain receipt. Browser drafts survive the
connection change. Chat shows why an update is waiting, and reconnects to the
same Pi process, selected session and history after replacement. A failed
activation rolls back to the pinned previous bridge; a rejected version is not
retried automatically. Uncertain requests can require a manual resume.

Managed agents and container connections retain explicit manual update behavior.
Updates to Pi itself, the stable loader, or an incompatible bridge protocol may
also require a normal exit/resume. Runtime files stay in the private user config
directory; project files cannot select executable update code.

## Conversation features

- Streamed Markdown, visible tool activity, Thinking / Writing / Working status,
  timestamps and completed-message Copy buttons. Private reasoning is omitted.
- Send and run-bound Stop. While working, queue follow-ups or redirect the
  current turn. Queued follow-ups are durably held by DevX until Pi settles;
  expand Queued messages to edit or remove them before they start. Edits and
  removals are bound to an item version, so a race cannot change another input.
  Attached files are retained when editing text. Redirects use Pi's native
  input API immediately and cannot be edited after admission.
- Stop pauses the DevX follow-up queue. Resume queue explicitly when ready.
  Native messages queued in Terminal remain managed there; DevX never clears
  or rebuilds Pi's queue. A connection restart preserves unresolved queued
  drafts as uncertain, without replaying them. Check Terminal before explicitly
  dismissing an uncertain item. An edit that loses a race remains available
  to copy back to the composer.
- Type `/` or open Commands to discover extension commands, skills and prompt
  templates. Suggestions rank command-name prefixes first. Use ↑/↓ to select,
  Tab or Enter to complete, or tap a suggestion; completing never sends. Escape
  dismisses suggestions. Full descriptions and usage remain visible while
  entering arguments. Pi's public catalog does not expose extension argument
  completion callbacks; these remain available in Terminal. Native builtins:
  `/help`, `/session`, `/name`, `/compact`, `/new`,
  `/model`, `/thinking`. Other builtins are labeled for Terminal; unknown slash
  commands are never silently sent as ordinary model prompts.
- Answer standard Pi confirm, select and text-input questions inline. Browser
  and TUI share the same question; the first answer wins. Custom extension
  editors/widgets and authentication remain in Terminal.
- Run `/mcp reconnect [server]` from Chat when Pi advertises the MCP command.
  Omitting the server lets Pi choose a sole/preferred server or ask through the
  shared selection prompt. Native command notifications appear as persistent
  command-result entries, including reconnect failures. These entries are shown
  in Chat history but excluded from model context. A brief “Sent /name” under
  the composer clears itself. It means the command was dispatched, not that it
  completed: Pi's public command API is asynchronous. If `/compact`, `/model`,
  `/name` or `/thinking` fails after that, the error appears in Chat history.
  Only commands that answer directly, such as `/help` and `/session`, show a
  result to dismiss.
  Notifications from unrelated Terminal commands and model turns are not copied.
  Notification attribution expires after two minutes or the first informational/
  error result (intermediate warnings can precede it). Submission receipts remain
  stable when a later result arrives.
  Bare `/mcp`, login/logout and unsupported MCP arguments are rejected in Chat
  with a Terminal instruction; Chat does not emulate arbitrary extension widgets.
- Sent messages render Markdown, including tables, lists, headings and fenced code.
  Copy retains the original source. Wide tables scroll within the message, with
  a persistent horizontal control and a hint that stays in place. The same
  control appears in Markdown artifact previews. It supports dragging, touch,
  arrow/Page keys and Home/End; fitting tables omit the extra controls.
- Agent Library file links in completed Pi responses appear in a per-response
  gallery. Images, HTML, PDF and Markdown open in the fullscreen viewer with
  arrows and a thumbnail strip. The DevX host must be signed in using the
  default `al` CLI profile. Credentials stay on the host; previews are limited
  to 32 MB and use pinned revisions. HTML scripts and external resources are
  blocked, so interactive reports or remotely hosted images may be incomplete.
- **Last response ↑** appears when the start of the newest agent response is
  above the visible area, and jumps to it. **Jump to latest ↓** returns to the end.
- Select model and thinking level from session settings.
- Add images and text files with the attachment picker or paste/drop. Images
  require a model supporting image input: PNG/JPEG/GIF/WebP, up to four images,
  1 MiB each and 2 MiB total. Text/Markdown/JSON: up to four files, 64 KiB each,
  128 KiB total. Large camera images need resizing before attachment. Files are
  supplied as user content; filenames never become executable paths.
- Load earlier selected-branch messages and search loaded history. Search does
  not claim to cover unloaded history. Compaction or a new branch invalidates
  cached pages.

The latest snapshot contains up to 200 messages, 64 KiB per user/assistant
message, 8 KiB per tool result and a bounded serialized size. Truncation is
labeled. Terminal and Pi's stored session retain the original conversation.
Snapshots coalesce token updates at up to four times per second.

## Reconnect and delivery

Reconnection rediscovers the current Pi identity and replaces visible state
from authoritative snapshots. Closing the browser does not stop Pi or create
another agent. Commands have unique IDs and durable receipts. Ambiguous results
are reconciled by receipt, never automatically resent. Queued-input acceptance
means admission to Pi's input pipeline; extensions may handle or transform it.

Attachment drafts are retained until confirmed admission. The browser checks
that recovery state can be saved before sending. Storage failure blocks sending
with an explicit error. A delayed Stop cannot interrupt a later run.

## Voice dictation

The web Chat composer has a microphone for both Pi and Antigravity. To turn it
on, give DevX an OpenAI API key and restart `devx web`. Either put it in your own
`~/.config/devx/config.yaml`:

```yaml
dictation_api_key: "sk-..."
```

or set `DEVX_DICTATION_API_KEY` in the environment of `devx web`. A key in a
project's `.devx/config.yaml` is ignored. Without a key there is no microphone.

Tap the microphone and allow access. A live waveform and the words so far appear.
Text already in the box stays above them, and dictation only adds to it: at the
caret, or after selected text. Then:

- **↑** finishes and sends straight away (or queues / redirects while the agent works).
- **■** finishes and puts the text in the draft at the caret, for review.
- **×** or Esc discards the recording. If words were heard, **Restore text** under the
  box puts them in the draft, until you edit it or dictate again.

With a keyboard, **⌥D** (Alt+D) does the same. Tap it to start and again to
finish, or hold it to talk and let go to finish. The text goes to the draft, never
straight to the agent. To use other keys, open the **+** menu, click **Shortcut** and
press them; Delete turns it off. Each browser remembers its own.

Recording stops by itself after ten minutes, with a countdown for the last 30
seconds. It also stops when the page is hidden or a dialog covers it. Each plays a
short sound. Opening
another session finishes the recording too. The text goes to that conversation's
draft. If a message cannot be sent when the transcript arrives, or the connection
breaks, the words heard so far stay in the draft.

Choose how to clean up in the recording bar, or before you start in the **+** menu.
Each browser remembers the choice:

- **As spoken** (the default) keeps the words as they were heard.
- **Fix names** corrects names that sound like something else ("Div X" for DevX).
  A model lists misheard names, and DevX replaces only words that look like a name
  in the conversation or one of your projects, never a "not" or a number.
- **Tidy** also takes out fillers, stutters and taken-back words ("five, no wait,
  ten"), and fixes punctuation. It is told to leave your wording and sentences
  alone otherwise. It reads the text around the cursor, so that new words can carry
  on a sentence without a stray capital or full stop. That text itself never changes.

A model can get something wrong, so cleaned up text always goes to the draft for
you to read and send. **↑** is there only for words as spoken. A note says when a
"no" or "not" was added or dropped. **Use my exact words** under the box puts the
spoken text back until you edit it or what is before it, or dictate again.

Both send OpenAI a list of names as soon as recording starts: your project names, and
up to 100 names and file names found in the last 12,000 bytes of messages and your
draft. The messages themselves are not sent. **Tidy** also sends up to 600 characters
of your draft before the cursor and 200 after it. Tool output and subagent reports are not
searched. Credentials in common forms are removed first, but no filter finds them
all: use **As spoken** in a conversation that shows secrets, chosen before you start.
**Fix names** uses `gpt-6-luna` and **Tidy** uses `gpt-6.1-terra`. If cleaning up fails,
or you choose **Use as spoken** while waiting, you get the plain transcript.

The new session box has the same microphone. There **↑** finishes and starts the
session, **■** puts the text in the prompt, and Esc discards only the recording.

Audio streams through DevX to OpenAI's `gpt-live-transcribe` as you speak and is
billed to that key. DevX keeps it in memory only and never gives the key to the
browser. Cancelling cannot recall audio already sent. At most 30 recordings can
start per minute.

Browsers allow the microphone only on HTTPS or localhost. A reverse proxy must
pass WebSocket upgrades for `/api/dictation/live`. The native desktop app, Terminal
view and Pilot (sessions on other workers) do not have dictation.

## Managed agents and containers

New MCP-managed launches expose **read-only Chat** alongside existing agent
controls. A broker in the same Pi process validates agent identity and current
lease for every read. Chat cannot send, stop, answer questions or change models
for managed agents, including during takeover. Existing running agents need a
normal later relaunch to gain this capability; updating DevX does not restart them.

Docker and Gatepost sessions can launch `devx pi` from a dedicated **host tmux
pane**. The host wrapper runs Pi in the verified container workspace. Pi must be
installed in the image. Session templates recognize a simple `devx pi` pane and
use this host wrapper; custom environment/cwd preludes are rejected explicitly
when they cannot be preserved. Other container panes keep their existing paths.

Container identity is pinned to the full container ID, session instance,
workspace mount and pane. Reusing a container name cannot reconnect an old chat.
The authenticated registry/socket stays private inside the container; a fixed
stdio helper carries requests without exposing credentials to the browser.

## Native desktop

The shared UI also uses a native fixed-route request/event transport when Wails
bindings are present. Credentials stay native. Browser sessions retain HTTP/SSE.
Desktop verification and any remaining limitations are recorded in the feature's
proof-of-work report.

## Identity and runtime files

Host registry files live under `<worktree>/.devx/pi-chat/`; private Unix sockets
carry authenticated requests. Reads reject insecure or symlinked registry data.
Discovery and commands validate session creation/instance, selected pane, Pi
session and launch identity. Returning to a shell disconnects the chat.

Launchers exclude `/.devx/pi-chat/` in Git's local `info/exclude`. Private receipt journals
contain hashes and receipts rather than a duplicate transcript. Separate private
queue files retain unsent message text and attachments for recovery; they use
mode 0600 and the same local runtime exclusion. Do not remove
runtime files while Pi is running. Browser APIs use DevX's authenticated boundary.

## Verification

```sh
GOTOOLCHAIN=go1.26.9 go test -race ./...
cd web/app && npm test && npm run test:ui && npm run build
# Real interactive Pi + browser integration, isolated from user sessions:
DEVX_PI_CHAT_BROWSER_E2E=1 GOTOOLCHAIN=go1.26.9 go test -race ./web -run TestPiChatRealPiE2E -count=1 -v
DEVX_PI_CHAT_EXPANDED_E2E=1 GOTOOLCHAIN=go1.26.9 go test -race ./web -run TestPiChatRealPiE2E -count=1 -v
```

The integration uses a real Pi process with deterministic local fixtures.
Desktop Chromium phone viewports do not establish physical-device keyboard or
OS-level tab-eviction behavior. Container transport tests use a real isolated
Docker container and a simulated provider; managed read-only tests use real Pi.

## Subagent activity

Chat has a **Subagents** strip below its header. Open it to see agent tasks,
status, current tools, progress, models and activity times. Background agents stay
visible while the parent is idle; finished and failed work remains available in
the conversation. The panel is read-only; use Terminal for subagent controls.

The bridge observes the installed `pi-subagents` public event-bus status API
(`ping` and `status` only), with exact parent-session binding. Foreground tool
updates and conversation history provide a fallback for structured subagent
results. Other TUIs retain their existing Terminal experience. Providers without
structured status show an honest unavailable state. Disconnected or timed-out
status retains last-known activity with a delayed indicator.

The projection is bounded to 64 rows and allowlisted metadata. It never reads
child transcript files or exposes private session paths or reasoning. Counts use
the provider's active total with fresh foreground activity as a lower bound; workflow wrappers and completion
notifications are reconciled with their child rows. New conversations clear the
previous conversation's activity. The observer is bundled into the immutable
bridge runtime, so existing stable-loader sessions receive it at a safe idle
boundary after installation. Refresh the browser for the UI.

## Model picker

Tap the model name in Chat to open the compact picker. The provider rail filters
available models; search looks across all providers. Choose a model row and an
Effort level, then use **Apply settings** while Pi is idle. Only the levels the
chosen model supports are offered. Opening the picker makes Pi read its model
settings again, so changes to `models.json` need no restart. Browsing and dismissal
never apply a draft. The current model is labelled separately from the staged
choice. Provider and model availability comes directly from Pi's catalog; no
unsupported model-age or default labels are invented. This UI-only update arrives
on browser refresh, without restarting Pi.

The picker shows the actual running Pi version when its public version export is
available. Older or unresolvable hosts explicitly show “Version unavailable”.
Provider marks are bundled SVG logos with a generic icon for custom providers;
no external image requests are needed. Effort and Apply share a compact footer row.

Generic Claude family names are enriched with the version explicitly present in
the matching model ID (for example, `claude-sonnet-5-5` displays **Claude Sonnet
5.5**). The picker, current-model header and search use this same label. Existing
versioned names and custom aliases are preserved; versionless IDs are never
assigned an invented version. Commands continue to use the exact original ID.

## Sent image previews

Images in user messages appear as thumbnails. Tap one to open the image viewer;
use Previous/Next or arrow keys for multiple images and Escape or Close to return
to the thumbnail. Text, timestamps and text-copy controls retain their behavior.
Image-only sends are supported. Unavailable previews offer a read-only Retry.

Previews also work after reload/reconnect and in earlier loaded history. The
bridge projects image metadata separately from image bytes; authenticated reads
are pinned to the exact Pi instance, conversation, branch generation, message and
image index. Browsers lazy-load previews into a bounded memory-only cache and
release them on identity changes. No image bytes are added to SSE snapshots.
Human, managed read-only, native desktop and container image reads use the same
identity checks. Managed viewers still cannot upload or control Pi.

Supported previews are PNG, JPEG, GIF and WebP up to 2 MiB each, from the first
eight original image parts of a user message. Unsupported or oversized historical
images retain the text fallback. Stable-loader Pi sessions receive this bridge
update at a safe idle boundary; refresh DevX for the frontend.

## Subagent attention notices

Structured `subagent_control_notice` messages render as compact cards with the
agent, reported status, concise signal and available turn/token/tool counts.
Tool-duration summaries describe the activity at the time of the notice; elapsed
time does not establish that an agent is stuck. Supervisor questions remain
visible. **Details** preserves the original diagnostics and recovery guidance;
Copy retains the full original text. **View subagents** opens the read-only
activity panel without executing a command.

Only the exact producer type and supported structured event metadata opt into
this presentation. Ordinary assistant/user quotes, unknown custom types and
unsupported events retain their existing text rendering. Cards also survive
reload and earlier-history pagination; Terminal and the underlying Pi messages
remain unchanged.

## Subagent results

Displayed `subagent-notify` completions and failures use the same card layout.
Single results show the reported outcome, elapsed time and a bounded result
preview when the producer format can be matched safely. Grouped results list
each agent and outcome. Mixed, paused, stopped, partial and unknown outcomes stay
explicit. Unresolved watchdog findings and omitted diagnostics prevent a clean
success presentation. Continuation messages point to Details without presenting
raw commands as actions. Silent producer messages remain hidden.

Full original notices and outputs remain available in Details and Copy. Outcome
badges come from structured metadata, never from a raw heading that happens to
say “completed”. Grouped output text is not guessed into individual agents.

## Table output

Markdown pipe tables render as aligned headers and cells, including inline
formatting, code and escaped pipes. Wide tables scroll horizontally within the
message. Fenced code stays code. Clearly delimited ASCII, Unicode box and
space-aligned tables preserve their original spacing in monospace; raw tool
output also retains columns without wrapping. Ambiguous prose is not guessed
into a table.

Parsing is bounded to 64 columns, 512 semantic rows and 4096 cells. Malformed or
over-budget table content falls back to preformatted text without silently
removing data. Copy continues to return the original message text.

## Compact chat toolbar

Chat uses a 52px toolbar for connection status, model/version, subagent activity
and search. Provider details stay in the picker and model tooltip. Narrow panes
use compact subagent icons/counts; the activity panel retains full descriptions.
Below 360px, a non-live or needs-you state adds a 36px status strip (88px total).
The layout follows the chat pane width, including split views. Buttons retain
44px touch targets, and embedded Chat uses the parent Chat/Terminal switch.
Search replaces the toolbar content and opens results over the transcript;
Escape closes it and returns focus to Search.

## Provider identity and prompt history

The model picker displays the literal Pi provider ID alongside the friendly
name. For example, Anthropic is `anthropic` and Anthropic CLI is `anthropic-cli`.
Provider buttons have identifying tooltips, and cross-provider search results
include each model's provider ID. Pi owns each provider's routing and credentials.

In the composer, Up on the first visual line recalls older prompt text. Down on
the last visual line moves forward; moving past the newest restores the draft.
Escape also restores the draft. Editing a recalled prompt starts a new draft.
Selections, modified arrow keys, IME composition and slash-command selection
keep their normal behavior. Recall loads text without sending it or adding files.

On touch screens, open **+ → Prompt history** to select a prompt. The list includes
loaded user prompts and accepted client submissions, including queued follow-ups.
History is local to this browser and scoped to the Pi conversation. The list
provides Clear history and Remember prompt history controls; the remember setting
is shared with the terminal composer's local history preference. Disabling it
removes saved history. Read-only conversations allow inspection without recall.

## Compact links

HTTP(S) URLs in sent and received messages become compact clickable links with
icons. ToneClone, MyStoryMates, CroutonCreations, Nibit and Agent Library use
bundled service favicons and concise labels; Agent Library artifact links retain
their full hash route while displaying a short artifact reference. Explicit
Markdown link labels stay as authored. Code spans and fenced code remain literal.

The composer displays compact URL tokens inline with editable text. Pasted URLs
compact immediately; typed URLs compact after a delimiter or blur, while IME
composition and code regions remain literal. Tap a token for Open link, Edit URL,
Copy URL and Remove link. Enter on a selected token edits its raw destination;
Enter commits the edit and Escape cancels it. Modifier-click opens the link.
Copy/cut, Send, queues and prompt history serialize the original text, including
complete paths, queries, fragments and line breaks. There is no separate preview
row. Empty drafts keep compact controls alongside the input; when text is
present, the editor spans the card above an Add/action row. Buttons use 36px
visuals inside 44px touch targets, with accessible Send/Stop/Queue/Redirect labels.
The editor remains mounted while this layout changes. Editor undo/redo handles
token paste, edits and deletion. Explicit prompt
recall and conversation changes start a fresh editor undo history.

Other sites use a compact host/path label and attempt an anonymous browser
request for the origin's `/favicon.ico`, without a referrer or the target URL's
path/query. A globe remains visible while loading and when loading is blocked or
fails. Local/private-address links use the globe directly. No server-side URL
fetching or third-party favicon lookup is involved. All links open in a new tab.

### Artifact gallery

The Artifacts column defaults to a compact list. Its header view toggle enables
thumbnail browsing and remembers the choice locally; list selection keeps the
inline preview, and thumbnail cards can open the fullscreen gallery.

Registered DevX artifact links in Chat render as thumbnail cards. Click a card
for a fullscreen preview, then use the arrows or thumbnail strip to browse.
The toolbar gallery button stays available in long conversations; the collapsible
Artifacts shelf also includes session files that were never linked in a message.
Image previews support fit/actual size and horizontal swipes; videos keep native
playback controls. Text and sandboxed documents have previews; unsupported files
retain Open and Download. Escape or browser Back closes the viewer. When focus
is inside a sandboxed document, use the visible Close button or browser Back.

The gallery refreshes while Chat is visible and when returning to the app. URLs
must match a registered artifact on the current origin; ordinary external URLs
remain links. Both absolute URLs and `/sessions/.../artifacts/...` references are
recognized. Bot references to registered `.artifacts/...` paths in prose or
inline code also get cards; fenced examples and unregistered filenames do not.
Absolute filesystem paths are left literal because the client cannot verify
which worktree they belong to.
Thumbnails currently load original media lazily rather than a
separate server-generated thumbnail. Large screenshots/recordings can use more
bandwidth; documents use file-type cards rather than generated page thumbnails.

GitHub links use a bundled official white favicon and compact `org/repo` labels.
Pull requests show `org/repo / PR #123`, issues show `org/repo / Issue #123`,
and commits show a short hash. These labels also appear in inline draft tokens;
the full URL, query and fragment are preserved for opening, copying and sending.
Explicit Markdown link titles are retained. Only canonical GitHub hosts receive
this formatting; lookalike hosts and nonstandard ports stay visibly distinct.

Agent Library file previews use the same gallery on web and desktop. On desktop,
**Open** launches the original Agent Library page in your default browser.
**Download** also opens that page and explains the handoff, because the native
Save dialog currently supports local DevX artifacts only. Browser/PWA downloads
continue to download the file directly through the authenticated DevX proxy.

Agent Library credential-backed previews currently require a macOS or Linux DevX
host. Windows hosts fail closed because the saved CLI credential file's privacy
cannot be verified through Unix permission bits; Windows ACL validation is not
implemented. The original Agent Library links remain available in the browser.
