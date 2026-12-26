# Durable jobs for explicit workers

The queue is an opt-in part of the [session manager](session-directory.md).
It is independent of session reporting. It never starts an agent, reads a
worker checkout or selects another worker in response to an outage.

## Enable the queue

In the private manager `access.json`, add two fields alongside the existing
owner, workers and optional viewer. Generate a fresh value for each placeholder
with `openssl rand -hex 32`. Use a separate runner token per machine. Every
runner must already have a reporting ID. Never configure the management-only
host as a runner.

```json
{
  "job_key": "<64 hex characters>",
  "runners": { "mac": "<new runner credential>" }
}
```

The owner can submit, inspect and cancel jobs. A runner can only claim jobs
for its own ID and report their progress. The reporter and viewer credentials
have no job access. Protect the job key separately from database backups.
The manager seals prompts using AES-256-GCM, with the immutable spec as
associated data. It keeps a keyed fingerprint for idempotency after prompt
removal. Keep the key stable across restarts and moves. Drain outstanding
jobs before rotation. Protect the manager directory, backups and transport.
The manager can decrypt queued prompts. Never put secrets in job metadata.

## Protocol

Use bearer authentication and JSON over a private HTTPS origin or loopback.
Runner calls must include `X-DevX-Worker` matching the credential.

`POST /v1/jobs` accepts an owner-generated request such as the following.
Substitute the full local Git commit ID, the configured SHA-256 profile
digest and a launch deadline within the next 24 hours. Generate a fresh
lowercase UUID per logical request. Keep the same body on retries.

```json
{
  "id": "97ea77fd-6809-45f1-9bc6-eca191630618",
  "worker": "mac",
  "project": "demo",
  "revision": "0123456789abcdef0123456789abcdef01234567",
  "agent": "pi",
  "profile_digest": "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
  "services": "project",
  "deadline": "2030-01-01T12:00:00Z",
  "budget_cents": 0,
  "prompt": "Run the project checks and summarize the results."
}
```

For now only existing workers, the project's normal service policy and zero
additional VM spend are supported. This budget does not meter inference.
Submitting identical content again returns the same job. A changed request
under the same ID gets 409. Status never returns the prompt. `GET /v1/jobs`
lists the newest 100 jobs and eligible workers. Use `GET /v1/jobs/{id}` for
a particular job. `POST /v1/jobs/{id}/cancel` is allowed until a runner
obtains permission to start. Cancellation does not kill a running session.

1. A runner posts to `/v1/worker/claim`. A 204 means no work. A successful
   claim contains the prompt, a 60-second lease and a monotonically increasing
   `fence`. The runner must keep this fence for all updates.
2. Post `{"fence":1,"action":"renew"}` to `/v1/worker/jobs/{id}` to renew.
   Before launch send `begin` to the same endpoint. Start exactly once and
   only after a successful response. A lost response, conflict or stale fence
   never authorizes a start. Only an expired pre-launch claim is reassigned.
3. Send `rejected` on a definite refusal or `busy` for a definite pre-start
   429. Busy releases the job after a cooldown. Use `accepted` plus
   `"session":"job-<id>"` after acceptance, then report `sent`, `manual`,
   `failed` or `skipped` with that session. Only `sent` confirms delivery.
   A skipped prompt or unknown outcome requires review. Send `uncertain`
   if a response was lost. A matching late receipt may resolve uncertainty.
   Never launch a replacement to resolve an ambiguous outcome.
4. Cancelled, expired, failed, uncertain and delivered jobs lose the stored
   prompt. The manager sweeps expired leases and deadlines on queue activity
   and every minute while enabled. Restarts preserve IDs, fences and receipts.
   An explicit worker rejection, deadline or outage never triggers local
   fallback.

## Mac execution and phone access

Both ends must explicitly enable execution. Leave these fields out to keep
the read-only deployment. Start with an isolated test project. Anyone with
dispatch access can send arbitrary natural-language instructions to an agent
running with the worker's local privileges. Grant this access only to the
owner. The checkout and its project service configuration must be trusted.

Choose an exact Git commit already present in the worker's registered project.
Use `git rev-parse HEAD` in that checkout. Set the profile digest to the
SHA-256 of your approved profile manifest. The current worker checks that
the selected digest matches its local allowlist. It uses the installed
profile and does not distribute or independently audit the profile contents.

Put the following array under `launches` in both manager access.json and
the worker JSON file. Use real IDs and digests. Each option pins one project,
revision, profile, agent and worker. The UI offers only manager-approved
options. Each worker file must include only its own options.

```json
[
  {
    "worker": "mac",
    "project": "demo",
    "revision": "0123456789abcdef0123456789abcdef01234567",
    "agent": "pi",
    "profile_digest": "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
  }
]
```

- Add `runner_token` on the worker, matching the manager's `runners.mac`.
  No other runner credential goes to this machine. Add a new, independent
  `dispatch_token` to manager access.json. Keep viewer and reporting
  tokens separate.
- Restart the manager and worker. Open the manager's private HTTPS origin
  in a fresh browser session. Use HTTP Basic user `dispatcher` with the
  dispatch token. The regular `devx` login remains read-only. Choose
  **Run on…**, select the worker and approved configuration, and queue a
  prompt. The phone UI uses a one-hour launch deadline. Unconfirmed
  submissions can be retried under the same ID while this page stays open.
  Check recent jobs before re-entering prompts after a page reload.
- The worker uses the local Web start endpoint over loopback. It requires
  an existing Git project, a new branch and worktree at the pinned SHA,
  host execution and normal permission prompts. Supported chat agents are
  Pi and agy-chat. Only the project's own configured services start.
- Local receipts under `~/.config/devx/job-receipts/<worker>/` record the
  fence and delivery state without the prompt. Keep these across restarts.
  A crash during a launch can leave an uncertain job. Check the worktree
  and chat history directly before deciding whether to send anything.
  A prompt delivery receipt does not mean the task has finished.
- To turn off dispatch, first let accepted jobs settle and cancel queued
  work. Remove the runner token and launch options on the worker, then
  remove manager dispatch settings and restart both services. The
  directory continues independently.
