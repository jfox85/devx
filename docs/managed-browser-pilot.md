# Managed browser pilot · 2C.0 through 2C.3

This opt-in pilot runs independently of the draft job queue and dispatcher. Local Web, the viewer directory and the existing reporter keep their own routes.

## Phone walkthrough

1. Connect Tailscale under the enrolled owner account. Open the manager at `/pilot/` and choose **Continue with Tailscale**. Bookmark it or add it to the home screen. The old password only works on the old directory.
2. Open **Connection test**. Expect a grant, attachment, three events and an echo. Tap **Show keyboard**, type disposable text, paste several lines and rotate. The worker opens a temporary PTY running only cat. The scratch socket closes at grant expiry. **Run again** creates a fresh one.
3. Choose **Browse sessions** and open a live Pi or agy chat. Try a follow-up where a real send is appropriate. Refresh, switch sessions and come back. Check that drafts stay separate. **Files** lists registered artifacts. Downloads are capped at 32 MiB. Only raster images get an inline preview.
4. Leave chat open for over five minutes. Background the page, change between cellular and Wi-Fi and return. Expect the same conversation and no duplicate sends. Repeat from the installed web app.
5. Choose **Terminal** in a running chat, or **Open terminal** on a terminal-only window. Use the keyboard button, type a safe marker in a test pane, rotate, and switch windows. Lock the phone for ten minutes, change networks and return. Wait for the connection message to clear and verify the marker appears exactly as expected. Use **Chat** to return to the conversation. **Worker ↗** opens standalone Web as a fallback and may require its own login.
6. **Sign out** invalidates the manager login immediately. Worker access normally ends on the next 25-second heartbeat. During a partition, grants expire within five minutes. Jobs continue.

## Installation and trust

Build the owner assets with `cd web/app && npm ci && ./build-pilot.sh`. Serve `web/pilot-dist` as `-pilot-dir` on devx-manager alongside the existing `-dir` and optional `-ui-dir`. Keep assets read-only. Use a trusted host behind Tailscale Serve. The manager binds loopback and trusts the Serve identity header. Local processes on that host must be trusted. Never put an untrusted proxy or public listener ahead of it.

Every owner API call checks the exact Tailscale account and a server-side seven-day login session. Login requires the account. POST also requires the exact manager Origin. Manager restart expires in-memory logins. A viewer key cannot mint grants. Account login covers devices using that identity. Chat commands grant meaningful authority over the worker.

The private manager directory contains access.json plus a mode 0600 pilot.json. Set Manager to the exact HTTPS origin, Owner to the Tailscale login, Seed to a fresh base64 Ed25519 seed generated on the manager and Workers to a map from ID to Origin and Enrollment. Origin is the private access service origin. Use a fresh opaque enrollment ID each time. Keep standalone origins in access.json. Never copy the seed to a worker.

Build `go build -o devx-access ./cmd/devx-access` on the Mac. Run as the DevX user with the home directory as working directory, a UTF-8 locale and tmux on PATH. Pass `-reporter` for the existing reporter config and `-config` for a mode 0600 enrollment JSON with Manager, Worker, Endpoint (Origin and Enrollment) and PublicKeys (base64 verification keys). A key rotation can overlap verification keys. The service uses the existing reporter identity for capability and revocation checks.

Publish 127.0.0.1:7791 only through the worker's private HTTPS route. The worker checks browser Origin, signed worker, enrollment and local instance. It allows window discovery, chat, chat images, history, command receipts and read-only artifact access. A separate probe grant has no session permissions. No raw ttyd port or manager cookie is required on the worker. Processes sharing a Unix account still share that account’s authority.

## Direct terminal access

Set `AllowTerminal` to true in the private worker enrollment file and restart devx-access. The default is off. Install tmux and ttyd on the worker PATH. The Mac pilot was tested with tmux 3.8 and ttyd 1.7.7. The worker uses the ttyd 1.7 protocol with the `tty` subprotocol, an initial JSON size and binary data and resize frames prefixed by `0` and `1`. Run `go test ./web -run '^TestManagedTerminal$' -v` with both binaries installed after any upgrade. A skipped test leaves the protocol unverified.

Grant terminal access only to a trusted owner. The session binding controls which tmux session opens. An interactive shell has the worker account’s permissions, so a terminal grant covers the whole worker, including its other sessions. Only registered host sessions with an exact live tmux name are eligible. Local-only, containerized and managed-agent sessions are excluded. Opening Terminal never resumes a stopped job.

Hermes grants terminal access separately from chat, probe and resume. The browser posts that grant directly to the worker for a one-use ticket bound to the tmux window. The worker requires the exact Hermes Origin and consumes the ticket in the first WSS message within five seconds. Tickets expire after 30 seconds or when the grant expires, whichever comes first. Each connection gets a private Unix socket and a grouped tmux view. Selection is independent, while panes and window dimensions are shared. Images upload directly to the worker’s session directory. The browser pastes the returned path only into the same connection.

The browser closes hidden views after 20 seconds. Foreground and network changes trigger a liveness check or fresh connection. Connection loss and grant expiry trigger a new authorization and redraw from tmux. Interrupted input is never retried. Check the screen before retyping. To turn off just this feature, clear `AllowTerminal` and restart devx-access. Existing tmux jobs and standalone Web can keep running.

## Rollback

Remove only the pilot systemd override, reload systemd and restart the original manager. Stop the separate Mac access LaunchAgent and disable only its new HTTPS port. Leave other Serve routes, the manager database, viewer and reporter in place. Retire the enrollment and key if abandoning the pilot.

## Focused verification

Run `go test ./cmd/devx-manager`, `go test ./web -run 'TestManaged|TestPiChatDiscovery|TestPiChatCommandAndReceipt'` and `node --test web/app/src/pilot/*.test.js web/app/src/lib/piChatTransport.test.js`. Validate on a physical phone before promotion. Run full browser, Go and desktop checks on CI before merging.

## Session availability

The directory heartbeat measures worker availability. It does not tell you that every saved session still has a tmux process. The pilot checks active panes and instance-bound host chat registrations on each access heartbeat. It reports availability, pinned state, snooze time and attention category by session ID for the owner. It excludes local-only sessions and free-form attention text. Missing or stale observations stay unknown. The directory refreshes every 15 seconds, so availability labels can lag changes by about 40 seconds.

Opening a row checks the worker again. **Connection test** is an echo terminal. Choose **Browse sessions** to return to the directory. Only a visit to the legacy dashboard root can trigger a password challenge. The pilot service worker leaves API traffic and long-lived streams to the browser.

## Shared workspace

Local and managed Web use the same workspace, sidebar, rows, session headers, window tabs and chat component. Desktop keeps the list visible beside a session. Mobile **Back** reveals the same list with its filters intact. Use **Filter by location** to select a device. **Connection test** and **Sign out** are below the sidebar. The same controls handle local and managed mutations. Offline rows are read-only. Window tabs discover chat in the chosen window. Use **Terminal** on participating workers.

## Resume a stopped session

Both choices require confirmation. Opening, filtering, reloading and reconnecting only check state. **Cancel** leaves the session stopped.

- **Chat only** starts a detached `devx pi --continue` or `devx agy chat --continue` with normal permissions. The agent selects the latest conversation in that worktree or opens a new chat if none exists. Project services stay stopped. The chat occupies the regular tmux session name.
- **Full tmux** shows the saved window names and pane count. It loads the worktree’s `.tmuxp.yaml` with tmuxp, including its configured commands, services and agent permission flags. Use only with trusted worktrees. This recreates the saved layout. It cannot recover unsaved shell state, promise service health or automatically publish URLs. The template controls which agent runs and whether it continues a conversation.
- A running session must be stopped before switching launch modes. A live terminal without a chat bridge can open directly in the pilot when terminal access is enabled.

Set `"AllowResume": true` in the private devx-access enrollment to enable chat launches. To also enable full layouts, set `FullResumeTmuxp` to the absolute path of the installed tmuxp executable on that worker. Restart devx-access after editing. Both modes require tmux and devx on PATH and the agent in the tmux environment. Standalone DevX needs no changes.

Separate owner grants expire after 30 seconds and bind to the worker process, enrollment, instance, session name and agent. The full grant also binds to the digest of the reviewed file. The worker rechecks the file and launches a private snapshot. Neither launch POST accepts a command, path or body. Launches are never retried. The worker checks terminal capacity before starting. tmuxp briefly needs at least two terminals, even with a single pane. Another process can still race a launch. If a partial start occurs, reconnect to inspect the windows before retrying. No sessions are automatically killed.

This pilot covers human-owned host worktrees with an explicit Pi or agy-chat agent and valid metadata. Local-only, managed, container, shared-directory and unsupported records are excluded. The full option requires a regular layout file whose start directory matches the worktree. Missing worktrees need separate repair.

## Creating a session on a worker

Select **New** beside the DevX wordmark. The shared dialog offers the workers and projects enabled for creation. A prompt generates a branch name unless you supply one under Advanced. For a managed Boat VM, follow the background launch instructions below. On other workers, Review startup creates the worktree. Confirming runs the saved tmux layout, including services, then sends the prompt through the Pi chat controller. Keep the page open until delivery completes, even for a background start. A branch alone creates a stopped session. Managed creation supports Pi and Antigravity Chat on the worker host. The same model picker as single-host DevX lists the selected worker’s models. Switching workers resets the harness, model and permission selection.

Enable `AllowAgyChat` on a worker with an authenticated agy CLI to offer Antigravity Chat. The separate `AllowAgentYolo` setting defaults to false. Workers refresh their catalogs every five minutes. Allow another heartbeat for the change to reach the manager, then reopen the dialog.

Set `AllowResume` and explicitly opt in each trusted checkout in the private access configuration. For example, use `"CreateProjects":{"devx":{"Path":"/home/user/projects/devx"}}`. The alias and absolute path must match the project registry. A project may also specify `PrepareLayout`, the absolute path of a trusted worker-local program that receives the new branch name and adjusts the generated layout. Only enable this for repositories whose hooks and bootstrap settings are safe on the worker. Set `FullResumeTmuxp` to the installed absolute tmuxp path for full launches.

The owner sees aliases and model catalogs. Checkout paths stay on the worker. A one-use signed grant binds creation to a single worker process, alias, branch, agent, model and permission mode for up to 30 seconds. Never retry a lost creation response automatically. Check the directory and local worktrees first. Reusing a branch or starting a service requires a separate action. Existing single-host creation is unchanged.


## Sidebar and service routing

The two entry points mount the same SessionList, NewSessionModal, MobileSessionHeader, SessionTopbar, SessionStatusPanel and ServiceLink components. Keep layout and interaction in those components. The managed adapter in `web/app/src/pilot/sidebar.js` obtains short-lived grants from Hermes and calls the worker directly. Local Web keeps its local API. Rename changes the display label only. The stable key combines worker and session instance and survives renames.

Set `AllowSidebar` and `AllowResume` on trusted workers. Each mutation uses a single-use grant for one action and instance. Filing, snooze and dismissal reuse the session package's undo rules. Managed filing only updates presentation state and does not launch a project done command. Deletion requires separate opt-in through `RemovalBinary`, an absolute path to a devx build supporting `session rm --expected-instance`. This uses the normal forced removal flow including worktree and artifact cleanup. It is unavailable for container and shared-directory sessions.

For workers with existing external routes, set `ExternalDomain` to the worker's configured tunnel domain. For per-session private previews, set `PreviewFile` to an owner-only JSON file indexed by session instance ID, then by exact service name. Each value contains the assigned numeric `port` and HTTPS `url`. Provision each new Boat preview with `boat host VM_ID PORT --localhost --private --json` on the provisioning machine. Keep the returned URL private. The worker reloads this file on request and ignores stale port mappings. The manager gets a route availability hint, never the preview credential. Service authentication stays with the app. Listening indicates a worker loopback TCP connection succeeded when the list was opened. An external tunnel or the application can still fail.

## Remaining single-host differences

The managed Files view supports downloads and image previews, with a 32 MB limit. It lacks the full artifact viewer, inline Agent Library gallery and local file queries. Session creation omits project tidy suggestions, handoffs, terminal-only agents and containers. Startup confirmation, terminal transport and sign-in still have managed implementations.

## Disposable Boat workers

In managed mode choose **New session → New Boat VM**, select the repository
and Pi model, enter a prompt and choose **Start Boat VM and send**.
Wait for **Hermes accepted the launch**. You can then close the page or
lock the phone. Both new and already leased Boat workers use the manager
queue. The form approves the standard Pi and shell layout, including the
preview service for devx. Hermes checks the exact layout digest and stops
for manual review if it changes. Pi and all project commands run on Boat.

Open **Boat VMs** at `/pilot/#boats` to see provisioning, active and paused
workers, their sessions, launch errors and first-prompt receipts. A receipt
means Pi accepted the prompt. Open chat to see the answer. In case of an
uncertain delivery, check the chat before resending. A branch without a
prompt creates a stopped session. Send slash and shell commands in chat.

Hermes saves launch records in its private `boat-launches` directory under
the manager state directory. The prompt is needed until the first send
attempt. Hermes removes it from the record before dispatch, retaining
the request ID to check receipts after interruption. Session names derived
from the prompt may contain part of it. Choose an explicit branch name
for sensitive tasks. Startup has a 15-minute deadline. A manager restart
can resume enrollment or discovery, but ambiguous writes are never
repeated automatically. The Mac worker keeps its interactive flow.

To continue on an enrolled VM, select its existing worker in New session.
Check the session list for an existing worktree before repeating an interrupted launch.
Only the selected repository is cloned. The host layout starts Pi and a shell.
The DevX pilot repository also gets a services window. Other projects require
manual service startup and previews require separate publication.

**Finish VM** requests a snapshot stop for the entire VM, including other
sessions sharing it. Push durable changes before finishing. Closing a tab,
marking a session Done, or losing a connection never initiates a stop.
The broker enforces a four-hour maximum from allocation and sets the same
TTL at Boat. It drops access before requesting stop. A failed stop stays
visible for retry. **Pause** and normal lease expiry keep session links in
the sidebar for up to 14 days when Boat has a snapshot. Choose **Resume VM**
to start a new four-hour lease on the same VM. Hermes checks the repository
identity and VM label, renews enrollment and reconnects the worker. Existing
tmux windows can survive a warm resume. After a disk restore, use Pi or full
layout resume to restart processes. Finished VMs leave the DevX list. Boat
retains snapshots until expiry. Permanent deletion is outside DevX.

Removing the last session in the managed UI offers to finish the VM after
the worker confirms its session store is empty. Cancel to keep the VM.
Removing a worktree is destructive even if the VM is kept. Static workers
and sessions removed at the CLI do not trigger this prompt.

### Operator setup

- Single-host installations require no provider configuration. For managed
  installations, deploy the optional service in `deploy/boat` under a separate
  Linux user and group named `devx-boat`. Give the manager group access to
  its control socket and keep the broker state directory private (0700).
  Set `BoatSocket` in pilot.json to `/run/devx-boat/control.sock`.
- Install the Boat CLI, Python 3.11+, PyJWT with cryptography, curl, OpenSSH
  and systemd. Install broker.py, guest.sh and layout in /opt/devx-boat
  and generate the Linux worker bundle there with build-profile.sh using
  a reviewed pi-config checkout. Inspect prompts before publishing. The
  profile includes Pi prompts and DevX extensions. Mac-specific MCP servers,
  login files, history and Google credentials are excluded.
- Under /var/lib/devx-boat provide an empty leases directory, config.json
  with manager (owner HTTPS origin), pub (base64 Ed25519 public key) and
  proxy (local inference key), and private apps/OWNER.json files containing
  client_id, slug and pem. Only install private apps under the allowlisted
  accounts with contents and pull requests read/write. Each VM can request
  installation tokens only for its original repository ID while active.
- Use a dedicated devx-workers environment with credential and secret
  injection off. Log the broker account in with a short-lived environment-scoped
  Boat API key using `boat login --key-stdin`. Rotate before expiry. The pilot
  uses sandbox.create, sandbox.read, sandbox.stop, exec, file.write, ssh,
  environment.read, host and network.write. Add sandbox.resume to this key or use
  a separate environment-scoped sandbox.resume key under the broker's
  resume/.config/ascii/boat/config.json. No delete permission is needed.
- SSH ingress is restricted to the controller's public address at creation.
  Forward and reverse loopback tunnels carry the signed worker API and a
  restricted reporting, GitHub and inference gateway. Hermes relays these
  workers' browser traffic. Static workers keep their existing direct paths.
  The pilot expects manager port 7788 and CLIProxyAPI port 8317 on loopback.
  No new tailnet grants or shared VM login are needed. If the controller's
  public address changes, check the sandbox SSH allowlist before reconnecting.

### Let agents start Boat jobs over MCP

Off by default. Add `"AgentToken": "<openssl rand -hex 32>"` to the manager's
private pilot.json, and optionally `"AgentMaxVMs"` (VMs held at once,
default 3) and `"AgentMaxDaily"` (VMs started in 24 hours, default 20), then restart
the manager. Put the same token in a 0600 file on the machine running
`devx mcp pi` and set `pi_mcp.boat` there (see [Boat VMs](pi-mcp.md#boat-vms)).

The token reaches only `/v1/agent/`. It can start jobs, and read, message,
stop or finish jobs it started. It cannot see owner jobs, use a VM the owner
started, stop a VM the owner has worked on, open terminals, read the directory or reach static workers. Anyone
holding it can run prompts on Boat and spend VM time up to the VM limit.
