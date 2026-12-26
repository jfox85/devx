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
