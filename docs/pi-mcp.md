# Managed Pi agents over MCP

`devx mcp pi` is a local, stdio-only MCP server that lets an MCP client
start Pi coding agents in new DevX sessions, send them follow-ups, and read
their results. **Every managed agent is an ordinary interactive Pi TUI in a
DevX tmux window.** A human can watch it, attach, and take control at any time.
Taking control stops remote prompts from being delivered until the human
releases it.

## Why this design

Before choosing a design I checked what the installed Pi (1.0.4) actually
supports:

| Option | What it would mean | Outcome |
|---|---|---|
| `pi --mode rpc` (headless) | A separate process that owns the conversation | Rejected. RPC and the TUI are separate processes. If one session file is open in both, they diverge. A human could not drop into the *live* agent. |
| tmux `send-keys` into the TUI | Type prompts the way a human would | Rejected. Delivery can't be verified, prompts can land in a shell or in a human's half-typed text, and there is no fence against a human typing at the same moment. |
| **Bridge extension inside the TUI** (chosen) | `pi -e devx-bridge.ts` in the interactive TUI, using `pi.sendUserMessage`, the `input` event (`source: interactive \| extension`), `agent_end`/`agent_settled`, `ctx.abort()` and `ctx.ui.getEditorText()` | One live process and one conversation. Human input is detected exactly, and delivery is confirmed. Proven with a real Pi (see Evidence). |

Before building on these APIs, I checked their behavior against a real
interactive Pi. The interactive TUI loads `-e` extensions.
`sendUserMessage` starts a visible turn. Keystrokes typed in tmux arrive as
`input` events with `source: "interactive"`. Aborting finishes with
`stopReason: "aborted"`. A process killed with SIGKILL can be resumed with
`--session-id`, and the earlier history is restored.

## Architecture

```
MCP client ──stdio──▶ devx mcp pi ──▶ piagent.Manager ──▶ ~/.config/devx/pi-agents/
                                                        agents/<pa_id>/{agent.json,tasks/,results/,events.jsonl,bridge.json}
                                                                   ▲ shared mkdir lock (agent.lock)
DevX session "<name>"  tmux window "pi-agent"                      │
   └─ pi --session-id <uuid> -e devx-bridge.ts  ◀── bridge: delivers / reports ──┘
         ▲ human: devx agent attach | devx session attach | DevX web terminal
```

- **IDs.** Agents use `pa_<12 hex>` and tasks use `pt_<16 hex>`. The Pi
  session ID is a UUIDv7 that DevX assigns and passes as `--session-id`. All
  three are written to disk before any side effect happens.
- **Idempotency.** `pi_start_task` and `pi_send` require an
  `idempotency_key`. A retry with the same key returns the original IDs and
  finishes any steps a crash interrupted. Reusing a key with a different
  request is an error.
- **Delivery.** The bridge checks the queue every 250 ms. It delivers the
  oldest waiting task only when all of these hold:
  - DevX holds the lease
  - Pi is idle and has no queued messages
  - the editor is empty (a human isn't typing)
  - this launch's nonce is current
  - the bridge runs in the bound pane

  It marks the task `running` under the lock, then calls `sendUserMessage`.
  The `input` handler confirms delivery under the lock. If a human took
  control in between, the handler returns `handled`, which drops the
  injection, and puts the task back in `waiting`.
- **Lease and fencing.** `agent.json.lease` is `{holder: managed|human,
  generation}`. These events move control to the human:
  - `devx agent takeover`
  - `/devx-takeover` in Pi
  - submitting any message in the TUI
  - pressing Escape on a remote turn

  Only a human can release control, with `devx agent release` or
  `/devx-release`. There is no MCP release tool. A relaunch rotates the
  launch nonce, so a stale Pi process is fenced out.
- **Task states.**
  - `waiting`, with a `waiting_reason`: `human_control`, `busy`,
    `queued_behind_other_task`, `bridge_starting_or_offline`,
    `pane_binding_stale` or `pending_delivery`
  - `running`, `completed`, `failed` or `cancelled`
  - `unknown`: the task was delivered, but the Pi process that held it is
    gone. Its outcome can't be known, so it is never retried automatically.
- **Delivery phase.** Every task also reports a `phase`. It separates what
  DevX did from what Pi did:

  | phase | meaning |
  |---|---|
  | `queued` | in the DevX queue; Pi has not seen it (`waiting`) |
  | `delivered` | the bridge handed it to Pi; Pi has not accepted it yet |
  | `accepted` | Pi's input pipeline accepted it (`accepted_at`). `accepted_as: "turn"` means Pi was idle, so the prompt started its own turn; Pi reports the delivery mode only while streaming. Any other value means Pi was already busy and queued the prompt internally as a follow-up. The bridge only delivers to an idle Pi, so that would be an anomaly, and it is recorded rather than hidden. |
  | `finished` | terminal: see `state` |

  `pi_start_task` and `pi_send` reply with `delivery: "queued"`. Queued is
  never reported as delivered, accepted or completed.
- **Agent states.** `idle`, `running`, `human_control`, `unknown` (stale
  heartbeat), `binding_stale` (the pane now belongs to another window),
  `pane_exited` or `not_launched`.
- **Restart and reconnect.** Nothing lives only in memory. Status reconciles
  disk state against tmux (`display-message -t %pane`, exact ID echo) and the
  bridge heartbeat (age, PID liveness, nonce, pane).
- **Events.** `events.jsonl` is append-only, with monotonically increasing
  `seq` values written under the shared lock. `pi_events(after_seq)` replays
  exactly what a client missed. `wait_seconds` (30 s max) blocks on the local
  log; nothing ever polls a model. This replaces the memory-only SSE for this
  feature; the existing SSE is unchanged.
- **Mid-task progress.** A task can run for hours, so the bridge (protocol
  3+) also reports what the agent is doing while it runs. After each
  completed assistant turn of an accepted DevX task it records the turn
  number, the time, the head of that turn's text and the name of the last
  tool the turn called. Each record is written to
  `results/<task>.progress.json` and appended to the event log as a
  `progress` event:

  ```json
  {"seq": 42, "type": "progress", "task_id": "pt_…", "source": "bridge",
   "data": {"turn": 7, "at": "2026-10-15T12:00:00.000Z",
            "excerpt": "Tests pass locally; now updating the docs.",
            "last_tool": "edit"}}
  ```

  - **Rate limit.** At most one progress record per task every 30 s. Turns
    in between are coalesced, and the newest turn is the one recorded when
    the interval allows. The first turn is recorded immediately. A turn
    still pending when the task settles is dropped, because the result
    supersedes it. Progress is never written after `task_finished`.
  - **Only the task's own turns.** Turns before Pi accepts the prompt, a
    human's own runs and (for a follow-up) the rest of an earlier run are
    not reported.
  - **Status.** `pi_status` returns `task.latest_progress` =
    `{at, turn, excerpt, excerpt_truncated?, last_tool?}`. `agent.latest_progress`
    (also in `pi_list_sessions`) is the same for the agent's `current_task`.
    The field is absent until a turn is recorded, and for a waiting task.
    After the task finishes, `task.latest_progress` is the last progress
    recorded before the result. Use `pi_result` for the result itself.
  - **Bounds and redaction.** The bridge stores at most 1200 characters of
    raw text. DevX applies the same credential redaction used for results
    *before* cutting to 500 bytes on a UTF-8 boundary, on every read (status
    and events). When the bridge had to cut the text, the trailing partial
    word is dropped so a cut credential cannot slip past the patterns. Tool
    names are bounded to 128 bytes. Progress events carry only these fields.
  - **Best effort.** Progress annotates running work and never gates it. A
    failed write is retried on a later tick and never affects the task or
    its result.
  - **Older bridges** (protocol < 3) report no progress: `latest_progress`
    is absent and no `progress` events are written. Everything else works
    as before, and `bridge_upgrade_needed` is true until a human relaunches
    the agent.
- **Model selection.** Never ask Pi to switch models with a `/model ...`
  prompt: prompts are delivered as chat messages, not slash commands, so
  it does nothing except spend a task.
  - **`pi_start_task` `model`** (optional) launches Pi with `--model`. Use
    `provider/model-id` (for example `anthropic/claude-sonnet-4-5`), or a
    bare model id that only one provider offers. DevX validates it before
    creating anything, against `pi --list-models` run with the owner's
    `pi_command` and `pi_args` (so extension providers count, and models
    whose provider has no auth do not). An unknown, unavailable or
    ambiguous model fails with `error: "invalid_model"`, `valid_models`
    (at most 300, then `valid_models_truncated`), `suggestions` and
    `started: false`. If the list itself cannot be read the call fails with
    `model_catalog_unavailable`. Omitting `model` launches on Pi's default,
    exactly as before, and never runs `--list-models`. The agent's `--model`
    comes after `pi_args`, so it wins over an owner default.
    A relative `pi_command` (for example `./bin/pi`) cannot be validated,
    since launches run it from the worktree, so a `model` request fails
    with `model_catalog_unavailable`. Use an absolute path or a command on
    `PATH`.
  - **`pi_send` `model`** (optional) switches an existing session. The
    switch travels with the queued task: right before delivering that
    prompt the bridge calls `pi.setModel`, and only then hands the prompt to
    Pi. The session stays on the new model afterwards. If the switch fails
    (model unknown to this Pi, no credentials) the task fails with
    `the prompt was not run` and the queue moves on. It never runs on the
    wrong model. A switch needs bridge protocol 4: for an older bridge (or one
    that has not reported since its latest launch) `pi_send` returns
    `model_switch_unsupported` and queues nothing. `pi_supersede_pending`
    keeps the replaced task's switch.
    If `pi.setModel` outlives the 60 s switch bound, the task fails and no
    further task is delivered until that switch settles, so it cannot change
    the model under a later task.
  - **Reporting.** `agent.model` in `pi_status` and `pi_list_sessions` is
    the model the agent's current Pi reports in its heartbeat (absent until
    it reports after a launch). `agent.launch_model` is the `--model` value
    DevX passed when it launched the current Pi, and is empty when DevX
    passed none, even if Pi then picked a model from `pi_args` or its own
    settings. It is stamped per launch and the bridge never changes it; use
    `agent.model` for the model actually in use. `task.model` (also
    `pi_result.model`, `pi_queue` items) is the model Pi was on when it accepted that task's prompt, and
    `task.requested_model` the switch requested with it.
  - **Relaunch.** The bridge writes every model change (a `pi_send` switch
    or a human's `/model`) back to the agent record and logs a
    `model_changed` event, so `devx agent relaunch` resumes on the model
    the session last used.
- **Bounded output.**
  - prompts: 64 KiB max
  - status excerpts: 4 KiB, taken from the end of the text
  - progress excerpts: 500 bytes, taken from the start of the latest turn
  - `pi_result` chunks: 16 KiB, addressed by a UTF-8-safe byte cursor
  - event pages: 200 events max and 60,000 encoded MCP result bytes, including
    both compatibility text and `structuredContent` and their JSON escaping.
    This caps the tool result itself, reserving 5,536 bytes for normal
    JSON-RPC framing; arbitrarily long client request IDs are not included.
    A page may stop before the requested count; continue from `next_after_seq`
    while `more` is true. The cursor advances only past events returned.
    If a single event cannot fit, `isError: true` / `error: event_too_large`
    reports `event_seq`, `last_seq`, `more: true` and an unchanged
    `next_after_seq`. Inspect the local agent `events.jsonl` to recover that
    event; no payload is echoed, truncated or silently skipped. Errors also
    obey the encoded-byte budget.

  Results, errors and event strings pass through credential redaction. This
  is defense in depth, not a guarantee.

## Harnesses: Pi and Antigravity

`pi_list_models` lists the harnesses and the models each offers now. The
harness follows from the model, so callers can normally omit `agent`:

| Request | Runs in |
|---|---|
| no `model`, no `agent` | `pi`, on its default model |
| any Gemini model, or `agy/<id>` | `agy-chat` (Antigravity) |
| any other model | `pi` |
| `agent: "agy-chat"` | Antigravity, if it offers the model |

- **Gemini never runs through a Pi provider over MCP.** Another provider's
  name for it, such as `google-ai-ultra/gemini-4-neon`, is mapped to
  Antigravity's. A name without an effort level gets high, then medium, low
  and xhigh, whichever exists first. The reply's `note` says so.
- **A mismatch starts nothing.** `agent: "pi"` with a Gemini model fails with
  `error: "wrong_agent"`, `use_agent` and `use_models`. `pi_send` cannot move
  a session to the other harness and fails the same way.
- **Same tools and rules.** Antigravity runs `agy acp` behind DevX's chat
  bridge, which hosts the same `devx-bridge.ts` that Pi loads. Queueing,
  leases, results, progress, cancellation and relaunch share that code.
  `pi_session_id` in the agent record is unused; the bridge heartbeat holds
  the Antigravity conversation id, which a relaunch reopens.
- **The pane** shows the conversation. Typing a message takes control.
  `/devx-release` returns it and `/stop` stops the turn. DevX Web shows the
  chat read-only.
- **Permission prompts.** Antigravity asks before running tools. The agent
  then reports `needs_human` and flags the session. A person answers by typing
  the option's number in the pane. MCP callers cannot answer. To run without
  prompts, the owner can set `agy_args: ["--dangerously-skip-permissions"]`.
- **Requirements:** `agy` signed in, and Node 22.6 or later.

## Boat VMs

With `pi_mcp.boat` set, `pi_start_task` accepts `host: "boat"` for a new
boat.dev VM, or the name of a VM an agent already started. `pi_list_models`
returns `hosts` with the models, projects and running VMs.

- VMs run Pi with the manager's CLIProxyAPI models only. Gemini, Antigravity
  and models the VM lacks are refused before anything starts. The same model
  under another provider's name is mapped, and `note` says so.
- One id (`boat_...`) serves as `agent_id` and `task_id`. `pi_status`,
  `pi_result`, `pi_send`, `pi_cancel` and `pi_finish_host` accept it.
  `pi_events`, the queue tools and artifacts do not. The model is fixed.
- Status and result cover the latest message in the conversation. A message
  still queued on the VM is not reflected until Pi starts it.
- `state: unknown` means the VM or its Pi cannot be reached. It does not mean
  the work failed.
- `pi_cancel` stops the current turn; messages queued behind it still run.
- The manager limits how many VMs agents hold and start per day, and stops
  each after four hours. Agents cannot stop a VM the owner has worked on.

## Queue controls

`pi_send` only **queues**. It never steers or interrupts a running turn. A
queued prompt is delivered as its own new turn, one at a time, only when:

- Pi is idle with no Pi-queued messages
- the editor is empty
- DevX holds the lease

Until the bridge hands it to Pi, a queued prompt can be inspected, edited,
replaced or cancelled:

| Tool | What it does |
|---|---|
| `pi_queue` | Read-only. Shows in-flight work, pending prompts in delivery order (at most 50, with `pending_total`), and recent outcomes. Pending prompts include `revision`, `phase`, `waiting_reason`, age and a 512-byte preview, redacted before truncation. |
| `pi_update_pending` | Replaces a queued prompt in place, keeping its task id and queue position. |
| `pi_supersede_pending` | Cancels a queued prompt and queues a replacement in the same position. The replacement gets a new task id, and the old task records `superseded_by`. |
| `pi_cancel` | Cancels a task. See below. |

Invariants:

- **Revisions.** Every task write, from Go or from the bridge, happens under
  `agent.lock` and increments `revision`. A bridge from before this change
  doesn't bump revisions. Edits still check `state: waiting` first, so a
  claimed prompt is never edited.
- **Compare-and-swap edits.** Edits require `expected_revision` to match the
  current revision. On a mismatch the call fails with `error: "conflict"`,
  the current revision, state and phase, and nothing is overwritten.
- **Delivered prompts are frozen.** The bridge's claim changes the state and
  revision under the same lock, so an edit can never change a prompt Pi
  already has.
- **Edit marks are never evicted.** Every applied edit's key is kept for
  the task's whole life, in the same atomic write as the edit. A retry with
  any earlier key is recognised, even after a restart. A task allows at most
  32 in-place edits. Beyond that `pi_update_pending` is refused
  (`error: "edit_limit_reached"`), and keys are
  never dropped to make room. Use `pi_supersede_pending` to keep changing it.
- **Idempotent edits.** Edits require an `idempotency_key`.
  - A retry with the same key and request returns the original result
    (`replayed: true`).
  - Reusing a key for a different request is an error.
  - Supersede fixes the replacement id first, then cancels the old task
    before creating the new one. After a crash, at most one copy is ever
    waiting, and a retry completes the same replacement.
- **Identity.** Edits name both `agent_id` and `task_id`. A task that
  belongs to another agent is `not_found`, and a retired agent accepts no
  edits.
- **Restarts.** Revisions and edit records are on disk, so a restarted MCP
  server sees the same state.
- **No editor or keystroke access.** Nothing reads or writes the Pi editor
  except the existing "is the human typing" check, and nothing sends
  keystrokes.

### Cancellation outcomes

`pi_cancel` reports `cancel_outcome`:

The outcomes fall into three distinct levels. A higher level is never
reported from evidence of a lower one.

1. **Requested:** DevX recorded the cancel request (`abort_pending`).
2. **Dispatched:** the bridge called `ctx.abort()` (`abort_sent`, then
   `abort_unconfirmed` if Pi does not settle).
3. **Settled:** Pi reported the turn finished (`aborted`,
   `finished_before_abort`), or the process holding it is gone
   (`outcome_unknown`).

| outcome | level | when |
|---|---|---|
| `cancelled_before_delivery` | settled | the task was still queued (allowed under human control too: queued work is not running work) |
| `cancelled_before_acceptance` | settled | the bridge had handed it to Pi but Pi had not accepted it; the bridge's input handler drops the injection, so Pi never runs it |
| `abort_pending` | requested | an accepted turn; the bridge has not acted yet |
| `abort_sent` | dispatched | the bridge recorded `abort_sent_at` under the lock, then called `ctx.abort()`, at most once per task. This proves the call was made, not that anything stopped. See "Task record vs event log" below for the rare case where the call is delayed by a tick or withdrawn. |
| `abort_unconfirmed` | dispatched | the abort was sent, but Pi has not settled within 30 s. Nothing is escalated: no keystrokes, no kill, no replay. Inspect the session. |
| `aborted` | settled | Pi's agent loop settled the turn as aborted |
| `finished_before_abort` | settled | the turn ended on its own first |
| `outcome_unknown` | unknown | the Pi process that held the turn went away (crash, exit, relaunch) before it settled |
| `abort_withheld` | not dispatched | the bridge refused to abort, with `abort_withheld` set to `human_control`, `control_changed_since_request` or `pi_has_queued_messages` |
| `superseded` | settled | replaced by `pi_supersede_pending` |

**Bridge protocol (mixed versions).** A running Pi keeps the bridge it was
launched with. Restarting or upgrading the MCP server does **not** refresh
it; only a human `devx agent relaunch` does.

- **What the bridge reports.** Each bridge reports `protocol` in its
  heartbeat. This build's is 4. Bridges from before versioning report
  nothing, which is read as 0.

  | protocol | adds |
  |---|---|
  | 2 | the running-cancel semantics below |
  | 3 | mid-task progress (`progress` events, `latest_progress`); cancel unchanged from 2 |
  | 4 | models: reports the current `model`, applies `pi_send` model switches before delivery, records each task's model |
- **What the agent view shows.** `pi_list_sessions` and `pi_status` show
  `bridge_protocol` and `bridge_upgrade_needed`. `bridge_upgrade_needed` is
  true for any live bridge older than this build's. A protocol-2 bridge
  still supports running cancel. It just reports no progress.
- **Cancelling a running task needs protocol 2 or later.** The task must
  be held by a live bridge that speaks at least protocol 2, whether or not
  Pi has accepted it yet. Otherwise `pi_cancel` returns `recorded: false`
  (with `required_protocol: 2`),
  nothing is written, and the error says why:
  - `bridge_upgrade_required`: the bridge holding the task is older. Only a
    human relaunch helps.
  - `bridge_unavailable`: there is no fresh heartbeat from the Pi process
    holding the task (stale, fenced, stopped, or a different instance). This
    may be transient, so retry or inspect. Relaunching would mark the
    running task unknown.
  - An older bridge doesn't drop unaccepted injections, so it would start a
    "cancelled" prompt.
  - It also aborts whatever turn is running, possibly a human's.
- **Queued work is always cancellable.** The bridge never sees a cancel of
  waiting work.
- **Cancels recorded before this gate existed** are reported as
  `abort_requested_legacy_bridge`. Only their eventual settle is observable.

**What "settled" does not prove.** `aborted`, a terminal task state and
`agent_settled` all describe Pi's **agent loop** and nothing more. DevX does
not track processes that tools or extensions spawn. Examples are a shell
command, or a subagent such as a research helper that started its own
children. Such a subprocess, or one of its descendants, may still be
running after the turn settles. An abort signal sent to a tool is not proof
that its process tree exited. DevX makes no claim about descendant processes.
Verifying them, and stopping them if needed, is an operator action outside
this interface.

Cancelling an accepted running turn is denied while a human holds control.
A task handed to Pi but not yet accepted can still be cancelled; that only
drops the injection. The bridge never picks a waiting task that has a
cancel request on it. The bridge
also re-checks at the moment it would abort: control must still be managed
at the lease generation the request was made under. Pi must also have no
queued messages, because in the TUI `ctx.abort()` moves Pi-queued messages
into the editor alongside a human's draft.

If an abort was withheld and the human has since released control, calling
`pi_cancel` again makes a new request. Repeating a cancel otherwise does
nothing.

One remaining window: the bridge checks control, records `abort_sent_at` and
releases the lock, then calls `ctx.abort()` in the same synchronous step.
A takeover that commits inside those few statements, which take
microseconds, still sees the abort land. The cancel was legitimately
requested under DevX control, and the event log shows the order. The bridge
doesn't call `ctx.abort()` under the lock, because Pi's settle handlers take
the same lock.

**Task record vs event log.** The task record is the authority; events
annotate it.

- **The bridge acts on saved decisions even without their event.** Once it
  has saved `abort_sent_at` or `confirmed_at`, it calls `ctx.abort()` or
  lets Pi run the prompt, even if the matching `abort_sent` or
  `task_started` event cannot be appended. The log may then be missing that
  one event; the task record is still correct.
- **When the task save itself reports failure** (it may still have landed),
  the bridge does not act in that step:
  - **An unconfirmed acceptance** is not injected. A `confirmed_at` that
    landed anyway is withdrawn, and the task goes back to waiting.
  - **An unconfirmed `abort_sent_at`** is owed. On the next tick the bridge
    re-checks the same gates (managed control at the request's generation,
    no queued messages):
    - If the gates still pass and the turn is still running, it calls
      `ctx.abort()` once.
    - Otherwise it withdraws `abort_sent_at`. If a gate failed, it records
      `abort_withheld` with `abort_not_dispatched`.
    - If the turn settles first, however it ends (completed, failed or
      interrupted), the mark is withdrawn too. An abort this bridge never
      dispatched is never reported as sent, nor as "aborted on request".

### Child results while a parent is busy

DevX has no parent/child relationship between managed agents and never
forwards results by itself. Each agent's result is durable on its own, and
can be read with `pi_status`, `pi_result` and `pi_events` while any other
agent is mid-turn. A client that forwards a child's result to a busy parent
with `pi_send` gets a **queued** task. It waits behind the parent's running
turn (`queued_behind_other_task`) and is delivered after that turn settles,
normally as its own turn (`accepted_as`). It is never steered into the
running turn.

Covered by `TestE2EChildResultWhileParentBusyIsQueuedNotSteered`.

Out of scope and deferred:

- automatic forwarding
- dependencies between tasks, such as `depends_on`
- linking or authorizing parent and child agents

These need their own design: identity, authorization, and what happens when
the child is cancelled or its outcome is unknown.

### Steering and interrupts

There is no steer tool, by design. Pi 1.1 gives extensions no way to look
at or withdraw a message it has queued, and an abort moves such messages
into the human's editor. So a steer can't be safely cancelled, and it could
end up mixed with human input.

The only bounded interrupt is cancelling a running task, under the rules
above. A future steer would need all of these:

- a managed lease and an empty editor
- a running turn that is DevX's own and already accepted
- at most one outstanding steer
- a `steer_sent` phase that can't be revoked
- a Pi API for removing queued messages

## Safety boundaries

- **Transport:** stdio only, with no network listener.
- **Tools:** a fixed allowlist of `pi_list_sessions`, `pi_list_models`, `pi_start_task`,
  `pi_send`, `pi_status`, `pi_result`, `pi_events`, `pi_cancel`,
  `pi_queue`, `pi_update_pending` and `pi_supersede_pending`. Unknown tool
  names and unknown arguments are rejected. There is no shell/exec tool,
  no steer or keystroke tool, and no takeover or release tool. A relay in
  front of this server, such as Agent Shed, can expose fewer tools. Each
  write tool is a separate grant.
- **Starting agents:** `pi_start_task` only works for projects listed in
  `pi_mcp.allowed_projects`, and only creates a **new** session. If the
  session, its branch, its worktree path or a same-named tmux session
  already exists, the call is denied. MCP cannot attach to or control
  sessions that DevX didn't create through this interface.
- **Local-only sessions:** managed sessions are created in local-only mode,
  not through `devx session create`. The record carries a `local_only`
  marker bound to the agent id. The session gets:
  - no service ports or routes
  - no `.envrc`, `.tmuxp.yaml` or bootstrap files
  - no project template windows (no editor Pi, no services)
  - no Caddy/Cloudflare sync

  Its branch starts from the latest default branch on origin, as in
  `devx session create`, unless the project has `auto-pull false`. The fetch
  gets 10 seconds; after that the last fetched version is used. If origin has
  no such branch, it starts from the project folder's current commit. The
  folder itself is not updated. `pi_start_task` returns `warnings` when the
  code may be out of date or local commits were left out. Resuming an
  interrupted start keeps the branch it already made.

  Its tmux session has one inert `devx-local` window plus the `pi-agent`
  window. Caddy, the Cloudflare tunnel, the health check and the web API
  skip any marked session, even if ports or routes are later added to its
  record by hand. `devx session rm` on it does no shared route sync and runs
  no project cleanup command. A missing or foreign marker is a permission
  denial; nothing is adopted.
- **Cancellation:** `pi_cancel` on an accepted running turn is denied while a
  human holds control. The bridge withholds an abort if control changed after the request
  (see [Cancellation outcomes](#cancellation-outcomes)).
- **Prompt delivery:** prompts are never typed into tmux. The launch script
  holds the pane with `tail -f /dev/null` after Pi exits, so there is never a
  shell in that pane.
- **Bridge scope:** the bridge is written to the DevX state dir and loaded
  with `-e` only for managed agents. It is never installed globally.
- **Out of scope:** push, PRs, merges, deployment and credential handling.
  Redline's quota scheduler is not involved.

## Configuration

```yaml
# ~/.config/devx/config.yaml
pi_mcp:
  allowed_projects: [devx]        # required; empty denies every start
  pi_command: pi                  # optional
  pi_args: []                     # optional, e.g. ["--model", "..."]
  agy_args: []                    # optional `agy acp` arguments for Antigravity agents
  boat:                           # optional: allow host: "boat"
    manager: https://...          # DevX manager origin
    token_file: /abs/path         # its AgentToken, mode 0600
  pass_env: []                    # optional env var names copied into the launch script
```

MCP client config: `{"mcpServers": {"devx-pi": {"command": "devx", "args": ["mcp", "pi"]}}}`

To allow every current and future registered project, use
`allowed_projects: ["*"]`. Quote the asterisk so YAML treats it as a string.
Only the complete `"*"` entry is a wildcard; other entries match aliases
exactly. Missing or empty lists still deny every start. Sessions must still
belong to registered projects, and artifact session restrictions, exclusions
and upload settings still apply. `pi_list_sessions` reports the `"*"` entry
in `allowed_projects` to indicate this policy. Restart existing `devx mcp pi`
processes after changing the launch policy; artifact policy reloads per call.

**Only the owner's file sets the launch policy.** `allowed_projects`,
`pi_command`, `pi_args` and `pass_env` are read directly from the owner's
global DevX config (`~/.config/devx/config.yaml`, or the file given with
`--config`) each time a `devx mcp pi` or `devx agent` command starts.
A project's `.devx/config.yaml` and `DEVX_*` environment variables never
affect them, even when DevX runs inside that project, so a repository
cannot widen the start allowlist or choose the executable, arguments or
environment of managed agents. Project configs still apply to every other
setting.

The file gets the same checks as the artifact bridge policy (below):
- a regular file, at most 1 MiB;
- owned by the current user, not writable by group or others;
- strict types: lists of non-empty strings, and `pi_command` a non-empty
  string;
- no duplicate keys, YAML aliases or merge keys on these paths.

This is stricter than earlier builds, which read these keys through the
general config loader. These forms are now rejected as invalid:
- unquoted numbers in lists (write `pi_args: [--n, "4"]`);
- a space-separated string for a list;
- a null value.

These are now ignored, which leaves no allowed projects (every start is
denied, but relaunch is not blocked and nothing is reported):
- an upper-case `PI_MCP` key;
- `config.yml` or `config.json` in place of `config.yaml`.

If any check fails, DevX starts nothing: every `pi_start_task` and
`devx agent relaunch` is refused, and `pi_list_sessions` reports no allowed
projects. MCP clients get a generic denial. The detailed load error goes
to the `devx` process's stderr. Listing, status, inspect, takeover,
release and session removal keep working. A missing file means no allowed
projects.

These settings are read once when the process starts (see "Separate
settings" below). After fixing the file, start a fresh `devx mcp pi`
child; a running one keeps refusing. `devx config get pi_mcp.*` uses the
general loader, so inside a project it can show a value that is not
enforced.

## Artifact bridge

Remote clients can exchange explicitly registered files with a managed
agent's session through three extra tools. The policy lives in the owner's
global DevX config (`~/.config/devx/config.yaml`, or the file given with
`--config`):

```yaml
pi_mcp:
  allowed_projects: [...]        # shared with pi_start_task
  artifacts:                     # optional block; every key optional
    read: true                   # default true: devx_artifact_list + devx_artifact_read
    upload: false                # default false: devx_attachment_upload
    sessions: [name, ...]        # optional restrictive allowlist (present, even [], = only these)
    exclude_sessions: [name]     # optional, always subtracted
    exclude_projects: [alias]    # optional, always subtracted
    max_upload_bytes: 10485760   # default 10 MiB, ceiling 25 MiB
```

**Defaults.**
- **Read is on.** If `sessions` is absent, every session available through
  the MCP path in an allowed project is eligible, minus the exclusions (see
  "Session eligibility" below).
- **An explicit `sessions` list restricts.** Only the listed sessions are
  eligible. An empty list exposes nothing. Exclusions still apply.
- **Upload is off.** Even with `upload: true`, uploads need an explicit
  `sessions` list naming the session. Uploads never use the default-wide
  read scope.
- **No allowed projects, nothing eligible.** With no `pi_mcp` block or an
  empty `allowed_projects`, nothing is eligible.

**Session eligibility.** One predicate decides whether an agent is the
unambiguous owner of a live session. It is re-evaluated on every call, for
the default scope and explicit lists alike:
- the agent record exists, is not retired, and has a project and session;
- the DevX session record with that name exists, its absolute path equals
  the agent's worktree, and its project (if recorded) equals the agent's;
- it is a host session (not a container target);
- an ownership marker, if present, names this agent: `local_only.agent_id`
  for sessions created by `pi_start_task`, `managed_agent` for adopted
  sessions. Both markers at once, or either naming another agent, is a
  conflict and always denies; no policy setting overrides it;
- **session instance:** every DevX session record has a random,
  stable `instance_id`, assigned when DevX creates the record and never
  changed by later saves. Removing a session and creating one with the
  same name and path gives a different id. Every agent records the
  instance it was bound to (`session_instance_id`, set by `pi_start_task`,
  by adoption, or by the reviewed migration below):
  - a bound agent is eligible only while its session record carries that
    same id. A recreated session never matches, whatever its name, path,
    timestamps or markers, even if the clock was rolled back or an old
    record was restored over it;
  - if an older DevX binary rewrote the record and dropped the field, the
    record's `created_at` must equal, to the nanosecond, the
    `session_created_at` the agent recorded at binding. Old writers keep
    `created_at`; a recreated record gets a new one. The migration
    restores the dropped id;
  - an agent from before instance ids that hasn't been migrated is
    eligible only while a marker on its session names it, the session
    record is no newer than the agent, and the record has no instance id.
    A marker alone isn't proof: before instance ids, relaunching an
    adopted agent re-marked whatever session had the name. Otherwise it
    stays denied until the owner binds it with the reviewed migration;
- no other non-retired agent claims the same session, and no other live
  agent or other session record uses the same worktree.

Relaunch and adoption replay only **verify** the binding: they never
write a marker or rebind. A bound adopted agent verifies by instance,
even if an older writer dropped its marker. An unbound legacy agent needs
its marker until it's migrated. An agent whose session was recreated must be
adopted again deliberately (which creates a new agent) or retired.
`devx session rm` retires the marker's agent and every agent bound to
that exact instance, even if an older writer dropped the marker.
`devx session clear` uses the same retirement rules for each successfully
removed session. Failed sessions stay registered for retry.

**Migration: `devx session instances`.** Records created before
instance ids have none. The migration assigns them and binds each agent
to its session, but only when the evidence is unambiguous:
- **Read-only dry run by default.** It only reads the records. It creates
  no key, lock, backup or other file, and changes none; the background
  update check is skipped for it. It prints the
  exact applicable plan and its hash. There's no key: the id for a record
  without one is a hash of that record's own name, path and exact
  `created_at` (`DeriveInstanceID`). The dry run therefore shows the ids
  `--apply` will write, and the hash stays the same until a record
  changes. Instance ids are identifiers, not secrets: callers never
  supply them, and they're only compared with DevX's own records.
- **Binds only clear cases.** An agent is bound automatically only if its
  session carries a **local-only** marker naming it and all of these hold.
  That marker is written into the record by the agent's own start and was
  never re-written onto another record. Anything else is listed with its
  reason and left unchanged:
  - its session exists at the agent's worktree with the same project;
  - no marker names another agent;
  - there's no duplicate claimant or shared worktree;
  - the session record was created no later than the agent, whatever the
    marker;
  - the record carries no instance id the migration didn't derive itself.
- **Unmarked and adopted agents are candidates, never automatic.** These
  agents are listed as `candidate_needs_owner_confirmation`:
  - an agent whose session has no marker naming it. Only name, path and
    creation-time ordering link them, and that's ambiguous: the timing
    check is evidence, not proof.
  - an adopted agent whose session has an adoption (`managed_agent`)
    marker naming it. Before instance ids, relaunching an adopted agent
    re-marked whatever session had the name, so the marker may be an
    artifact and only timing would remain.
  - The owner binds a candidate only by naming it: `--confirm
    <agent-id>`, for the dry run and again for `--apply`.
  - Confirmation is part of the plan hash, so a hash reviewed with one
    confirmation set can't apply with another.
  - Confirming an agent that isn't a clean candidate (skipped, marked or
    unknown) is reported, and `--apply` refuses it.
  - The binding records its basis (`marker`, `owner_confirmed` or
    `event_log`) in the journal and in the agent's
    `session_instance_bound` event. Apply refuses a binding without one,
    and a `marker` binding whose marker changed after review.
    Restoration from the event log ignores binding events without an
    accepted basis.
  - Unconfirmed candidates stay unbound. The bridge's legacy rule needs a
    marker and a session record without an id, so once `--apply` gives
    their session an id, the bridge denies them (fail closed).
    Unconfirmed adopted candidates can still be relaunched through their
    marker. Confirm them in a later run, or adopt them again.
- **Restores dropped bindings.** If an older binary rewrote an agent's
  `agent.json` and dropped its binding, the plan restores it from the
  agent's append-only event log (`restore_agent_binding`), but only if
  the session is still that exact instance. It never makes a new binding.
  Old writers can also drop a session's id; the plan restores the id the
  agent is bound to.
- **Apply.** `--apply <plan-hash>` re-plans and refuses unless the hash
  matches. It then backs up `sessions.json`, every agent record it
  touches and the plan to `~/.config/devx/backups/session-instances-*`.
  It journals each write before making it and re-checks every step
  against the latest records under their locks; anything changed since
  the review aborts with "records changed".
- **Skipped agents lose legacy access.** A marked legacy agent that the
  migration skips loses bridge access once its session gets an id: the
  legacy rule requires an id-less record. That's intended (fail closed).
  Resolve skipped agents before applying, or adopt them again afterwards.
- **Repeatable.** Every step skips work that is already done. After an
  interrupted apply, run the dry run again and apply the new (smaller)
  plan.
- **Rollback.** `--rollback <backup-dir>` removes exactly the values the
  journal records, and only where the record still holds them. Ids that
  restored an agent's existing binding are kept. Undoing a restore taken
  from the agent's event log removes the binding from `agent.json` but not
  the logged history (event `session_instance_restore_undone`), so the
  agent stays restorable by a later run, as before the apply. Roll back the newest
  run first: a later run may have written identical values, so rolling
  back an older run needs `--force-older` (runs already rolled back don't
  count). Every apply gets its own backup directory.
- **Writes only these fields.** Only `instance_id` on sessions and
  `session_instance_id` / `session_created_at` on agents are written,
  plus an agent event. Worktrees, tmux sessions, Pi conversations,
  leases and markers are never touched. Output contains names, ids,
  reasons and timing differences, never file contents or secrets.

**Lost local-only markers: `devx session markers`.** The instances
migration never restores markers. If an older-schema writer stripped the
`local_only` marker of an MCP-created agent's session, relaunch is denied.
`devx session markers --backup <file>` plans restoring the exact marker
from reviewed backups. It only does so when the agent's creation event,
the live tmux tag, ordering, path, project, claimants and the backups all
agree, and only for agents the owner names with `--confirm`. It is applied
against a hash, journaled and reversible. See
[session-marker-repair.md](session-marker-repair.md). From this version on,
DevX also preserves unknown fields of the store, each session record and
the local-only marker, so this and later builds no longer strip those
fields when newer builds add them (older binaries still do).

**Old writers.** A `devx` binary from before this change can rewrite
`sessions.json` and drop `instance_id`, or rewrite `agent.json` and drop
`session_instance_id` / `session_created_at`. Examples are a
long-running `devx web` and old relay `devx mcp pi` children. Neither
grants access:
- a session without its id is matched only by the exact created_at;
- an agent without its binding falls back to the strict legacy rule
  until the migration restores the binding from its event log.
Run the dry run again after upgrading every DevX process; it restores
dropped ids. Upgrade or restart old DevX processes before the
migration so they stop dropping fields.

`pi_list_sessions` is an **inventory**, not an eligibility list. It returns
every agent record, including retired agents and agents whose session was
removed, moved, or is claimed by another agent, plus `allowed_projects` for
information only. The bridge never widens to those records; only agents
passing the predicate above and the owner policy are eligible.

Inventory responses are paginated. `pi_list_sessions({})` returns at most
20 combined agent/project entries; `limit` accepts 1–100. The complete
encoded MCP tool result is also bounded to 60,000 bytes, so a page may
contain fewer entries. Follow `next_cursor` until `eof: true`, including
pages with an empty `agents` array: projects follow agents and are paginated
too. Both arrays are always present. All existing agent-summary fields are
preserved, and compact JSON text duplicates `structuredContent` for clients
that only consume text.

Agents sort by immutable agent ID; projects sort by alias. Cursors are opaque
and tied to inventory membership and the configured project list. If either
changes, the call fails with an instruction to restart without a cursor;
records are never silently skipped. Status is reconciled live for each page,
not frozen across pages. Retirement/state changes do not remove an agent or
invalidate its cursor. A single entry that exceeds the encoded budget fails
explicitly rather than returning an incomplete or silently truncated record.

Upgrading from the argument-free schema requires refreshing/approving the
`pi_list_sessions` tool definition at the gateway and refreshing the client's
tool catalog. Existing `{}` calls remain valid but now return the first page.
No additional tool or session access is introduced.


**Reload, no restart (once running a build with reload).** The policy is
re-read and validated on every `tools/list` and every tool call, and the
agent and session records are re-read on every call. Once a `devx mcp pi`
process from a reload-capable build is running, changes apply on the next
call without restarting it or the Agent Shed relay. That includes:
- enabling or disabling read or upload;
- adding or removing sessions and exclusions;
- changing `allowed_projects`;
- retiring agents and removing sessions.

Revoking access between two chunks of a read stops the next chunk.
Exceptions:
- **Gateway approval.** Turning a capability on adds tool definitions,
  which the Agent Shed gateway (and the relay's `allowed_tools`) must
  separately allow and approve. Tool definitions are fixed text and never
  depend on policy values, so changing session scope never invalidates an
  approved definition.
- **New binary.** Installing a new `devx` binary does not change a
  `devx mcp pi` process that is already running. The relay keeps reusing
  its existing child, and its idle eviction only happens when it starts
  another child, so it is not a reliable way to switch. After installing,
  start exactly one fresh child (restart the relay, or end only its
  `devx mcp pi` child), then confirm that the new child started after the
  install before relying on live reload. After that, scope edits reload
  dynamically.
- **Separate settings.** `pi_start_task`/`pi_send` settings (`pi_command`,
  `pi_args`, and so on) are still read once at process start. That includes
  the `allowed_projects` value that `pi_start_task` enforces and
  `pi_list_sessions` reports. Until the child restarts, these can differ
  from the bridge's live value.

**Fails closed.** If the config can't be read or doesn't validate, the
bridge lists no tools and answers every bridge call with `unavailable`
until the file is fixed. These are all errors, never a fallback to
defaults:
- an unknown key under `pi_mcp.artifacts` (for example, `session:`);
- a wrong type, or null;
- a duplicate key;
- a YAML alias or merge key;
- unparseable YAML;
- an oversized file, or a FIFO or other non-regular file;
- a file not owned by the current user, or writable by group or others
  (another local user could otherwise widen the scope).

Project-level `.devx/config.yaml` files and `DEVX_*` environment variables
never affect the bridge policy.

**Migration from 39e4a9a.** In 39e4a9a, read and upload defaulted to off
and `sessions` was required. Now:
- **Configs with an explicit `sessions` list keep exactly their scope.**
  The fixture-only live config behaves identically.
- **Configs with no `artifacts` block** now get read access across all
  sessions available through MCP in allowed projects, including marker-less
  legacy and adopted sessions. To keep the bridge off, set `read: false` or
  `sessions: []` before upgrading.
- **`read: false` or `upload: false`** behave as before.
- **Exclusions and live reload** (`exclude_sessions`, `exclude_projects`)
  are new.

**Trust boundary.** `devx mcp pi` receives no caller identity. The Agent
Shed gateway authenticates the principal and checks that principal's
reviewed per-tool grant on the `devx-pi` relay app, then forwards only the
tool name and arguments. The `agent_id` argument is chosen by the caller.
DevX cannot tell whether a particular caller may see a particular session.
It enforces only the owner's policy:
- Any principal granted a bridge tool can use it on every eligible
  session, and on no others.
- Under the default-wide scope, "eligible" means every session available
  through MCP in every allowed project (see "Session eligibility").

Per-principal or per-session separation would need the gateway to pass a
verified principal (or a per-binding scope) to the relay, and that doesn't
exist today. Grant the bridge tools only to principals that may see every
eligible session.

On every call DevX also checks the session eligibility predicate and that
the project is allowlisted and not excluded.

**Eligible files.** Only files registered in the session's existing artifact
manifest (`<worktree>/.artifacts/manifest.json`, the same store as
`devx artifact add/list` and the web artifact pane). There is no parallel
registry and no general path argument anywhere. Uploads go only to
`.artifacts/attachments/` and are registered in the same manifest with tag
`remote-attachment` and agent `remote-upload`.

**Scope checks on every call.**
- The `agent_id` must exist and not be retired.
- Its project must be in `pi_mcp.allowed_projects`.
- Its DevX session must still point at the agent's worktree, with the same
  project, and must not be owned by another agent (local-only marker or
  adoption).

Unknown and unauthorized agents get the same `permission_denied`. Artifact
IDs (`dxa_<24 hex>`) are derived from agent + session + manifest id, so an
ID from one session is `not_found` in every other.

**Reading.** `devx_artifact_list` returns:
- the opaque id;
- title, type and MIME type (from the extension);
- size and retention;
- content `version` (`c_` + 24 hex of SHA-256) and `checksums.sha256`.

`devx_artifact_read` returns one chunk:
- text in UTF-8-safe chunks of at most 16 KiB (`next_offset`/`eof`);
- PNG/JPEG/GIF/WebP files of 40 KiB or less, starting at offset 0, as an MCP
  `image` content block (bytes must sniff as the declared type; SVG never
  does);
- anything else as base64 chunks in `structuredContent.data_base64`.

Every chunk carries `chunk_sha256` and the full-file checksum. Every result
stays below 60,000 bytes because the Agent Shed gateway caps results at
64 KiB.

**Version semantics.** DevX artifacts are mutable files with a stable
manifest ID and no content history. A read may pin `version`. If the file
changed since, the read fails with `version_mismatch` and reports
`current_version`, so chunks of different contents are never mixed.
Earlier contents are not retrievable. Each read hashes the file and slices
the chunk in the same pass, with `fstat` before and after; a concurrent
change returns `changed_during_read`. Checksums are cached in-process by
path, device, inode, ctime, size and mtime. Any write changes ctime, so
cached data can't describe changed bytes. A read that hits the cache reads
only its window with `pread` and requires an identical `fstat` before and
after. A full 32 MiB download takes 2,048 calls of about 1.5 ms each
locally (measured); a cold hash takes about 25 ms.

Text chunks are shortened on a character boundary so the JSON-escaped text
(sent twice: in the content block and `structuredContent.text`) stays
within budget. Text made entirely of escape-heavy characters (`<`, control
characters) yields about 4,500 bytes per call; ordinary text yields 16 KiB.
Images larger than 40 KiB aren't returned inline. Read them with
`encoding: base64` (a 300 KB screenshot takes 19 calls). Nothing is ever
resized or substituted.

**Path safety.** The manifest and every file are opened component by
component with `openat(O_NOFOLLOW)` from the worktree, so a symlink
anywhere fails, including `.artifacts`, `manifest.json`, or a directory
swapped in after validation. A race test flips a parent directory to an
outside symlink thousands of times and never reads outside content.
Uploads are published the same way:
- the attachments directory is opened without following links;
- bytes go to an `O_EXCL|O_NOFOLLOW` temp file;
- the temp file is published with `linkat`, which fails instead of
  replacing an existing name, so the next free `name-N.ext` is used;
- the manifest entry is then added through the same no-follow chain: one
  descriptor for `.artifacts`, the shared `.manifest.lock` flock (the same
  lock `devx artifact add` takes), the manifest read with
  `openat(O_NOFOLLOW)`, and the new manifest written to an
  `O_EXCL|O_NOFOLLOW` temp file and swapped in with `renameat`. Swapping
  `.artifacts` for a symlink at any point cannot redirect any of these
  writes. If registration fails, the just-published file is removed.
The leaf must also be:
- a regular file with one link (no FIFOs, devices or hard links to files
  elsewhere);
- at most 32 MiB.

Error messages contain no absolute paths or file contents. On platforms
without `openat`/`O_NOFOLLOW`/`linkat` (Windows), both capabilities are
forced off and the bridge fails closed.

**Uploads.** `devx_attachment_upload`:
- **Chunking.** Each call carries at most 8 KiB, keeping base64 arguments
  under the gateway's 16 KiB argument bound. Every chunk repeats the same
  `idempotency_key`, `filename`, `mime_type`, `size` and `sha256`, plus its
  `offset`.
- **Offsets.** Chunks are accepted only at the current received offset. A
  repeated chunk with identical bytes is acknowledged. A call without
  `data_base64` reports `next_offset`, so an interrupted client can resume.
- **Staging.** Partial bytes are staged under
  `~/.config/devx/pi-agents/artifact-bridge/uploads/<agent>/`, never inside
  a worktree.
- **Limits.**
  - At most 8 incomplete uploads per agent. Staged bytes with no progress
    for 24 hours are dropped.
  - Per session, at most 200 remote attachments and 512 MiB of them in
    total (registered entries tagged `remote-attachment`, measured on
    disk). The quota is checked under the manifest lock; when it's full,
    uploads fail with `limit` until attachments are removed with
    `devx artifact rm`.
  - Completion records (which let a finished upload be replayed) are kept
    for 30 days.
- **Verification.** When the last byte arrives, the declared size and
  SHA-256 are checked, then the content: PNG/JPEG/GIF/WebP/PDF magic bytes,
  UTF-8 with no NULs for text/Markdown/CSV, and valid JSON for JSON. Only
  then is the file published and registered (see "Path safety"). Publishing
  never overwrites: a name collision gets a `-2` suffix. No "assets" are
  recorded from uploaded Markdown. If any check fails, the staged bytes are
  discarded. If the stored file fails read-back verification, the upload
  attempt is discarded (retry with a new key) and the registered entry
  stays visible with its actual checksum.
- **Allowed types.** HTML, SVG, scripts and archives are refused.
- **Idempotency.** Reusing a key with different metadata is `conflict`.
  After completion, the same call returns the same artifact
  (`replayed: true`).
- **Response.** It includes `local.manifest_id`; the local Pi agent resolves
  the file with `devx artifact url <manifest_id> --local` or reads
  `local.path` in its worktree.

**Task results.** When reading is enabled, `pi_status` adds `artifacts`:
entries registered in the agent's session between delivery and finish
(+30 s), excluding remote attachments, at most 20. The field is omitted
otherwise, so existing clients are unaffected.

**Retention.** Attachments and artifacts follow normal DevX artifact
retention. `session` entries go with the session's worktree. `devx artifact
archive <manifest-id>` copies them to the project archive on session
removal. Nothing in the bridge deletes registered artifacts. Agent Library
publication is a separate, optional, human step.

**Not provided.**
- download URLs or public links;
- remote URL fetches;
- rendering of HTML/SVG;
- MCP `resources/*` (the Agent Shed relay carries `tools/*` only).

## Human controls

| Action | How |
|---|---|
| See all managed agents | `devx agent list` (also visible as normal sessions in DevX TUI/web) |
| Inspect without touching | `devx agent inspect <id>` (pane snapshot), `devx agent status <id>` |
| Drop in | `devx agent attach <id>`, `devx session attach <session>`, or the DevX web terminal → window `pi-agent` |
| Take control | `devx agent takeover <id>`, `/devx-takeover`, or just type a message / press Esc in Pi |
| Give control back | `devx agent release <id> [--drop-queued]` or `/devx-release` |
| Recover a crashed Pi | `devx agent relaunch <id>` (same Pi session ID, history restored) |
| Recover everything after a crash/reboot | `devx session recover [--dry-run] [--since 24h]` (recreates tmux sessions, relaunches crashed agents) |

Inspecting is read-only. Attaching only lets you watch until you type
something. Taking control fences out remote prompts.

## Limitations

- **Host sessions only.** Docker and Gatepost targets are rejected when an
  agent starts.
- **The bridge must load.** If Pi starts without it (for example, a
  user-level setting disables `-e`), the agent shows up as `unknown`, its
  tasks stay `waiting`, and nothing is injected.
- **Racing a human submit.** If a human submits text in the moment between
  the bridge's idle check and its `sendUserMessage`, Pi runs input handlers
  in call order. If the human's input lands first, the lease moves to the
  human and the remote prompt is fenced (`delivery_fenced`). If the remote
  prompt lands first, it is confirmed, and the human's message is queued
  behind it as a normal Pi follow-up. The explicit-takeover race is
  exercised by a real-Pi test. For the human-submit race, the human-first
  order is tested deterministically (`TestE2EHumanEnterBeatsPendingRemoteSend`);
  the remote-first order is reasoned from Pi's ordering.
- **Mid-turn takeover doesn't stop the current turn.** A task that already
  reached Pi keeps running. The human sees it and can press Esc.
- **Redaction is pattern-based.** It catches common credential formats only:
  known provider keys, URL passwords, and values named like a secret in
  `.env`, YAML or JSON text.
- **Dispatch needs a live Pi TUI.** Prompts are delivered only while Pi is
  running in the pane. If Pi exits, the agent shows as `pane_exited` until
  `devx agent relaunch` (or `devx session recover` after a crash or reboot).
- **Pane ids are per tmux server.** A restarted server numbers panes from `%0`
  again, so an agent's saved pane id can name an unrelated pane. A pane is
  treated as the agent's only if it was started with that agent's
  `launch.sh` (`pane_start_command`); otherwise it is reported as
  `pane_foreign` and relaunch opens a new `pi-agent` window instead of
  respawning it. Launches of one agent are serialized by a per-agent
  `launch.lock`.

## Test isolation (tmux)

Tests that start tmux must use `internal/tmuxfixture`:

- **Private socket.** Every command runs as `tmux -S <fixture-dir>/tmux.sock`.
  The fixture dir is created by the fixture itself and recorded in
  `owner.json` with a random nonce. The child environment has `TMUX`,
  `TMUX_PANE` and `TMUX_TMPDIR` removed.
- **Rejected before execution:**
  - global options from callers (`-L`, `-S`, `-f`, …)
  - `;` command chaining
  - `kill-server`, `start-server` and `source-file`
  - missing, relative, default, inherited (`$TMUX`) or unowned sockets
  - a tampered ownership record
- **Cleanup scope.** Cleanup only runs `kill-session -t =<name>` for
  sessions recorded through `NewSession`. It never kills a server. Every
  executed argv is written to `commands.log`, and the piagent E2E harness
  asserts on that log.
- **Package guard (`cmd`, `session`, `web`).** `TestMain` calls
  `tmuxfixture.RunGuarded`. That installs a test-only `tmux` wrapper first
  on `PATH`, which is the test binary re-executed in wrapper mode.
  - **Every real exec is pinned.** Each tmux exec reached by these tests,
    whether direct, through production code or through tmuxp/libtmux, runs
    as `<abs real tmux> -S /tmp/dxtw-*/tmux.sock …`. `TMUX`, `TMUX_PANE`
    and `TMUX_TMPDIR` are removed, and ownership is verified first.
  - **Same refusals as the fixture.** `kill-server` and the other refused
    commands, caller `-L`/`-S`/`-f`, `;` chaining, and default, missing or
    unowned sockets are all rejected before exec.
  - **Fake HOME.** `HOME`/`XDG_*` point at a fake test store, so
    `sessions.json` side effects never touch real metadata.
  - **Cleanup.** After the tests, sessions on the owned socket are killed
    by exact name. The server is never killed.
  - **Former opt-in removed.** The previously gated legacy tests run under
    the wrapper. The `DEVX_ALLOW_UNSCOPED_TMUX_TESTS` opt-in is gone.
