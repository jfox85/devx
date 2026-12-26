# Optional session directory

DevX runs on one machine by default. The CLI, local session store, terminal,
Web UI and project services work with no manager, credentials or enrollment.
The standalone binary does not link the registry or its SQLite driver.

`devx-manager` is a separate program for trying the directory protocol. It
accepts summaries from configured reporters. It cannot execute commands,
start an agent, change a worktree or discover sessions on its own. This
first version has no built-in reporter, web dashboard or job queue.

You can run the directory on the development machine, move it to another
host, or omit it. A reporter on the same host still needs its own worker
credential. Running the manager never grants worker privileges.

## Try a single-host fixture

From the checkout, use a temporary private directory and fresh random keys.
The following commands use a POSIX shell, Python 3 and curl. They do not read
your DevX data. The server listens only on IPv4 loopback (port 7788 by
default). Use a free port if 7788 is already occupied.

```sh
dir=$(mktemp -d)
go build -o "$dir/devx-manager" ./cmd/devx-manager
python3 - "$dir" <<'PY'
import json, os, pathlib, secrets, sys
os.umask(0o077)
root = pathlib.Path(sys.argv[1])
owner, worker = secrets.token_hex(32), secrets.token_hex(32)
(root / "access.json").write_text(json.dumps({
    "owner_token": owner,
    "workers": [{"id": "local", "token": worker}]
}))
for role, token in [("owner", owner), ("worker", worker)]:
    (root / role).write_text("Authorization: Bearer " + token + "\n")
PY
"$dir/devx-manager" -dir "$dir" -port 7788 &
manager_pid=$!
```

Once the listening message appears, submit a synthetic snapshot and read it
back in the same shell.

```sh
api=http://127.0.0.1:7788/v1
curl -fsS -H "@$dir/worker" -H 'Content-Type: application/json' \
  --data '{"generation":1,"sequence":1,"kind":"snapshot","sessions":[{"session_id":"s1","name":"example","agent":"pi","state":"working"}]}' \
  "$api/worker/sessions"
curl -fsS -H "@$dir/owner" "$api/sessions?limit=50"
curl -fsS -H "@$dir/owner" "$api/sessions/local~s1"
kill "$manager_pid"
wait "$manager_pid"
```

The response includes `id` equal to `local~s1` and `online` equal to true.
Restarting with the same directory preserves rows. Delete the temporary
directory and its test keys when finished. Keep real credentials outside
any checkout. On Unix use mode 0700 for the directory and 0600 for
`access.json`. On Windows restrict access to your account with file ACLs.

## Trust boundary

The operator provisions the owner token and one unique token per worker
in `access.json`. Use at least 32 random bytes encoded as hexadecimal.
The service accepts 32–256 characters from ASCII letters, digits and
`._~-`. Restart to rotate or revoke tokens. A worker ID belongs to a single
worker for the lifetime of the database. Never reassign it. Removing a
credential stops future reports and retains the last-known rows.

All endpoints require `Authorization: Bearer <token>`. The server derives the
worker ID from the credential. The owner can read all summaries but cannot
report. Workers can update only their own summaries and cannot browse.
Unknown credentials return 401 and the wrong role returns 403. There is no
registration endpoint. Keep the listener private. For a remote reporter,
use an authenticated encrypted tunnel to loopback. Do not send tokens over
plaintext networks or put them in URLs.

## Version 1 protocol

Worker requests use JSON. Send safe metadata only. Never include prompts,
paths, credentials, terminal text, service URLs or private links in any
field. Unknown fields and malformed payloads return 400. Bodies over 4 MiB
return 413. Each update permits up to 5,000 combined entries and removals.

- `POST /v1/worker/heartbeat` accepts `{"generation":1}`. Send every 30
  seconds. The manager coalesces writes within ten seconds. After 90 seconds
  without a recorded contact, rows show `online:false` and keep their state.
- `POST /v1/worker/sessions` accepts a report like the fixture above.
  `kind:"snapshot"` replaces that worker's entire set atomically. An explicit
  empty `sessions:[]` clears it. Missing or null arrays are invalid.
- `kind:"delta"` upserts the complete summaries in `sessions` and may include
  `removed:["s1"]`. A removal-only delta still needs `sessions:[]`. IDs may
  appear only once across both arrays.

A reporter persists a positive, monotonically increasing generation.
Advance it when restarting the report stream. Begin each generation with
a snapshot, then increment the sequence by one per delta. Use positive
JSON-safe integers, starting at one. On 200 or 409 inspect the receipt.

```json
{"generation":1,"next_sequence":2,"snapshot_required":false}
```

The receipt gives the manager's committed generation (zero before the
first snapshot) and next expected sequence. Heartbeats cannot advance the
generation. Stale generations return 409. Stop a stale reporter. A missing
baseline or a sequence gap on a delta returns 409 and requests a snapshot.
Resend the complete current state with a fresh sequence. A newer snapshot
can skip a gap. Repeated and older sequences in the same generation are
acknowledged without changing rows or last contact. Never reuse a sequence
for different content.

Use stable worker-issued `session_id` values independent of the session name.
Keep the ID through a rename and issue a new one for a recreated session.
Worker IDs, session IDs and optional agent IDs are 1–96 ASCII characters,
begin with a letter or digit and otherwise allow letters, digits, hyphens
and underscores. Required `name` and optional `project` and `branch` are
short labels (up to 255 characters, also allowing dots and internal slashes,
excluding double dots and double slashes). Use a safe alias if needed.
The required `state` is idle, working, attention, done or unknown.

- `GET /v1/sessions` returns `sessions` ordered by composite ID and an
  optional `next_cursor`. Use it as `cursor` on the next page with the same
  optional `worker` and `state` filters. The page size `limit` defaults to
  50 and accepts 1–100. Each page reads the current directory.
- `GET /v1/sessions/{id}` returns one summary with worker, composite ID,
  last contact in UTC and online status. A missing ID returns 404.

## Moving or retiring the directory

Stop the old manager before copying the complete private directory,
including SQLite state and credentials, over a trusted channel. Keep one
writer active. Restart at the new location, reconnect reporters and send
fresh snapshots. To opt out, stop the reporters and manager. The local
DevX session files on each worker remain authoritative. The directory
cannot restore lost worktrees or transcripts.
