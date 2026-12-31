# Optional session directory

DevX runs on one machine by default. The CLI, local session store, terminal,
Web UI and project services work with no manager, credentials or enrollment.
The standalone binary does not link the registry or its SQLite driver.

`devx-manager` is a separate program for trying the directory protocol. It
accepts summaries from configured reporters. It cannot execute commands,
start an agent, change a worktree or discover sessions on its own. On macOS
and Linux, `devx web` can report sessions and display other workers alongside
local sessions. The manager can serve the same list read-only.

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

## Connect DevX Web on a Mac

Use an existing DevX Web installation with its own login. No cloud or
additional host is required. For a first test, use a private directory
outside your checkouts. Keep the manager and worker files separate so a
worker only receives its own credentials.

```sh
umask 077
mkdir -p "$HOME/.config/devx-manager"
chmod 700 "$HOME/.config/devx-manager"
openssl rand -hex 32  # repeat for each of the three independent tokens
```

Create `~/.config/devx-manager/access.json` with mode 0600. Replace the
placeholders with those generated values and use the private HTTPS origin
where **your browser** can already reach DevX Web on the Mac. Omit
`origins` if you only want to list summaries. For a same-machine browser
test, use the actual local Web port on `http://127.0.0.1`.

```json
{
  "owner_token": "<owner>",
  "viewer_token": "<viewer>",
  "workers": [{"id": "mac", "token": "<reporter>"}],
  "origins": {"mac": "https://mac.example.test"}
}
```

Create `~/.config/devx-worker.json` with mode 0600 on the Mac. This file
is explicitly selected on the command line. Project configuration cannot
enable reporting or change the destination.

```json
{
  "id": "mac",
  "manager": "http://127.0.0.1:7788",
  "token": "<reporter>",
  "viewer_token": "<viewer>"
}
```

From a checkout, run each command in its own terminal. Use the same build
for the manager, UI and worker. If Web already runs, add the flag to its
normal startup command and restart it instead of running a second copy.

```sh
go run ./cmd/devx-manager -dir "$HOME/.config/devx-manager" -ui-dir "$PWD/web/dist"
go run . web --worker-config "$HOME/.config/devx-worker.json"
```

- Open DevX Web as usual. The current UI labels each session with its
  worker ID. With two or more locations, choose **All locations** or a
  specific worker alongside Recent and Projects. Search includes the
  worker ID. Local sessions keep their normal actions. Remote sessions
  open directly at the approved worker and require that worker's login.
  A link includes the worker and session instance in a URL fragment.
  An old link cannot select a new session by name. Use the current UI
  on each worker.
- On a trusted Mac, the optional viewer credential lets **any authenticated
  user of that Web instance** read summaries for all workers. Leave it
  out on report-only machines. No viewer or reporter token is sent to
  the Web client. The owner token belongs only to the operator.
- For access while a laptop sleeps, run only the manager on a stable
  machine with a copy of `web/dist`. Its optional `-ui-dir` enables the
  same list at `/` with HTTP Basic login, user `devx` and the viewer
  token as password. It exposes no local session controls. Use a dedicated
  private HTTPS origin or an encrypted loopback tunnel. Keep the UI files
  separate from the private database directory. Omit the flag for API-only
  service. The manager never needs a DevX installation or worker config.
- Give each additional worker its own ID and reporter token. Set
  `manager` to the manager's private HTTPS origin or local tunnel endpoint.
  Origins must be bare HTTPS origins or HTTP on a literal loopback IP,
  with no path, trailing slash, credentials, query or fragment. Redirects
  are rejected. The configured origins come from the manager operator.
- Restart Web without `--worker-config` to stop reporting and remove location
  features. If a manager goes away, local Web and CLI sessions continue.
  Existing directory entries become offline after 90 seconds and lose
  their links. Stopping a reporter does not erase saved summaries.
- To clear old entries in local Web, use the trash button on an offline
  session, or **Remove from list** above the list for all offline Boat
  sessions in the selected location. Neither is offered while the directory
  is unavailable, and the group action is hidden during a search.
  This is saved on that machine in `~/.config/devx/ui-state.json`.
  It does not delete a VM, its snapshot or the manager's record. A session
  returns to the list if its worker reports again, for example after a
  paused VM is resumed.

### What the worker sends

A worker reports only session instance ID, name, project alias, branch,
agent, activity time and a coarse state. Names and branches are visible to
viewers. Use non-sensitive labels. Display names, attention text, prompts,
routes, local paths and artifacts stay local. Local-only records are excluded.
Legacy records use the same deterministic ID as the instance migration. Run
the migration before renaming legacy records if links must survive renames.

The reporter starts after Web binds its port. It checks the metadata file
timestamp and size every five seconds, sends deltas on changes, heartbeats
when idle and a fresh snapshot every five minutes. It uses the stream start
time in Unix microseconds for its generation. Keep the host clock accurate.
A superseded process stops reporting. A missing or unreadable session store
leaves the last snapshot intact. After a failed update, the worker retries
with a fresh sequence and full snapshot. No terminal or artifact scans run
in the reporter. Web refreshes the directory every 15 seconds while visible.
Online indicates recent reporting. The browser still needs network access
to the individual worker.

## Trust boundary

The operator provisions the owner token and one unique token per worker
in `access.json`. Use at least 32 random bytes encoded as hexadecimal.
The service accepts 32–256 characters from ASCII letters, digits and
`._~-`. Restart to rotate or revoke tokens. A worker ID belongs to a single
worker for the lifetime of the database. Never reassign it. Removing a
credential stops future reports and retains the last-known rows.

All `/v1/` endpoints require `Authorization: Bearer <token>`. The server derives the
worker ID from the credential. The owner and optional viewer can read all summaries but cannot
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

A reporter uses a positive, monotonically increasing generation.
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
Optional `activity_ms` records the last attachment or creation in Unix
milliseconds. Online responses may include an operator-configured `origin`.
Reporters send `X-DevX-Worker` so a token paired with the wrong worker ID
is rejected.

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
