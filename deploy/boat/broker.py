"""Private Hermes service. No cloud keys or app keys leave this account."""

import contextlib
import datetime
import hmac
import http.client
import http.server
import ipaddress
import json
import os
import pathlib
import re
import secrets
import shutil
import socketserver
import subprocess
import tempfile
import threading
import time
import urllib.request

import jwt

Path = pathlib.Path
BASE = Path("/opt/devx-boat")
SOCKET = Path("/run/devx-boat/control.sock")
ROOT = Path("leases")
TTL = 14400
LOCK = threading.RLock()
leases, repos, tokens, apps = {}, {}, {}, {}
config = {}
models = []
processes = {}


def read(path):
    return json.loads(Path(path).read_text())


def write(path, data):
    tmp = path.with_suffix(".tmp")
    tmp.write_text(json.dumps(data))
    tmp.replace(path)


def save(l, state=None, detail=""):
    with LOCK:
        if state:
            l.update(State=state, Detail=detail)
        write(ROOT / (l["Worker"] + ".json"), l)


def available(l):
    return l["State"] in ("connected", "installing") and l["Deadline"] > time.time()


def call(url, key, body=None, headers=None):
    data = None if body is None else json.dumps(body).encode()
    req = urllib.request.Request(
        url,
        data=data,
        headers={
            "Content-Type": "application/json",
            "Authorization": "Bearer " + key,
            **(headers or {}),
        },
    )
    with urllib.request.urlopen(req, timeout=30) as res:
        return json.load(res)


def github(path, key, body=None):
    return call("https://api.github.com/" + path, key, body)


def signing(app):
    t = int(time.time())
    return jwt.encode(
        dict(iss=app["client_id"], iat=t - 30, exp=t + 480),
        app["pem"],
        algorithm="RS256",
    )


def inventory():
    while True:
        # The private app files decide which accounts are allowed.
        for path in sorted(Path("apps").glob("*.json")):
            owner = path.stem
            try:
                app = read(path)
                auth = signing(app)
                inst = next(
                    i
                    for i in github("app/installations", auth)
                    if i["account"]["login"].lower() == owner.lower()
                    and i["app_slug"] == app["slug"]
                )
                app["installation"] = inst["id"]
                tok = github(
                    "app/installations/%s/access_tokens" % inst["id"],
                    auth,
                    {"permissions": {"metadata": "read"}},
                )["token"]
                found = {}
                for page in range(1, 101):
                    items = github(
                        "installation/repositories?per_page=100&page=" + str(page), tok
                    )["repositories"]
                    for repo in items:
                        name = repo["full_name"]
                        if (
                            repo["archived"]
                            or repo["disabled"]
                            or repo["size"] == 0
                            or name.split("/")[0].lower() != owner.lower()
                        ):
                            continue
                        alias = (
                            "devx"
                            if name == "jfox85/devx"
                            else re.sub("[^A-Za-z0-9_-]", "-", name)[:85]
                        )
                        if alias in found or "." in name or len(name) > 85:
                            alias += "-" + str(repo["id"])
                        found[alias] = (name, repo["id"], owner)
                    if len(items) < 100:
                        break
                with LOCK:
                    apps[owner] = app
                    for alias in list(repos):
                        if repos[alias][2] == owner:
                            del repos[alias]
                    repos.update(found)
            except Exception as exc:
                print(
                    "inventory",
                    owner,
                    type(exc).__name__,
                    getattr(exc, "code", ""),
                    flush=True,
                )
        time.sleep(300)


def mint(l):
    item = repos.get(l["Project"])
    if not item or item[0] != l["repo"] or item[1] != l["repoid"]:
        raise ValueError()
    app = apps[item[2]]
    perms = {"contents": "write", "pull_requests": "write"}
    data = github(
        "app/installations/%s/access_tokens" % app["installation"],
        signing(app),
        dict(repository_ids=[item[1]], permissions=perms),
    )
    if data["permissions"] != {**perms, "metadata": "read"} or [
        r["id"] for r in data["repositories"]
    ] != [item[1]]:
        raise ValueError()
    return data["token"]


token_lock = threading.Lock()


def token(l):
    with token_lock:
        if not available(l):
            raise ValueError()
        key, renew = tokens.get(l["Worker"], ("", 0))
        if renew < time.time():
            key = mint(l)
            tokens[l["Worker"]] = (key, time.time() + 2700)
        return key


def revoke(l):
    with token_lock:
        key = tokens.pop(l["Worker"], ("", 0))[0]
    if key:
        with contextlib.suppress(Exception):
            urllib.request.urlopen(
                urllib.request.Request(
                    "https://api.github.com/installation/token",
                    headers={"Authorization": "Bearer " + key},
                    method="DELETE",
                ),
                timeout=12,
            ).close()


def boat(*args, timeout=60):
    env = None
    if args[0] == "resume" and Path("resume/.config/ascii/boat/config.json").is_file():
        env = dict(os.environ, HOME=str(Path("resume").resolve()))
    p = subprocess.run(
        ["boat", *args, "--json"] if args[0] != "exec" else ["boat", "--json", *args],
        capture_output=True,
        env=env,
        timeout=timeout,
        check=True,
    )
    return json.loads(p.stdout)


def create(l):
    # Restrict SSH ingress to the controller's actual public address.
    ip = ipaddress.ip_address(
        subprocess.check_output(
            ["curl", "-4fsS", "--max-time", "10", "https://api.ipify.org"]
        )
        .decode()
        .strip()
    )
    if not ip.is_global:
        raise ValueError()
    name = l["Worker"]
    body = dict(
        type="default",
        environment="devx-workers",
        ttlSeconds=TTL,
        visibility="private",
        monitoring=False,
        labels={"devx": name},
        name=name,
        network=dict(inbound="boat-only", inboundAllow=[str(ip)]),
    )
    key = read(".config/ascii/boat/config.json")["token"]
    return call(
        "https://boat.dev/api/v1/sandboxes",
        key,
        body,
        {"Idempotency-Key": "devx-managed-" + name},
    )["sandbox"]


def tunnels(l):
    with LOCK:
        if not available(l):
            return
        for reverse, port, guest in [(True, 17980, 17980), (False, l["Port"], 7791)]:
            key = (l["Worker"], reverse)
            proc = processes.get(key)
            if proc and proc.poll() is None:
                continue
            args = [
                "boat",
                "forward",
                l["vm"],
                "--local",
                str(port),
                "--remote",
                str(guest),
            ]
            if reverse:
                args.append("--reverse")
            processes[key] = subprocess.Popen(
                args,
                stdout=subprocess.DEVNULL,
                stderr=subprocess.DEVNULL,
                start_new_session=True,
            )


def disconnect(l):
    with LOCK:
        for reverse in (True, False):
            proc = processes.pop((l["Worker"], reverse), None)
            if proc:
                with contextlib.suppress(ProcessLookupError):
                    os.killpg(proc.pid, 15)
    revoke(l)


def setup(l, restoring=False):
    worker = l["Worker"]
    vm = l["vm"]
    with tempfile.TemporaryDirectory() as d:
        path = Path(d)
        for f in (() if restoring else ("base.tar.gz", "guest.sh", "layout")):
            shutil.copyfile(BASE / f, path / f)

        def put(name, data):
            write(path / name, data)

        endpoint = "http://127.0.0.1:17980"
        put("repo.json", dict(repo=l["repo"], alias=l["Project"], key=l["github"]))
        put("report.json", dict(id=worker, token=l["Token"], manager=endpoint))
        put(
            "access.json",
            dict(
                Worker=worker,
                Manager=config["manager"],
                HeartbeatRelay=endpoint,
                PublicKeys=[config["pub"]],
                Endpoint=dict(Origin=config["manager"], Enrollment=worker),
                AllowSidebar=True,
                RemovalBinary="/home/user/.devx-worker/bin/devx",
                AllowResume=True,
                FullResumeTmuxp="/usr/bin/tmuxp",
                AllowTerminal=True,
                CreateProjects={
                    l["Project"]: dict(
                        Path="/home/user/project",
                        PrepareLayout="/home/user/.devx-worker/layout",
                    )
                },
            ),
        )
        if restoring:
            boat("push", vm, d, "--to", "/home/user/.devx-worker", timeout=90)
            return
        put(
            "models.json",
            {
                "providers": {
                    "anthropic-cli": dict(
                        baseUrl=endpoint + "/v1",
                        api="openai-completions",
                        apiKey=l["model"],
                        models=models,
                    )
                }
            },
        )
        put(
            "settings.json",
            dict(
                defaultProvider="anthropic-cli",
                defaultModel="claude-opus-5-6",
                enabledModels=["anthropic-cli/" + m["id"] for m in models],
            ),
        )
        for filename, port in [("config.yaml", 17777), ("preview.yaml", 17778)]:
            (path / filename).write_text(
                "web_bind: 127.0.0.1\nweb_port: %d\nweb_secret_token: %s\ndisable_caddy: true\ndefault_agent: pi\n"
                % (port, secrets.token_hex(32))
            )
        boat("push", vm, d, "--to", "/home/user/.devx-worker", timeout=180)
    if not available(l):
        return
    res = boat(
        "exec",
        vm,
        "--timeout",
        "300",
        "--",
        "bash",
        "-lc",
        "bash ~/.devx-worker/guest.sh > ~/.devx-worker/setup.log 2>&1",
        timeout=330,
    )
    if res.get("exitCode") != 0:
        raise RuntimeError("install")


def launch(l):
    try:
        if not l.get("vm"):
            if time.time() >= l["Deadline"]:
                raise TimeoutError()
            try:
                vm = create(l)
            except Exception:
                # Adopt a lost create response by exact label, never an unrelated VM.
                matches = [
                    v
                    for v in boat("list", "--label", "devx=" + l["Worker"])["sandboxes"]
                    if v["name"] == l["Worker"]
                    and v["labels"].get("devx") == l["Worker"]
                ]
                if len(matches) != 1:
                    raise
                vm = boat("info", matches[0]["id"])["sandbox"]
            with LOCK:
                l["vm"] = vm["id"]
                created = datetime.datetime.fromisoformat(
                    vm["createdAt"].replace("Z", "+00:00")
                ).timestamp()
                l["Deadline"] = int(created) + vm["ttlSeconds"]
                save(l)
        for _ in range(60):
            if l["State"] != "creating":
                return
            info = boat("info", l["vm"])["sandbox"]
            if info["state"] in ("ready", "running", "idle"):
                break
            time.sleep(2)
        else:
            raise TimeoutError()
        with LOCK:
            if l["State"] != "creating":
                return
            save(l, "installing")
        tunnels(l)
        setup(l)
        with LOCK:
            if available(l):
                save(l, "connected")
    except Exception as e:
        print(
            "launch",
            l["Worker"],
            type(e).__name__,
            getattr(e, "code", ""),
            getattr(e, "returncode", ""),
            flush=True,
        )
        with LOCK:
            if l["State"] in ("creating", "installing"):
                save(
                    l,
                    "failed",
                    "Setup failed. Check the VM or finish this lease."
                    if l.get("vm")
                    else "Creation unconfirmed. Check Boat for the worker label before retrying.",
                )
        disconnect(l)


def runtime(l):
    # A disk snapshot preserves the checkout, Pi history and DevX metadata.
    # Only start the supervisor here. The user chooses which layout to launch.
    setup(l, restoring=True)
    command = """set -eu
cd "$HOME/.devx-worker"
export PATH="$PWD/bin:$PATH"
tmux kill-session -t =devx-runtime 2>/dev/null || true
  tmux new-session -d -s devx-runtime "exec devx web --worker-config $PWD/report.json >report.log 2>&1"
  tmux new-window -d -t devx-runtime "exec devx-access -config $PWD/access.json -reporter $PWD/report.json >access.log 2>&1"
"""
    result = boat("exec", l["vm"], "--timeout", "60", "--", "bash", "-lc", command, timeout=90)
    if result.get("exitCode") != 0:
        raise RuntimeError("worker restart failed")


def restore(l):
    try:
        info = boat("info", l["vm"])["sandbox"]
        if (info["id"] != l["vm"] or info["labels"].get("devx") != l["Worker"]
                or info["environment"] != "devx-workers" or info["visibility"] != "private"):
            raise ValueError()
        if info["state"] in ("stopped", "archived"):
            if not info["snapshotAvailable"]:
                raise ValueError()
            remaining = int(l["Deadline"] - time.time())
            if remaining < 60:
                raise TimeoutError()
            boat("resume", l["vm"], "--ttl", str(remaining), "--no-wait", timeout=120)
            for _ in range(60):
                if boat("info", l["vm"], timeout=15)["sandbox"]["state"] in ("ready", "running", "idle"):
                    break
                time.sleep(2)
            else:
                raise TimeoutError()
        elif info["state"] not in ("ready", "running", "idle"):
            raise ValueError()
        runtime(l)
        with LOCK:
            l["RestoredAt"] = int(time.time() * 1000)
            save(l, "connected")
            tunnels(l)
    except Exception:
        save(l, "resume-failed", "Resume unconfirmed. Retry or finish this VM.")


def resume(worker):
    with LOCK:
        l = leases[worker]
        if l["State"] in ("resuming", "connected"):
            return
        if l["State"] not in ("paused", "resume-failed") or time.time() >= l["RecoverUntil"]:
            raise ValueError()
        if repos[l["Project"]][:2] != (l["repo"], l["repoid"]):
            raise ValueError()
        used = {v["Port"] for v in leases.values() if v["State"] not in ("paused", "stopped")}
        l["Port"] = next(p for p in range(18000, 20000) if p not in used)
        l["Deadline"] = int(time.time()) + TTL
        l["Token"] = secrets.token_hex(32)
        l["github"] = secrets.token_hex(32)
        save(l, "resuming")
        spawn(restore, l)


def stop(l):
    disconnect(l)
    try:
        info = boat("info", l["vm"])["sandbox"]
        if (
            info["state"] not in ("archived", "archiving", "stopped", "stopping")
            and (info.get("stop") or {}).get("status") != "pending"
        ):
            boat("stop", l["vm"], timeout=120)
        for _ in range(90):
            info = boat("info", l["vm"])["sandbox"]
            if info["state"] in ("archived", "stopped"):
                if l.get("pause") and info.get("snapshotAvailable"):
                    stopped = datetime.datetime.fromisoformat(info["stoppedAt"].replace("Z", "+00:00"))
                    l["RecoverUntil"] = int(stopped.timestamp()) + 14 * 86400
                    save(l, "paused")
                else:
                    save(l, "stopped")
                return
            time.sleep(4)
    except Exception:
        pass
    save(l, "stop-failed", "Stop unconfirmed. Retry Finish or check Boat.")


def spawn(fn, *args):
    threading.Thread(target=fn, args=args, daemon=True).start()


def start(req):
    rid = req["Request"]
    if not re.fullmatch("[a-f0-9]{32}", rid):
        raise ValueError()
    worker = "Boat-" + rid[:24]
    with LOCK:
        if worker in leases:
            if leases[worker]["Project"] != req["Project"]:
                raise ValueError()
            return
        name, repoid, _ = repos[req["Project"]]
        used = {l["Port"] for l in leases.values() if l["State"] not in ("paused", "stopped")}
        port = next(p for p in range(18000, 20000) if p not in used)
        l = dict(
            Worker=worker,
            Project=req["Project"],
            State="creating",
            Port=port,
            Deadline=int(time.time()) + TTL,
            Detail="",
            repo=name,
            repoid=repoid,
            Token=secrets.token_hex(32),
            github=secrets.token_hex(32),
            model=secrets.token_hex(32),
        )
        save(l)
        leases[worker] = l
        spawn(launch, l)


def finish(worker, pause=False):
    with LOCK:
        l = leases[worker]
        if l["State"] in ("stopping", "stopped"):
            return
        if l["State"] == "resuming":
            raise ValueError()
        if l["State"] == "paused":
            if not pause:
                save(l, "stopped")
            return
        l["pause"] = pause and l["State"] == "connected"
        if not l.get("vm"):
            if l["State"] == "failed":
                save(l, "stopped")
                return
            raise ValueError()
        save(l, "stopping")
        spawn(stop, l)


class Handler(http.server.BaseHTTPRequestHandler):
    def log_message(self, *a):
        pass

    def reply(self, data):
        buf = json.dumps(data).encode()
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(buf)))
        self.end_headers()
        self.wfile.write(buf)

    def body(self, limit):
        size = int(self.headers["Content-Length"])
        if not 0 <= size <= limit:
            raise ValueError()
        return self.rfile.read(size)


class Control(Handler):
    def do_POST(self):
        try:
            req = json.loads(self.body(2048))
            if self.path == "/start":
                start(req)
            elif self.path == "/resume":
                resume(req["Worker"])
            elif self.path == "/pause":
                finish(req["Worker"], pause=True)
            elif self.path == "/stop":
                finish(req["Worker"])
            elif self.path != "/state":
                raise ValueError()
            with LOCK:
                self.reply(
                    dict(
                        Leases=[
                            {
                                k: l.get(k, 0)
                                for k in (
                                    "Worker",
                                    "Project",
                                    "State",
                                    "Deadline",
                                    "Detail",
                                    "RestoredAt",
                                    "Port",
                                    "Token",
                                )
                            }
                            for l in leases.values()
                            if l["State"] != "stopped"
                        ],
                        Projects=sorted(repos),
                        Models=dict(
                            default="anthropic-cli/claude-opus-5-6",
                            models=["anthropic-cli/" + m["id"] for m in models],
                            names={
                                "anthropic-cli/" + m["id"]: m["name"] for m in models
                            },
                        ),
                    )
                )
        except Exception:
            self.send_error(400)


class Gateway(Handler):
    def do_POST(self):
        try:
            if self.path in (
                "/v1/worker/heartbeat",
                "/v1/worker/sessions",
                "/pilot/heartbeat",
            ):
                l = leases[self.headers["X-DevX-Worker"]]
                field = "Token"
            else:
                field = {"/github": "github", "/v1/chat/completions": "model"}[
                    self.path
                ]
                with LOCK:
                    l = next(
                        l
                        for l in leases.values()
                        if hmac.compare_digest(
                            self.headers["Authorization"], "Bearer " + l[field]
                        )
                    )
            if not available(l) or not hmac.compare_digest(
                self.headers["Authorization"], "Bearer " + l[field]
            ):
                raise ValueError()
            if field == "github":
                self.reply(dict(token=token(l)))
                return
            headers = {"Content-Type": "application/json"}
            if field == "model":
                data = self.body(16 << 20)
                msg = json.loads(data)
                if msg["model"] not in [m["id"] for m in models] or any(
                    k.lower() == "model" and k != "model" for k in msg
                ):
                    raise ValueError()
                data = json.dumps(msg, allow_nan=False).encode()
                port = 8317
                headers["Authorization"] = "Bearer " + config["proxy"]
            else:
                data = self.body(2 << 20)
                port = 7788
                headers.update(
                    {
                        "X-DevX-Worker": l["Worker"],
                        "Authorization": "Bearer " + l["Token"],
                    }
                )
            conn = http.client.HTTPConnection("127.0.0.1", port, timeout=360)
            with contextlib.closing(conn):
                conn.request("POST", self.path, data, headers)
                res = conn.getresponse()
                self.send_response(res.status)
                self.send_header(
                    "Content-Type", res.getheader("Content-Type", "application/json")
                )
                self.end_headers()
                while available(l):
                    buf = res.read1(32768)
                    if not buf:
                        break
                    self.wfile.write(buf)
        except Exception:
            self.send_error(403)


def reconcile():
    while True:
        with LOCK:
            items = list(leases.values())
        for l in items:
            if l["State"] == "paused":
                with LOCK:
                    if l["State"] == "paused" and time.time() >= l["RecoverUntil"]:
                        save(l, "stopped")
                continue
            if l["State"] in ("stopped", "stopping", "stop-failed", "resuming"):
                continue
            if l["Deadline"] <= time.time() and l.get("vm"):
                finish(l["Worker"], pause=True)
            elif available(l):
                tunnels(l)
        time.sleep(10)


if __name__ == "__main__":
    os.umask(0o077)
    config = read("config.json")
    models = read(BASE / "models.json")
    for f in ROOT.glob("*.json"):
        l = read(f)
        leases[l["Worker"]] = l
        if l["State"] == "resuming":
            spawn(restore, l)
        if l["State"] == "stopping":
            spawn(stop, l)
        if l["State"] == "creating":
            spawn(launch, l)
        if l["State"] == "installing":
            save(l, "failed", "Setup interrupted. Inspect before retrying.")
    spawn(inventory)
    spawn(reconcile)
    gateway = http.server.ThreadingHTTPServer(("127.0.0.1", 17980), Gateway)
    spawn(gateway.serve_forever)
    SOCKET.unlink(missing_ok=True)
    control = socketserver.UnixStreamServer(str(SOCKET), Control)
    SOCKET.chmod(0o660)
    control.serve_forever()
