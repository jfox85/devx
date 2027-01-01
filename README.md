# devx

**Develop multiple features in parallel with instant switching and zero port conflicts.**

devx is a terminal-based development environment manager that makes it trivial to work on multiple features simultaneously. Each session gets its own git worktree, unique ports, HTTP hostnames via Caddy, and tmux session—all managed through an interactive TUI or CLI.

Browse all your sessions at a glance, see their real-time status, and switch between them instantly. No more stashing changes, juggling ports, or losing context. Just lightweight, isolated environments that spin up in seconds.

Built on battle-tested open tools (tmuxp, Caddy, direnv) with powerful configuration options—use the defaults or customize every detail.

![devx TUI demo](screenshots/tui-final.gif)

DevX works on a single host without a central service. With the optional [session directory](docs/session-directory.md), DevX Web can show sessions from several machines in the same list. Filter by location or open a session on its own worker.

## Features

### Terminal Interface
- **Interactive TUI**: Browse all sessions, see real-time tmux previews, and manage everything with keyboard shortcuts
- **Live Session Preview**: Watch your tmux sessions update in real-time without attaching
- **Attention Flags**: Mark sessions that need review (perfect for AI coding workflows)
- **Quick Switching**: Jump between sessions instantly—no stashing, no context loss

### Parallel Development
- **Git Worktrees**: Each session is an isolated worktree with its own branch
- **Zero Port Conflicts**: Automatic unique port allocation per session
- **HTTP Hostnames**: Caddy integration gives each service a `.localhost` domain (e.g., `http://my-feature-api.localhost`)
- **Environment Variables**: Auto-generated `.envrc` files with ports and hostnames for each session

### Developer Experience
- **tmux Integration**: Pre-configured sessions with customizable layouts via tmuxp templates
- **Editor Integration**: Press **e** in the TUI to open the selected session in your editor
- **Bootstrap Files**: Copy setup files (`.env.example`, scripts) into each new worktree automatically
- **Cleanup Commands**: Run teardown scripts (Docker cleanup, database drops) when removing sessions

### Configuration & Reliability
- **Project-Level Config**: Team-shareable `.devx/` configs that override global settings
- **Caddy Health Monitoring**: Automatic route verification and repair
- **Dependency Checking**: Validates required tools with installation guidance
- **Fully Customizable**: Built on open tools (tmuxp, Caddy, direnv)—configure or replace any part

## Documentation versions

This README documents **v0.4.0**. Homebrew, `go install ...@latest`, the
universal installer, and direct release downloads install the latest published
release; they do not install unreleased changes from `main`.

- Check `devx version` and use the README at that release tag:
  [v0.4.0](https://github.com/jfox85/devx/blob/v0.4.0/README.md) or
  [v0.3.0](https://github.com/jfox85/devx/blob/v0.3.0/README.md).
  Version v0.3.0 does not have `devx artifact`, `devx agent`, or `devx ask`.
- To work on unreleased changes, [build from source](#build-from-source) from
  `main`. A development build is not a published release.

## Dependencies

### Core worktrees
- **Git**: For worktree management
- **Go 1.25+**: For building the tool (Go 1.26.9+ recommended; older toolchains compile in known standard-library vulnerabilities)

### Optional features
- **tmux and tmuxp**: Required for persistent terminal sessions, but optional for
  worktree creation. macOS does not bundle tmux. On macOS, install with
  `brew install tmux pipx`, `pipx ensurepath`, and `pipx install tmuxp`, then start
  a new shell so pipx's app directory is on PATH. On Linux, install tmux and pipx
  with your distribution's package manager, then run the same two pipx commands
  and start a new shell. See the [pipx installation guide](https://pipx.pypa.io/latest/how-to/install-pipx.html).
- **direnv**: For automatic environment variable loading (`brew install direnv`).
- **Caddy**: For local proxy routing (`brew install caddy`). Set `disable_caddy: true`
  in your config when you only need worktrees and ports.

Run `devx check` to see what is available. Git is the core requirement; the checker
lists terminal and routing tools as optional and explains which features use them.

## Installation

### Homebrew (macOS & Linux)

```bash
brew tap jfox85/homebrew-devx
brew install devx
```

### go install (requires Go 1.25+; Go 1.26.9+ recommended)

```bash
go install github.com/jfox85/devx@latest
```

`go install pkg@version` builds with your local Go toolchain (the module's `toolchain` line is ignored), so use Go 1.26.9 or newer to pick up current standard-library security fixes. Homebrew and release binaries are already built with the pinned toolchain.

### Universal install script

```bash
curl -fsSL https://raw.githubusercontent.com/jfox85/devx/main/install/install.sh | bash
```

Set `DEVX_INSTALL_DIR` or `DEVX_VERSION` to customize the installation:

```bash
curl -fsSL https://raw.githubusercontent.com/jfox85/devx/main/install/install.sh \
  | DEVX_INSTALL_DIR=$HOME/.local/bin DEVX_VERSION=v1.2.3 bash
```

### Direct binary download

Download the appropriate archive from the [releases page](https://github.com/jfox85/devx/releases), extract it, and move the
`devx` binary into your `PATH`.

### Build from source

```bash
git clone https://github.com/jfox85/devx
cd devx
make build
# Move to your PATH, e.g.:
mv devx /usr/local/bin/
```

**Alternative build targets:**
```bash
# Development build (no version info)
make dev

# Install directly to GOPATH/bin
make install

# Build manually without Makefile
go build -o devx main.go
```

**Reproducible local install (recommended for day-to-day use):**
```bash
# Build origin/main in a clean throwaway worktree and install to GOPATH/bin
make install-local
# Also rebuild and install /Applications/DevX.app (quit the app first)
scripts/install-local.sh --app
# Build a specific pushed ref instead of origin/main
scripts/install-local.sh --ref v1.2.3
```
`install-local` builds only commits that exist on the remote. Your
uncommitted edits never reach the installed binary. It verifies that
`devx version` reports the commit it built and keeps the previous binary
as `devx.previous`. Restart any running `devx web` afterwards.

`--app` signs DevX.app with a stable identity so that folder-access
permissions you grant once (e.g. Documents) survive rebuilds. By default it
reuses the identity that signed the currently installed app, if that identity
is in your keychain. To choose one explicitly, set `DEVX_CODESIGN_IDENTITY` to
a code-signing identity (`security find-identity -v -p codesigning`). With no
identity available, the app is ad-hoc signed and macOS may ask again after
each rebuild. If the app swap fails, the previous `DevX.app` is restored
automatically; it is also kept as `DevX.app.previous`.

## Quick Start

1. **Initialize configuration**:
   ```bash
   devx config init
   ```
   In v0.4.0 and newer, this creates `~/.config/devx/config.yaml` and
   `session.yaml.tmpl`, preserving any existing files. Use `devx --config PATH config init`
   for a different config destination. On v0.3.0, initialization creates only the
   template; create `config.yaml` from the [global config example](#global-configuration)
   before copying it into a project.

2. **Navigate to your Git repository and create a session**:
   ```bash
   cd /path/to/your/project
   devx session create feature-branch
   ```
   For a minimal setup without tmux/tmuxp, set `disable_caddy: true` in
   `~/.config/devx/config.yaml` and run:
   ```bash
   devx session create feature-branch --no-tmux
   ```
   The worktree and ports are usable immediately. After installing terminal
   dependencies, open the existing session with `devx session attach feature-branch`.

3. **This will**:
   - Create a Git worktree at `.worktrees/feature-branch`
   - Allocate unique ports for your services
   - Generate `.envrc` with environment variables
   - Generate `.tmuxp.yaml` with session configuration
   - Launch a tmux session (if tmux/tmuxp available)
   - Create HTTP routes via Caddy (if enabled and available)

## Configuration

### Project-Level Configuration

devx supports project-level configuration that takes precedence over global settings. This is perfect for team projects or repositories with specific requirements.

**Create a project-level config:**
```bash
# In your project root
mkdir .devx
cp ~/.config/devx/config.yaml .devx/config.yaml
# Edit .devx/config.yaml as needed
```

**Project-level files:**
- `.devx/config.yaml` - Project-specific configuration
- `.devx/session.yaml.tmpl` - Project-specific tmux template

**Configuration Discovery:**
devx walks up the directory tree looking for a `.devx` directory, starting from your current working directory. If found, it uses project-level configs first, then falls back to global configs.

**Benefits:**
- Team projects can share consistent devx configuration
- Different projects can have different port configurations
- Custom tmux templates per project

All projects share `~/.config/devx/sessions.json`. **`devx session clear` applies to all listed projects.** It archives retained artifacts, skips project cleanup scripts and syncs routes after the batch. External and locked worktrees require individual attention. Failed sessions stay registered. `--force` skips confirmation only. Use `devx session rm NAME` for individual removal.

### Global Configuration

Global configuration is stored in `~/.config/devx/config.yaml`:

```yaml
basedomain: localhost
caddy_api: http://localhost:2019
tmuxp_template: ~/.config/devx/session.yaml.tmpl
disable_caddy: false
editor: ""  # Uses VISUAL or EDITOR env vars if empty
ports:
  - ui
  - api
bootstrap_files:  # Files to copy from project root to each new worktree
  - .env.example
  - scripts/setup.sh
  - config/local.json
cleanup_command: ""  # Command to run when removing sessions (optional)
```

### View Configuration
```bash
devx config view
```

### Update Configuration
```bash
# Set individual values
devx config set basedomain "dev.local"
devx config set caddy_api "http://localhost:2020"

# Configure services
devx config set ports "ui,api,database,cache"
# or with JSON array
devx config set ports '["ui", "api", "database"]'

# Disable Caddy integration
devx config set disable_caddy true

# Configure preferred editor
devx config set editor "cursor"
devx config set editor "code"  # VS Code
devx config set editor "nvim"  # Neovim
```

Set [bootstrap files](#bootstrap-files) and the [cleanup command](#cleanup-command)
in YAML. The `config set` command accepts only `basedomain`, `caddy_api`,
`tmuxp_template`, `ports`, `disable_caddy` and `editor`.

### Environment Variable Overrides

Use the `DEVX_` prefix to override ordinary settings. Owner-only settings, such as agent launch policy, come from the owner config file.

```bash
DEVX_BASEDOMAIN=custom.local devx config view
```

### Coding agent per session

Session templates can leave the agent pane to DevX instead of hard-coding a command:

```yaml
  - window_name: {{.AgentName}}
    shell_command_before:
      - cd {{.Path}}
      - export SESSION_NAME={{.Name}}
    panes:
      - {{yamlQuote .AgentCommand}}
```

Pick the agent when creating a session (`--agent`, the **agent** menu in the web
New Session form, or Tab in the TUI create view). `--yolo` (or "skip permission
prompts") starts it without permission prompts where the agent has such a mode.

| Agent | Command | `--yolo` adds |
| --- | --- | --- |
| `pi` (default) | `devx pi -c` | (none) |
| `agy` | `devx agy -c` | `--dangerously-skip-permissions` |
| `agy-chat` | `devx agy chat -c` | `--dangerously-skip-permissions` |
| `codex` | `codex resume --last \|\| codex` | `--dangerously-bypass-approvals-and-sandbox` |
| `claude` | `claude -c \|\| claude` | `--dangerously-skip-permissions` |

Every command continues the worktree's latest conversation, or starts a new one.
Choose a default with `default_agent: codex` (project or global config). Agent
commands can only be changed in the owner's `~/.config/devx/config.yaml`, never
in a project config:

```yaml
default_agent: pi
agents:
  pi:
    command: pi -c                # override a built-in
  opencode:                       # add one
    label: OpenCode
    command: opencode
    yolo_command: opencode --yolo
```

`scripts/migrate-agent-template.py [--apply]` rewrites `devx pi -c` / `pi -c` panes in
existing templates to `{{yamlQuote .AgentCommand}}`. Without `--apply` it only prints the diff.

#### Antigravity (agy)

`devx agy [agy options]` runs agy in the current session and adds two things:

- It trusts the session worktree for that run only (agy `--settings`, never saved),
  so new worktrees skip agy's folder-trust prompt.
- It installs DevX hooks into `~/.gemini/config/hooks.json` (`devx agy init-hooks`
  does the same by hand). The session is flagged "agy is waiting for your input"
  when agy finishes a turn, and "agy has a question for you" when it asks. The
  flag clears when the next turn starts. agy permission prompts have no hook, so
  in the terminal UI they are not flagged; under `devx agy chat` the chat bridge
  flags them as "agy needs your permission".

`devx agy chat [-c] [--dangerously-skip-permissions]` (agent `agy-chat`) runs agy
behind the web and desktop Chat view instead of the terminal UI. The pane runs
`agy acp` (Agent Client Protocol) through a small Node bridge that serves the same
local API as Pi Chat. You get streamed replies, tool calls, permission prompts
(Allow/Deny in the chat, shown as "Needs you"), Stop, the model picker, `/mode
<default|accept-edits|auto|plan>`, `/new`, and agy's own slash commands. `-c`
reopens the worktree's latest agy conversation, history included. Only one process
owns the conversation at a time: press `t` in the pane to switch to the agy
terminal UI on the same conversation, and quit it to return to Chat. Press `q` to
quit. Chat needs Node.js on PATH. It works for host sessions only; container
sessions run the agy terminal UI instead. While agy works, pick what a new message
does: **Queue follow-up** holds it until the turn ends (you can edit or remove it
under Queued messages), and **Redirect now** hands it to agy mid-turn. A tool
call already under way still finishes, and agy may start one more before it reacts. Stop, a failed turn or a restart pauses the
queue; press Resume queue to go on. Pi-only features (thinking-level picker,
subagents panel) are hidden for agy. Choose the model's
effort level by picking a High, Medium or Low model. To switch models, click the
model name at the top of the chat; it lists everything `agy models` does, Claude
models included. The chat keeps that model when it is reopened.

Local file links in chat replies (agy writes `[plan.md](file:///…)`) open in the
chat's file viewer and show as preview cards under the reply, alongside DevX
artifacts and Agent Library links. Only files inside the session worktree, or
agy's folder for the current conversation (plans, walkthroughs, screenshots),
can be previewed. Hidden paths such as `.git`, `.env` and `.devx` never are, except
DevX artifacts (`.artifacts`) and agy's generated output (`.system_generated`).

### Review artifacts in Chat

In web or desktop Chat, open a DevX artifact or Agent Library preview. Choose
**Mark up & reply** on an image to draw with the pen, ellipse or arrow. Use Move
and zoom for details. Other previews support **Reply about this** for notes.
Drawing requires a chat that accepts image attachments.

**Add to draft** collects a note and, if you drew, a marked copy. The original
stays unchanged. Browse more files to collect feedback, then close the viewer
to edit or remove notes and write a general message. Only Send (or Queue)
submits the turn. References identify the DevX file or Agent Library revision;
marked copies count toward Chat’s four-image, 2 MiB combined limit.

## Gatepost target

DevX can launch a session behind Gatepost with:

```bash
devx session create my-session --target gatepost
```

The first runtime is `docker-mitmproxy`: DevX starts an agent container on an internal-only network plus a Gatepost proxy container with egress. Gatepost owns policy, secret injection, event ingestion, smart evaluation, and audit logs; DevX stores only the capability metadata needed for lifecycle, bypass, and links.

Useful user-global config (`~/.config/devx/config.yaml`; executable Gatepost commands are intentionally not trusted from project `.devx/config.yaml`):

```yaml
web_secret_token: "..."              # required for `devx web`
dictation_api_key: "sk-..."          # optional OpenAI key: voice dictation in web Chat
gatepost:
  agent_image: gatepost-pi-agent:latest
  # Prefer packaged commands when available:
  logs_command: gatepost-logs
  provider_bootstrap_command: gatepost-provider-bootstrap
  # Source checkout fallback for local development:
  root: /path/to/gatepost-checkout
  # Optional: use real Pi auth while testing with a temporary HOME.
  auth_home: ~/.pi-auth-home
  # Comma-separated readiness gate. For the full Pi/subscription setup,
  # fail session creation unless all expected providers registered.
  required_providers: anthropic-oauth,codex-oauth,openai-key
```

Provider credentials are registered from the host into Gatepost; the agent receives placeholders only. Credentials can come from the Gatepost provider bootstrap helper or host env (`OPENAI_API_KEY`, `GEMINI_API_KEY`, `CLIPROXYAPI_API_KEY`). Session metadata records the provider bootstrap mode, registered providers, and warnings so partial provider readiness is visible. The initial policy broadly allows common AI provider destinations and sends unknown traffic to smart evaluation. Gatepost Logs are linked from the DevX web UI and shown in TUI session details via the DevX web redirect.

Emergency host-side controls:

```bash
devx session gatepost bypass <session>
devx session gatepost enforce <session>
```

These commands mutate Docker network attachment from the host/orchestrator side; the agent does not receive the Gatepost control token or Docker socket.

## Usage

### Terminal User Interface (TUI)

Launch the interactive TUI to browse and manage sessions:

```bash
devx
```

**TUI Features:**
- **Session Browser**: Navigate sessions with arrow keys or vim bindings (j/k); sessions default to recent activity order
- **Pinned Sessions**: Press `*` to pin/unpin the selected session in a global section
- **Session Views**: Press `v` to switch between recent activity and project-grouped ordering; the TUI preference is stored in user-local UI state
- **Live Preview**: View tmux session content in real-time
- **Attention Flags**: Visual indicators (🔔) for sessions needing attention
- **Quick Actions**: 
  - `Enter`: Attach to selected session
  - `c`: Create new session
  - `r`: Remove selected session
  - `*`: Pin or unpin selected session
  - `v`: Switch Recent / Projects view
  - `?`: Toggle help
  - `q`: Quit

**Attention Flags in TUI:**
- Flagged sessions appear with a bell icon (🔔) and are sorted to the top
- Preview pane shows attention banner with reason and timestamp
- Flags are automatically cleared when you attach to a session

### Session Management

#### Create a Session
```bash
# Create with default/configured ports
devx session create my-feature

# Create with custom ports (legacy)
devx session create my-feature --fe-port 8080 --api-port 8081

# Create without launching tmux
devx session create my-feature --no-tmux

# Handle existing worktree conflicts
devx session create my-feature --detach
```

#### List Sessions
```bash
# View all active sessions with status
devx session list

# Example output:
# NAME               BRANCH             PORTS                    HOSTS                               STATUS
# feature-auth       feature-auth       WEB:3000,API:3001       ui.localhost,api.localhost         tmux:attached,editor:running
# hotfix-bug         hotfix-bug         WEB:3002,API:3003       ui.localhost,api.localhost         tmux:detached,editor:stopped
```

#### Agent Session Context and Asks
```bash
# Print agent-friendly metadata for all sessions, including paths, branches,
# git dirty/clean state, service ports, and local URLs.
devx session context --json

# Ask another session a question. By default this creates a pending approval
# request under ~/.config/devx/asks.
devx ask backend "What API endpoint should the frontend use?"

# Approve or deny pending asks from the CLI. The TUI and web/desktop app also
# surface pending asks as explicit approval prompts.
devx ask pending
devx ask approve req_abc123
devx ask approve req_abc123 --always  # remember this requester/target pair
devx ask deny req_abc123
```

Responder execution is opt-in via the owner config `~/.config/devx/config.yaml`
(or `--config`). The responder runs a local command, so its settings are read
**only** from that file: a project `.devx/config.yaml` and `DEVX_*`
environment variables cannot enable it, change its mode or choose its
command. On macOS and Linux the file must also be owned by you and not
group/world-writable; Windows has no such ownership check, so there the file's
ACL is what protects it. An unreadable or invalid `agent_responder` section
disables the responder.

```yaml
agent_responder:
  enabled: true
  mode: approval # none | approval | always
  command: pi
  args: ["--print", "--no-session", "@{{.PromptFile}}"]
  timeout: 5m
  read_only: true # prompt instruction only; not a filesystem sandbox
```

#### Attach to Session
```bash
# Attach to the session, recreating its tmux environment if needed
devx session attach my-feature
```

#### Recover After a Crash or Reboot
Worktrees, session metadata and Pi conversations survive a crash; only the tmux
server and the processes in it are lost. `devx session recover` brings them back:

```bash
# See what would be recovered (changes nothing)
devx session recover --dry-run

# Recreate missing tmux sessions (from .tmuxp.yaml) and relaunch crashed
# managed Pi agents (same conversation) for sessions active in the last 24h
devx session recover

# Widen the window, or pick sessions explicitly
devx session recover --since 72h
devx session recover my-feature other-feature
devx session recover --all
```

Running tmux sessions are never killed or modified (crashed agents inside them
are still relaunched), and a session whose `-web` viewer survived is skipped
rather than started twice. Managed agents are relaunched only when their Pi and
its tmux pane are confirmed gone and Pi was last seen within `--since`; a Pi that
exited while its pane stayed open is skipped unless you pass `--include-exited`,
and adopted agents must be re-adopted by hand. `--dry-run` changes no session, agent or task state.
Recreating a session runs its `.tmuxp.yaml` just like `devx session attach`, so
check the dry run before `--all`. Prefer this over tmux-resurrect for DevX
sessions: a restored session with the same name makes DevX skip its template.

#### Remove Session
```bash
# Clean up session completely
devx session rm my-feature

# This removes:
# - tmux session
# - Caddy HTTP routes
# - Git worktree
# - Session metadata
```

An agent you have asked to close its own session runs this as its last step:

```bash
devx session close                 # remove this session once the turn ends
devx session close --unpushed-ok   # its commits were squash-merged
devx session close --cancel
```

It refuses while there are uncommitted or untracked files, commits no remote
has, checked-out submodules, or a handoff or review request you have not dealt
with. Ignored files are not checked. The branch is kept. A new prompt after the turn ends, or an agent
that stops on a question or an error, cancels it. If the checks fail later or
the removal goes wrong, the session is flagged; details are in
`~/.config/devx/session-close.log`. Container and MCP-managed sessions cannot
close themselves. Codex does not report its turns, so its session is removed a
few seconds after the command and a new prompt does not cancel it.

When the session open in the web UI is removed this way or by `devx session
rm`, the UI opens the top of **Needs you**, or goes back to the session list if
nothing is waiting.

#### Session Attention Flags

Mark sessions for attention (perfect for Claude Code integration):

```bash
# Flag a session with a reason
devx session flag my-feature "Ready for review"

# Flag without a reason
devx session flag my-feature

# Unflag a session
devx session flag my-feature --clear

# Force flag even if it's the current session
devx session flag my-feature "Force flag" --force

# Say why (agent hooks): turn_finished, question, permission, error, artifact, review or manual
devx session flag my-feature "Rebase onto main first?" --kind question --force

# Record that the session's agent started a turn, or stopped without needing you
devx session flag my-feature --working
devx session flag my-feature --idle

# File a session as Done (keeps the worktree, branch and tmux session), or reopen it
devx session done my-feature
devx session done my-feature --reopen

# Hide a session until a time; a question, permission request, error or new prompt wakes it early
devx session snooze my-feature --for 2h
devx session snooze my-feature --until 2026-01-05T09:00:00-08:00
devx session snooze my-feature --wake

# Show, or turn off, continuing by itself when the agent's provider quota comes back
devx session auto-resume my-feature
devx session auto-resume my-feature off

# Block until agents stop working; the exit code says how (0 finished, 2 blocked, 3 failed, 4 never started, 124 timed out)
devx session wait worker-1 worker-2 --timeout 20m
# Right after sending a prompt: wait for the new turn, ignoring what the last one left behind
devx session wait worker-1 --start-within 30s --json

# File finished sessions as Done: PR merged or closed, or quiet for 7 days
devx session auto-done --dry-run
devx session auto-done --idle-days 14
devx session done my-feature --auto never   # never file this one automatically

# Sessions whose worktree folder was deleted
devx session prune --missing --dry-run
devx session prune --missing
```

### Handing off a side task

```bash
devx handoff --title "Put docs behind Cloudflare Access" --project scratch prompt.md
```

An agent runs this when something comes up that is worth doing but does not
belong in its session. It saves the prompt, with a suggested project, agent,
model and target, and flags the session **Handoff ready**. **The agent that
wrote it keeps running**, and nothing starts by itself. In the web UI, **review**
on the session's row (or **review and start** on the artifact) opens the start
box filled in; change anything, then start. The new session records where the
prompt came from, and the handoff can be started again with another model.

The start box shows the prompt, project, agent and model (Pi's enabled models, or
your agy account's models for Antigravity host sessions; `devx session create
--model` does the same). Until you pick a project yourself, it
follows a single project named in the prompt (by alias or display name; links and
paths don't count, and neither do "devx" and projects without a worktree). When
that finds none or several and dictation has a key (`dictation_api_key` or
`DEVX_DICTATION_API_KEY`), DevX asks OpenAI's `gpt-6-luna` decision model once you
stop typing for 1.5 seconds, go on to another field or press start. That
sends the first 2,000 characters of the prompt, and each project's
name, description and last eight session titles, with credentials in common forms
removed; `project_guess: off` in your own config (or `DEVX_PROJECT_GUESS=off`, which
wins over the config) turns it off. If the model is not
sure either, the box stays on the last project used. Session type, branch name and
permission prompts are under **advanced**. The model applies to the first
launch; after that the conversation keeps whatever model it is on.

For Pi, the model picker also sets the **Effort**, offering only the levels the
chosen model supports (`devx session create --model <provider/model> --effort
high` does the same). The default comes from `modelThinkingLevels` or
`defaultThinkingLevel` in Pi's `settings.json`. In an open chat, change it by
clicking the model name. A model that Pi's `models.json` declares with
`"reasoning": false` has no effort to change, and Pi sends none.

Paste or drop images and text files in the start box, or add them with **+**,
to send them with the first prompt. (In the desktop app only images can be
dropped; add text files with **+**.) The limits are those of an open Pi chat: up to four images
(PNG, JPEG, GIF, WebP; 1 MiB each, 2 MiB in total) and four text files (64 KiB
each, 128 KiB in total). If DevX can't send the prompt itself (Claude or Codex,
for example), the prompt waiting in the composer lists the paths of the saved
files (except in Docker sessions, which can't read them; DevX asks you to add
them again). They are kept in `~/.devx/uploads/<session>` until the session is removed.

A session whose worktree folder was deleted (after a merge, say) can't open a
terminal. `devx session prune --missing` removes those that have nothing left
to lose: the branch is gone, or every commit on it is on the main branch (a
fully merged local branch is deleted too). Those whose branch still has
unmerged commits, or exists only on GitHub, are listed and kept. Opening one
in the web UI shows what is left, with **Restore worktree** (recreate it from
the branch) and **Remove session** (asks again when the branch has work).

`devx session auto-done` files a session on the Done shelf when its pull
request was merged or closed after the session's last activity (looked up
with `gh`; PRs from forks are ignored), or when nothing has happened in it for
`--idle-days`. Activity is an agent turn, a flag, opening the session, a
commit in its worktree, or reopening or waking it by hand. Nothing is deleted,
and a new prompt or flag reopens it. Sessions that are pinned, snoozed,
working, waiting on you, or set to `--auto never` are left alone; an open pull
request keeps a session however quiet it is, and if `gh` cannot check a
repository its sessions are left alone that run. The web sidebar shows why a session was filed, with a **keep**
button that reopens it and keeps it out of automatic filing. With `auto_done:
on` in the config, `devx web` runs this every six hours (`dry-run` only logs
what it would file).

When a Pi or Antigravity chat stops because its provider's quota ran out,
`devx web` reads the reset time from the error, waits until a minute after it
and sends the agent "Please continue". The sidebar shows the time, with a
button to leave that session stopped (`devx session auto-resume <name> off`
does the same). `auto_resume: off` in your own config turns it off everywhere.
DevX sends one message per error. If the error names no reset time it tries
after 15 minutes and doubles the wait each time; after five tries in a row
that hit the limit again it stops and flags the session. Messages you had
queued wait too: DevX resumes the queue instead of sending its own message,
unless you sent something else first; then the queue is yours to resume. It
does not continue a session that is filed Done, has moved on since the error,
has a queue you paused or a draft in Pi's terminal, or whose quota came back
more than 12 hours ago. An agent started before this version needs its chat
connection updated for the queue to wait, and Pi for its errors to be
recognised at all: `devx web` updates an idle Pi by itself, except in
containers; restart `devx agy chat`. An `agy` chat that restarts before DevX
has seen its error (it looks every minute) stays stopped. A container's chat is
looked at only while its session is flagged with an error, so a plain Docker
session usually is not continued. Errors that ask for payment are left to
you, and so are agents without a DevX chat to send to: the `agy` terminal UI
and agents managed through `devx mcp pi`. `devx web` has to be running and the
Mac awake; a resume that came due in the meantime is sent when they are back.

`done_command` in your own config file (`~/.config/devx/config.yaml`, or
`done_commands: {<project alias>: ...}` for one project) runs in the worktree
whenever a session is filed Done, for example
`docker compose stop` or `rm -rf node_modules/.cache` to free resources while
keeping the worktree. It gets the same variables as `cleanup_command` plus
`DEVX_DONE_REASON`, and is stopped after two minutes. From the web UI it runs
once the five-second Undo has passed (about 16 seconds), and not at all if
the filing was undone; stopping `devx web` cancels it. Filing a session that
is already filed does not run it again. Container and local-only sessions are
skipped, and a failing command leaves the session filed. Like agent commands,
it is never read from a project's `.devx/config.yaml`, so a cloned repository
cannot choose a command DevX runs on its own.

With `--start-within`, only a turn or flag newer than the wait counts, so a
wait that begins before the agent has reported its turn start does not return
the previous turn's result. In `--json` output each result has `"ended"`:
`false` means it is not how a turn ended (the wait was cut short by `--any` or
the timeout, or no turn started in time) and the state is only the last one
seen. When no turn starts within `--start-within`, the wait exits 4 rather
than 0. Claude Code cannot say why it stopped, so a Claude agent waiting on a
permission or a question reads as `finished`.

**Attention Flag Features:**
- Visual indicators in TUI and session list
- The web sidebar lists flagged sessions under **Needs you**, with running, agent-created and Done sessions on collapsed shelves
- Attaching to or opening a session clears a finished turn or a new artifact; a question, permission request or review request stays, marked seen, until it is answered or cleared
- A new artifact marks a session unread where it sits; it does not move it to **Needs you**
- **Mark done**, **Dismiss** and **Snooze** in the web sidebar can be undone for five seconds (longer while the pointer or keyboard focus is on the Undo bar, up to 13 seconds; the server keeps an undo for 15). Taken from the keyboard, focus moves to Undo, which ignores the key that took the action until it is let go; undoing Done puts back the pin and any open question, and undoing Snooze puts back an earlier snooze or a Done filing. Only the latest action on a session can be undone
- **Snooze** moves a session to a Snoozed shelf until the time you pick. A finished turn or new artifact waits there as unread; a question, permission request or error raised after you snoozed brings the session back at once. One that was already open when you snoozed stays hidden
- Agents report turn start and end through their hooks: Antigravity (`devx agy init-hooks`), Claude Code (`devx claude init-hooks`, which now also installs a `UserPromptSubmit` hook; run it again in projects set up earlier) and Pi (a Pi extension that calls `devx session flag`)
- A question or review request is not replaced by a finished turn, a new artifact or a manual flag; only a newer question, permission request or error replaces it. A permission request also gives way to a finished turn, since an agent cannot finish while it still waits to be allowed something. `devx session flag` says so when it did not record a flag for this reason
- A review request that a question, permission request or error took the place of is kept behind it and comes back when that is answered, cleared or dismissed. Filing the session Done closes both
- Without `--kind`, the reasons existing hooks send ("Claude Done", "… is waiting for your input") are recognised; any other text is a manual flag
- A flag without `--kind` cannot be raised from inside the session itself (use `--force` to override); a flag with `--kind` always is, since that is an agent reporting how its turn ended
- Clearing, dismissing, snoozing and filing a session are not activity: they do not reset the idle clock used for cleanup
- `devx claude init-hooks` changes only DevX's own three hooks in `.claude/settings.local.json`. Everything else in the file is written back as it was: other hook events, matchers, timeouts, `env`, permissions and any setting DevX does not know. `--dry-run` shows the exact file it would write
- Timestamps track when flags were set
- Flags are sorted to the top in TUI

#### Bootstrap Files

Automatically copy files from your project root to each new worktree. Perfect for config files, setup scripts, and environment templates that you need but don't want to commit to the repository.

Add a list to `.devx/config.yaml` or `~/.config/devx/config.yaml`.
The project list takes precedence. Run `devx config get bootstrap_files`
in the project to inspect the configured value.

```yaml
bootstrap_files:
  - .env.example          # Environment template
  - scripts/setup.sh      # Setup script
  - scripts/init.sh       # Initialization script
  - config/local.json     # Local configuration
  - docker-compose.local.yml  # Local Docker setup
  - .vscode/settings.json # Editor settings (if not in repo)
```

**Bootstrap file behavior:**
- Files are copied from project root to the new worktree
- Preserves file permissions and directory structure
- Warns about missing files but continues session creation
- Paths must be relative to project root
- Security: Prevents directory traversal (e.g., `../../../etc/passwd`)

**Common use cases:**
- Environment variable templates such as `.env.example`
- Local development configuration files
- Setup and initialization scripts
- IDE/editor configuration
- Local Docker compose overrides
- Test data or fixtures

### Keeping the project folder clean

New sessions start from the latest default branch on origin, whatever state
the project folder is in. To start them from the folder's current commit
instead, run `devx project set <alias> auto-pull false`.

Logs, stray files and work done directly in the project folder can be cleared
out in one go:

```bash
devx project tidy myapp            # show what would happen, then ask
devx project tidy myapp --dry-run  # only show it
devx project tidy myapp --ignore   # also hide local config files from git
```

Tidying saves leftovers and unpushed commits on a local
`rescue/<folder>-<date>` branch (never pushed), checks the copy, and puts the
folder on the latest default branch. Untracked environment files, keys, config
files, nested repositories and very large files stay where they are, and DevX
suggests `.gitignore` lines for them. Edits to files git tracks always move to
the rescue branch; if one of those looks like it holds secrets, DevX refuses.
The original files are also kept for 30 days in `.git/devx-tidied`.
It stops if a program is running in the folder (`--force` overrides that). In
the web UI, use "Tidy…" under the project in the new-session box; it can also
start an agent to sort through what was saved.

### No-worktree projects (scratch sessions)

Some work has no project yet: starting a new repository, one-off scripts, or
questions that span several projects. Register a directory as a
**no-worktree** project and its sessions run Pi directly in that directory:

```bash
devx project add ~/projects --alias scratch --name Scratch --no-worktree
devx session create new-idea --project scratch
```

Sessions of a no-worktree project:
- create no git worktree, branch, ports, routes, `.envrc` or bootstrap files,
  and never pull; the directory does not need to be a git repository
- open a `pi` window running `devx pi` and a `shell` window, both in the
  project directory; each session gets its own Pi conversation, which is
  resumed when the tmux session is recreated
- keep their DevX files (`.tmuxp.yaml`, artifacts, Pi Chat state) in a
  private directory under `~/.local/share/devx/sessions/<name>`, so several
  sessions can share the project directory
- only support the host target

`devx session rm` deletes only that private directory; files in the project
directory are never removed. A no-worktree project only matches its own
directory when devx infers the project from the current directory, so
registering `~/projects` does not capture unregistered repositories inside it.
Toggle the mode for future sessions with
`devx project set <alias> no-worktree true|false`.

### Managed Pi agents (MCP)

`devx mcp pi` is a local stdio MCP server that starts Pi agents in new
sessions, queues follow-ups, and returns results. Every agent runs as a
normal interactive Pi in the session's `pi-agent` window. You can watch it,
attach, and take control. While you have control, remote prompts wait.
While a task runs, the MCP client can follow it: `pi_events` carries
rate-limited `progress` events, and `pi_status` carries `latest_progress`.
Both show the latest assistant message (redacted, max 500 bytes) and the
last tool called.
Pass `model` to `pi_start_task` to launch on a specific model (validated
first; an unknown model fails with the list of valid ones), or to `pi_send`
to switch before that prompt runs. `pi_status`, `pi_list_sessions` and
`pi_result` report the model in use.

```bash
devx agent list                 # managed agents and who has control
devx agent attach <agent-id>    # drop in (typing a message takes control)
devx agent takeover <agent-id>  # pause remote prompts
devx agent release <agent-id>   # resume them
```

Starting agents requires `pi_mcp.allowed_projects` in the config. Set it to
`["*"]` to allow all current and future registered projects. See
[docs/pi-mcp.md](docs/pi-mcp.md).

### Cleanup Command

Set `cleanup_command` in the applicable `config.yaml` to run a shell command
when removing a worktree. For example, to run a teardown script if present,
use the following setting.

```yaml
cleanup_command: 'if [ -f scripts/teardown.sh ]; then sh scripts/teardown.sh; fi'
```

Run `devx config get cleanup_command` to inspect the configured value.

**Environment variables for a host worktree**

- `SESSION_NAME` - The session name (e.g., `my-feature`)
- `WORKTREE_PATH` - Full path to the worktree directory
- `SESSION_BRANCH` - The git branch name
- `UI_PORT`, `API_PORT`, etc. - All configured service ports
- `UI_HOST`, `API_HOST`, etc. - All configured service hostnames (if Caddy is enabled)

For a host worktree, DevX runs the command with `sh -c` in the worktree
after archiving retained artifacts and before deleting the worktree and
syncing routes. The host command has a 30-second timeout. DevX skips it
for local-only sessions, sessions without a worktree and missing directories.
For container worktrees, the command runs inside the container before shutdown.
Bulk removal with `devx session clear` skips cleanup commands across all projects.
Command failures produce a warning and removal continues.

**Common use cases:**
- Stop and remove Docker containers
- Drop test databases
- Clean up temporary files
- Remove external service resources
- Notify external systems of teardown
- Log cleanup activities

### Session Structure
When you create a session named `my-feature`, devx creates:

```
.worktrees/my-feature/
├── .envrc              # Environment variables
├── .tmuxp.yaml         # tmux session configuration
├── .git               # Git worktree metadata
├── .env.example        # Bootstrap file (if configured)
├── scripts/            # Bootstrap directory (if configured)
│   └── setup.sh        # Bootstrap file (if configured)
└── ... (your project files)
```

### Port Configuration

#### Default Services
By default, devx allocates two services:
- `ui`: Frontend/web server
- `api`: Backend API server

#### Custom Service Names
Configure any number of services with meaningful names:

```bash
# For a microservices setup
devx config set ports "ui,api,auth,database,redis,queue"

# For a full-stack app with services
devx config set ports "frontend,backend,database,cache"
```

#### Generated Environment Variables
The `.envrc` file will contain:
```bash
export UI_PORT=52815
export API_PORT=52816
export DATABASE_PORT=52817
export CACHE_PORT=52818

# HTTP hostnames (when Caddy is enabled)
export UI_HOST=http://my-feature-ui.localhost
export API_HOST=http://my-feature-api.localhost
export DATABASE_HOST=http://my-feature-database.localhost
export CACHE_HOST=http://my-feature-cache.localhost

export SESSION_NAME=my-feature
```

### tmux Integration

#### Default tmux Layout
Each session creates a tmux session with three windows:
- **editor**: For code editing
- **backend**: For running backend services
- **frontend**: For running frontend development server

#### Custom tmux Templates
DevX first checks the selected project's `.devx/session.yaml.tmpl`. It then tries `DEVX_TMUXP_TEMPLATE`, the project's `tmuxp_template` setting or the global setting, in that order of preference. Relative paths resolve from the selected project root. If the chosen file is missing, DevX falls back to the standard global file and then the built-in layout.

The built-in layout and new `devx config init` templates export local
`*_HOST` URLs in the backend and frontend windows. Existing templates stay
unchanged. To update a custom template, use `localRouteURL` for each
hostname in `.Routes`. It adds `http://` to bare Caddy hostnames and
preserves explicit HTTP and HTTPS URLs.

You can use this layout in `~/.config/devx/session.yaml.tmpl`.

```yaml
session_name: {{.Name}}
start_directory: {{.Path}}
windows:
  - window_name: editor
    layout: tiled
    shell_command_before:
      - cd {{.Path}}
    panes:
      - echo "Editor window - Session: {{.Name}}"
      - nvim  # or your preferred editor

  - window_name: backend
    layout: tiled
    shell_command_before:
      - cd {{.Path}}{{range $name, $port := .Ports}}
      - export {{toPortVar $name}}={{$port}}{{end}}{{range $name, $hostname := .Routes}}
      - export {{toHostVar $name}}={{localRouteURL $hostname}}{{end}}
      - export SESSION_NAME={{.Name}}
    panes:
      - echo "Backend running on port $API_PORT"
      - npm run dev  # or your backend start command

  - window_name: frontend
    layout: tiled
    shell_command_before:
      - cd {{.Path}}{{range $name, $port := .Ports}}
      - export {{toPortVar $name}}={{$port}}{{end}}{{range $name, $hostname := .Routes}}
      - export {{toHostVar $name}}={{localRouteURL $hostname}}{{end}}
      - export SESSION_NAME={{.Name}}
    panes:
      - echo "Frontend running on port $UI_PORT"
      - npm run start  # or your frontend start command
```

#### Manual tmux Operations
```bash
# List tmux sessions
tmux list-sessions

# Attach to existing session
tmux attach -t my-feature

# Load session manually
tmuxp load .worktrees/my-feature/.tmuxp.yaml
```

### direnv Integration

If you have [direnv](https://direnv.net/) installed, devx automatically runs `direnv allow` so environment variables are loaded when you `cd` into the worktree directory.

```bash
cd .worktrees/my-feature
echo $API_PORT  # Shows allocated port number
echo $SESSION_NAME  # Shows "my-feature"
```

### Caddy HTTP Integration

DevX routes local services through [Caddy](https://caddyserver.com/) over
HTTP on port 80. The examples below omit the optional project prefix.
For a project with alias `shop`, the API for session `cart` uses
`http://shop-cart-api.localhost`. A configured Cloudflare tunnel supplies
a separate HTTPS address in `API_EXTERNAL_HOST`.

#### Caddy Health Check and Route Management

devx includes built-in tools to verify and manage Caddy routes:

```bash
# Check Caddy status and verify all routes
devx caddy check

# Automatically fix any routing issues
devx caddy check --fix
```

**The health check will:**
- Verify Caddy is running and accessible
- Check all session routes are properly configured
- Detect if catch-all routes are blocking specific routes
- Show detailed status for each route
- Automatically repair issues with `--fix` flag

**TUI Integration:**
The TUI automatically checks Caddy health on startup and displays warnings:
- ⚠️ Caddy is not running. Session hostnames won't work.
- ⚠️ Caddy routes are misconfigured. Run 'devx caddy check --fix' to repair.
- ⚠️ X Caddy routes are missing. Run 'devx caddy check --fix' to repair.

#### Hostname Environment Variables

When Caddy routes are created, devx automatically adds hostname environment variables to your `.envrc` file:

```bash
# For services: ui=3000, api=3001, database=5432
export UI_PORT=3000
export API_PORT=3001
export DATABASE_PORT=5432

# HTTP hostnames
export UI_HOST=http://my-session-ui.localhost
export API_HOST=http://my-session-api.localhost
export DATABASE_HOST=http://my-session-database.localhost

export SESSION_NAME=my-session
```

**Use in your applications:**
```bash
# Shell scripts
curl $API_HOST/health

# Node.js
fetch(process.env.UI_HOST + '/api/users')

# Python
import os
requests.get(f"{os.environ['API_HOST']}/data")
```

#### Setup Caddy

Use a dedicated Caddy instance for DevX. With routing enabled, `--fix` writes
the generated configuration and attempts to reload it on the running server.

```bash
# Install Caddy
brew install caddy

# Generate the DevX configuration, then run Caddy in the foreground
devx caddy check --fix
caddy run --config ~/.config/devx/caddy-config.json
```

**Verify Caddy is running:**
```bash
curl http://localhost:2019/config/
```

#### Automatic Route Creation

When you create a session, devx automatically:
- Creates HTTP routes for each service port
- Maps ports to logical service names
- Provides local access through `.localhost` hostnames

```bash
# Create session (with Caddy running)
devx session create my-feature

# This creates routes like:
# http://my-feature-ui.localhost -> 127.0.0.1:3000
# http://my-feature-api.localhost -> 127.0.0.1:3001
# http://my-feature-db.localhost -> 127.0.0.1:5432
```

#### Service Configuration

Configure service names directly - devx will create matching port and host environment variables:

**Configuration:**
```bash
devx config set ports "ui,api,database,cache"
```

**Generated Environment Variables:**
Service names are uppercased and hyphens become underscores. For example, `auth-service` produces `AUTH_SERVICE_PORT`. The resulting prefix must be a valid shell identifier and unique among services.

- Service `ui` → `UI_PORT` and `UI_HOST`
- Service `api` → `API_PORT` and `API_HOST` 
- Service `database` → `DATABASE_PORT` and `DATABASE_HOST`
- Service `cache` → `CACHE_PORT` and `CACHE_HOST`

**DNS Normalization:**
Service names are automatically converted to be DNS-compatible:
- Uppercase → lowercase
- Underscores → hyphens
- Other invalid characters become hyphens, and repeated hyphens collapse

**Examples:**
- `UI` → `ui` → Route: `http://session-ui.localhost`
- `API_SERVICE` → `api-service` → Route: `http://session-api-service.localhost`
- `STREAMING_IMAGES` → `streaming-images` → Route: `http://session-streaming-images.localhost`

#### Configuration

```bash
# Configure Caddy API endpoint
devx config set caddy_api "http://localhost:2019"

# Disable Caddy integration entirely
devx config set disable_caddy true
```

#### Manual Route Management

```bash
# Session cleanup automatically removes routes
devx session rm my-feature

# Check Caddy routes manually
curl http://localhost:2019/config/
```

## Web Interface

devx includes an optional web interface for managing sessions from any browser — phone, tablet, or desktop.

Click **Pinned** in the sidebar to fold it away; its header then says how many
pinned sessions are working or have something new. Each browser remembers this.

Choose **Recent** in the sidebar to group sessions by status. **Needs you** collects questions and
finished turns. **Working** shows running agents. **Snoozed** appears while
you have sessions set aside. Open **?** for the full list of sections and badges.

<table>
<tr>
<td><img src="screenshots/web-sessions.png" alt="Session list — desktop" width="480"></td>
<td><img src="screenshots/web-mobile.png" alt="Session list — mobile" width="200"></td>
</tr>
<tr>
<td colspan="2"><img src="screenshots/web-terminal.png" alt="In-browser terminal" width="700"></td>
</tr>
</table>

**Features:**
- **Recent and Projects views** — globally sort sessions by last creation/open activity or retain project/status grouping; the selected view persists per browser
- **Pinned sessions** — keep important sessions in a durable global section shared with the TUI
- **Session list** — activity ages, project context, status indicators, search, and keyboard-stable navigation
- **In-browser terminal** — full tmux access via ttyd, with tmux window tabs in the header
- **Mobile-friendly** — responsive layout, soft key toolbar (Tab, Ctrl, arrows) for touchscreens
- **Pi Chat / Terminal (opt-in)** — run `devx pi` in a human-owned host session for shared history, streaming and Send/Stop, with the same Pi TUI always available; [setup and limits](docs/pi-chat.md)
- **Artifacts** — attach plans, reports, screenshots, logs, recordings, and docs to a session; view them next to the terminal and organize them into folders
- **Mermaid diagrams** — fenced `mermaid` blocks are drawn inline in Pi and Antigravity chat, with buttons to view or copy the source
- **Image upload** — paste, drag-and-drop, or use the `[img]` button to inject an image path into the terminal
- **Send and go to next** — when another session needs you, the composer offers "send + next" (`Alt+Enter`): it sends your prompt, then opens the next session under **Needs you**, newest first, sessions you have not looked at before ones you have. It works in the terminal composer and in Pi chat; in Pi chat it moves on only once Pi has accepted the message, and while Pi is working it queues or redirects as you chose. With nothing else waiting, `Alt+Enter` just sends
- **Start from a prompt** — New session asks what you want to work on. DevX names the branch from the prompt, creates the session, starts the agent and sends the prompt; "start in background" does the same without opening it. A branch name with no prompt still creates an empty session
- **Delete sessions** — from the browser, same as the CLI
- **Service links** — tap "svc" on any session to open its Caddy routes in the browser
- **Keyboard shortcuts** — `↑↓` navigate, `Enter` open, `/` filter, `Shift+P` pin outside form fields, `Ctrl+Shift+C` new session

The web server has three layers:

- **devx web** — local HTTP server with session manager SPA
- **In-browser terminal** — tmux access via ttyd, proxied through devx web
- **External domain routing** — optional Cloudflare Tunnel to reach sessions from your phone over the internet

### Quick start

**1. Set required config keys** in `~/.config/devx/config.yaml`:

```yaml
web_secret_token: "your-secret-token"  # required to start devx web
web_port: 7777                          # default port
web_autostart: false                    # set true to auto-start with TUI
web_bind: "127.0.0.1"                   # loopback only; 0.0.0.0 is for containers
web_trusted_proxies: ""                 # extra CIDRs whose X-Forwarded-* headers are
                                        # trusted (loopback always is). Only needed when
                                        # your reverse proxy reaches devx web over a
                                        # non-loopback path, e.g. Docker port publishing.
session_name_prefix: ""                 # e.g. "jf-": prefix for branch names made from a prompt
auto_done: ""                           # "on": devx web files finished sessions as Done every
                                        # six hours; "dry-run" only logs what it would file
auto_done_idle_days: 7                  # quiet days before a session is filed (0: PRs only)
auto_resume: on                         # "off": do not continue agents when their provider
                                        # quota comes back (owner config only)
done_command: ""                        # e.g. "docker compose stop": runs in the worktree when
                                        # a session is filed Done (owner config only)
done_commands: {}                       # per project alias, e.g. {web: "docker compose stop"}
project_guess: on                       # "off": never ask a model which project a prompt is
                                        # about (needs dictation_api_key; owner config only)
session_title_model: ""                 # e.g. "anthropic/claude-haiku-4-5": a Pi model that
                                        # writes a short title for a session started from a
                                        # prompt. Empty keeps the title taken from the prompt.
```

A session started from a prompt gets its first prompt delivered through the Pi
or Antigravity chat bridge (`pi`, `agy-chat`). For other agents, and for prompts
that start with `/` or `!`, DevX creates the session and leaves the prompt in
that session's composer for you to send. DevX sends the prompt once at most. If
it cannot confirm delivery it stops and tells you. If you sent the same prompt
yourself while DevX was waiting, it does not send it again. If the agent
reopened an earlier conversation (an existing branch, or an agent started with
"continue"), DevX does not send into it and puts the prompt in the composer,
even when that conversation already holds the same prompt from last time.
When `devx session create` refuses a name DevX picked because the branch
exists, DevX remembers that for a day and picks the next free name.
On desktop the composer opens by itself with the prompt in it. When DevX could
not find out what happened to the prompt, the composer warns that it may
already have been sent. The prompt is kept in the browser tab from the moment
you start, so reloading the page during a slow start does not lose it.

A branch name DevX picks from the prompt is always a new branch. If a branch
with that name already exists locally or on `origin` (DevX fetches, and asks
`origin` directly for clones that track only some branches), or a worktree
directory does, DevX picks the next free name (`fix-login-2`) and never reuses
or adopts what is there. A name you type yourself
keeps the usual behaviour and may reuse an existing branch. The same check is
available on the command line as `devx session create <name> --new-branch-only`.

**2. Start the web server:**

```bash
devx web                  # foreground (Ctrl-C to stop)
devx web --daemon         # background daemon
devx web --worker-config "$HOME/.config/devx-worker.json"  # optional session reporting
devx web status           # check status
devx web stop             # stop daemon
```

`status` and `stop` work however the server was started (foreground, `--daemon`,
or a launchd/systemd wrapper): the serving process writes
`~/.config/devx/web.pid` once it owns the port and removes it on exit, and both
commands fall back to the devx web process listening on `web_port` if the file
is stale. `--daemon` refuses to start a second server. `stop` waits a few
seconds for open streams, then forces the server to exit.

**3. Open** `http://localhost:7777` in your browser and enter your `web_secret_token`.

> **Auto-start:** Set `web_autostart: true` to have the web daemon start automatically when you open the TUI.

### Session artifacts

Available in v0.4.0 and newer; `devx artifact` is unavailable in v0.3.0. See [Documentation versions](#documentation-versions).

Artifacts are files stored under a session worktree's `.artifacts/` directory and indexed by `.artifacts/manifest.json`. They are useful for agent-generated plans, reviews, screenshots, QA reports, logs, diffs, and proof-of-work reports.

```bash
# Add a normal flat artifact
devx artifact add ./report.md \
  --title "Completion report" \
  --type report \
  --agent pi

# Group related workflow outputs under a safe relative folder path
devx artifact add ./10-plan.md \
  --title "Implementation plan" \
  --type plan \
  --folder workflow/run-123 \
  --file 10-plan.md

# List all artifacts, filter one folder, or print a grouped tree
devx artifact list
devx artifact list --folder workflow/run-123
devx artifact list --tree

# Print web, local, or same-folder/embed URLs
devx artifact url <artifact-id>
devx artifact url <artifact-id> --local
devx artifact url <artifact-id> --embed
```

When `--folder` is supplied, DevX writes the file under `.artifacts/<folder>/<file>` and records both the full manifest `file` path and the artifact `folder`. Folder paths must be safe relative paths: no absolute paths, `..`, or empty segments such as `workflow//run`.

Example workflow layout:

```text
.artifacts/
  workflow/run-123/00-office-hours.md
  workflow/run-123/10-plan.md
  workflow/run-123/20-review.md
  workflow/run-123/30-qa/results.log
  workflow/run-123/40-proof-of-work.html
```

DevX Web shows artifact folders as groups and keeps artifacts without a folder in **Unfiled**. See [docs/artifacts.md](docs/artifacts.md) for more examples.

### External domain routing (optional)

To access devx services from your phone via a custom domain:

**One-time Cloudflare setup:**
1. Create a Cloudflare Tunnel and note the tunnel ID
2. Add a wildcard DNS record: `*.your-domain.com CNAME <tunnel-id>.cfargotunnel.com`

**Config:**
```yaml
external_domain: "your-domain.com"
cloudflare_tunnel_id: "your-tunnel-id"
cloudflare_tunnel_config: "~/.cloudflared/config.yaml"
```

**Sync and check:**
```bash
devx cloudflare sync   # regenerate cloudflared config from current sessions
devx cloudflare check  # validate tunnel setup (binary, config, DNS)
```

devx manages the cloudflared ingress config file automatically when sessions are created or removed. You manage the cloudflared daemon separately.

### Desktop app (Wails)

The `desktop/` directory builds a native desktop shell (macOS, Linux, Windows) around the same web UI using [Wails v2](https://wails.io/). It is a thin native window — each launch starts a private, loopback-only `devx web` server on a random port with an ephemeral in-memory token, and the WebView loads only that private origin. The auth token is injected server-side by the shell's reverse proxy and is never exposed to the WebView, URLs, CLI args, logs, or disk.

**Build requirements (platform WebView toolchain):**

- **macOS** — Xcode Command Line Tools
- **Linux** — `webkit2gtk`
- **Windows** — WebView2 runtime

```bash
cd desktop
wails build          # produces the platform app bundle
wails dev            # development loop with hot reload
```

> **macOS native build:** install an arm64 Go toolchain (e.g. `brew install go`) and build with `cd desktop && ./build-macos-app.sh`. Running the build under Rosetta (Intel Go/tmux on PATH) produces a translated x86_64 binary.

**Native bridge.** The shell adds a few native capabilities the browser can't provide. They are exposed only through the privileged `Host` binding (plan invariant: service/artifact previews never get access to it):

- **File drop** — Wails' WebView swallows OS file drops before the DOM sees them, so the host reads each dropped image and forwards it to the SPA as a `devx:desktop:filedrop` event routed through the normal upload flow.
- **Clipboard image paste** — macOS WKWebView often omits clipboard images from the DOM paste event, so Cmd/Ctrl+V calls the native `Host.ClipboardImage` binding (AppleScript `«class PNGf»`) and uploads the result the same way.
- **Open external links** — `target=_blank` doesn't behave like a browser tab in a WebView, so service/artifact links route through `Host.OpenExternal` to the system browser.
- **Native notifications** — session attention flags fire OS notifications via `Host.Notify`.

**Image policy is centralized.** Accepted image types and the upload size cap live in one Go source of truth (`web/imagepolicy`), consumed by the HTTP upload handlers and the desktop drop/clipboard bridge. The frontend mirror (`web/app/src/lib/imagePolicy.js`) is kept in lockstep by a drift test (`web/imagepolicy/frontend_drift_test.go`), so a policy change is a single coordinated edit.

All frontend access to the native shell goes through one adapter, `web/app/src/lib/desktopBridge.js` (bridge config, `Host` bindings, and the `devx:desktop:*` event names). Each helper is a no-op in a plain browser, so the same SPA runs unmodified in both.

**Troubleshooting:**

| Symptom | Likely cause / fix |
| --- | --- |
| Dropped/pasted image does nothing | Drop requires an active session. Unsupported type, files over the size cap, or unreadable files are rejected with a toast; check logs for `desktop: skipping dropped file`. |
| Drop silently ignored, no toast | No active session selected — open a session first. |
| Clipboard paste does nothing on macOS | Grant the app Automation/AppleScript permission (System Settings → Privacy & Security → Automation). `desktop: clipboard image osascript failed` in logs indicates a permission/exec failure. |
| App shows stale UI after a rebuild | A previous PWA service worker may be cached; the desktop build unregisters service workers on launch. Fully quit and relaunch. |
| App runs under Rosetta (slow) | An Intel Go or Intel `tmux` is on PATH. Use an arm64 Go toolchain and arm64 tmux, then rebuild. |

## Examples

### Basic Web Development Workflow

```bash
# Configure for web development
devx config set ports "ui,api"

# Create session
devx session create user-auth-feature

# After direnv loads the worktree's .envrc, inspect its assigned values.
echo "$API_PORT $API_HOST"
echo "$UI_PORT $UI_HOST"
```

Start the backend on `$API_PORT` and the frontend on `$UI_PORT`.
With Caddy running, open the address in `$UI_HOST`. The tmux windows
and any extra exports depend on your template.

### Microservices Development

```bash
# Configure for microservices
devx config set ports "gateway,auth,user,order,payment,database"

# Create session
devx session create payment-service

# Example .envrc values for these services. Ports vary by session.
# GATEWAY_PORT=5000 -> GATEWAY_HOST=http://payment-service-gateway.localhost
# AUTH_PORT=5001 -> AUTH_HOST=http://payment-service-auth.localhost
# USER_PORT=5002 -> USER_HOST=http://payment-service-user.localhost
# ORDER_PORT=5003 -> ORDER_HOST=http://payment-service-order.localhost
# PAYMENT_PORT=5004 -> PAYMENT_HOST=http://payment-service-payment.localhost
# DATABASE_PORT=5005 -> DATABASE_HOST=http://payment-service-database.localhost

# Use in your code:
# curl $AUTH_HOST/validate
# fetch(process.env.GATEWAY_HOST + '/users')
```

### Multiple Parallel Features

```bash
# Each session gets its own dynamically assigned ports
devx session create feature-a
devx session create feature-b
devx session create hotfix-123

# Each in separate worktrees with isolated environments
ls .worktrees/
# feature-a/  feature-b/  hotfix-123/
```

## Advanced Configuration

### Custom Template Variables

The tmux template receives these variables:
- `{{.Name}}`: Session name
- `{{.Path}}`: Worktree path
- `{{.Ports}}`: Map of port name to port number

Use `toPortVar` to match the names exported in `.envrc`. For example, `auth-service` becomes `AUTH_SERVICE_PORT`.
```yaml
{{range $name, $port := .Ports}}
- export {{toPortVar $name}}={{$port}}{{end}}
```

### Configuration File Locations

Projects can override the global config and template as described in
[Project-Level Configuration](#project-level-configuration). All projects
share the session registry at `~/.config/devx/sessions.json`.

### Dependency Checking

Check system dependencies and get installation guidance:

```bash
# Check all dependencies
devx check

# Example output:
# Dependency Check (devx v1.0.0):
# =================
# ✓ Git (git version 2.39.0) - Version control system for managing worktrees
# ✓ Tmux (tmux 3.3a) - Terminal multiplexer for session management
# ✗ Tmuxp - Tmux session manager
#   └─ Install with: pip install tmuxp
# ✓ Caddy (v2.6.4) - Web server for local development routing
# ✓ Direnv (2.32.2) - Environment variable management (recommended)
# ✓ Editor (cursor 0.29.3) - Configured editor: cursor
#
# ℹ️ Missing optional dependencies: Tmuxp
#    These are recommended but not required.
```

**Automatic Dependency Warnings:**
- Quiet dependency check runs when launching TUI
- Shows warnings for missing required dependencies
- Notes for missing optional dependencies
- Run `devx check` for detailed installation instructions

### Version Information

Display version and build information:

```bash
# Show version
devx version
# or
devx --version
devx -v

# Detailed version info
devx version --detailed

# JSON output
devx version --output json
```

### Editor Integration

In the TUI, select a session and press **e** to open its working directory in your configured editor.

#### Editor Configuration Priority
1. `devx config set editor "command"` - devx-specific setting
2. `VISUAL` environment variable
3. `EDITOR` environment variable

#### Editor Commands
```bash
# Configure specific editors
devx config set editor "cursor"     # Cursor
devx config set editor "code"       # VS Code
devx config set editor "nvim"       # Neovim
devx config set editor "subl"       # Sublime Text

# Or use environment variables
export VISUAL="cursor"
export EDITOR="nvim"
```

The TUI records the PID of the command it starts. Some launchers exit as
soon as they open a window, so the PID may stop being active while the
window stays open. The tmux template controls which commands run when DevX starts
a tmux session. Removing a session clears its metadata and leaves separately
launched editor windows alone.

## Troubleshooting

### Dependency Issues
```bash
# Check all dependencies with installation hints
devx check

# Common issues:
# - Missing tmuxp: pip install tmuxp
# - Missing caddy: brew install caddy  
# - Missing direnv: brew install direnv
# - Editor not found: Check devx config get editor
```

### tmux Issues
If tmux doesn't launch automatically:
```bash
# Check if tmux is available
which tmux

# Check if tmuxp is available  
which tmuxp

# Install tmuxp
pip install tmuxp

# Launch manually
tmuxp load .worktrees/my-feature/.tmuxp.yaml
```

### Port Conflicts
If you get port allocation errors:
```bash
# Check what's using ports
lsof -i :3000

# Kill conflicting processes
kill -9 <PID>
```

### direnv Not Working
```bash
# Install direnv
brew install direnv

# Add to your shell (add to ~/.zshrc or ~/.bashrc)
eval "$(direnv hook zsh)"  # for zsh
eval "$(direnv hook bash)" # for bash

# Allow the directory
cd .worktrees/my-feature
direnv allow
```

### Git Worktree Issues
```bash
# List all worktrees
git worktree list

# Remove problematic worktree
git worktree remove .worktrees/feature-name

# Prune stale worktree references
git worktree prune
```

### Editor Issues

Run `devx config get editor` and `devx check` to check the configured
command. If the setting is empty, inspect `VISUAL` and `EDITOR`. To retry,
select the session in the TUI and press **e**. Keep the session and its
worktree intact while diagnosing editor issues.

### Session Management Issues
```bash
# List all sessions with status
devx session list

# Force remove stuck session
devx session rm session-name

# Check session metadata
cat ~/.config/devx/sessions.json

# Clean up orphaned tmux sessions
tmux list-sessions
tmux kill-session -t session-name

# Clear stuck attention flags
devx session flag session-name --clear

# Check current session detection
devx session flag current-session  # Should show warning
```

### Caddy Issues

If HTTP routes aren't working:
```bash
# First, run the health check to diagnose issues
devx caddy check

# Automatically fix common issues (missing routes, wrong order)
devx caddy check --fix

# Check if Caddy is running
curl http://localhost:2019/config/

# Start Caddy manually
caddy run --config ~/.config/devx/caddy-config.json

# Disable Caddy integration if not needed
devx config set disable_caddy true

# Check route creation manually
curl -X GET http://localhost:2019/config/apps/http/servers/devx/routes
```

**Common Caddy routing issues:**
- **"No service found for this hostname"**: Routes exist but are blocked by catch-all route. Run `devx caddy check --fix` to reorder routes.
- **502 Bad Gateway**: Route is working but the backend service isn't running on the expected port.
- **Connection refused**: Caddy isn't running. Follow [Setup Caddy](#setup-caddy).
- **Stale routes**: Session shows `caddy:stale` status. Run `devx caddy check --fix` to recreate routes.

## Contributing

1. Fork the repository
2. Create a feature branch: `devx session create my-new-feature`
3. Make your changes
4. Test thoroughly
5. Submit a pull request

## License

MIT License - see LICENSE file for details.
