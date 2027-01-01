# AGENTS.md

`devx` runs parallel development sessions. Each has a Git worktree, ports, a tmux layout and local hostnames. The CLI, TUI and web server are one Go module. One Svelte app serves `devx web`, phones and DevX.app. This repo is public.

## Checks before you push

Run the checks for what you changed before you push: on your machine if they are light, otherwise in a VM (the full Go suite, `-race` runs, Playwright). Do not use CI to find failures. It is expensive, and every failed push pays for another round. Leave to CI only what neither can run.

```bash
gofmt -w <changed .go files>
go vet ./<package>
go test ./<package> -run <TestName>
go mod tidy                      # when imports changed
```

- **Never run a plain `go test ./...`, `make test`, `go test ./caddy` or `go test ./cmd` on a machine where DevX uses Caddy.** `TestCaddyIntegration`, `TestSyncRoutes` and several `cmd` tests reload the live Caddy and drop every session's hostname. Use a VM without Caddy, or put a stub first on `PATH`:

  ```bash
  stub=$(mktemp -d) && printf '#!/bin/sh\nexit 0\n' > "$stub/caddy" && chmod +x "$stub/caddy"
  PATH="$stub:$PATH" go test ./... -skip TestCaddyIntegration
  ```

  To repair the routes, run `devx caddy check --fix`.
- CI uses golangci-lint v2. v1 cannot read this module.
- Tests that start tmux must use `internal/tmuxfixture`. See "Test isolation" in `docs/pi-mcp.md`.
- `desktop/` is a separate Go module that builds against this one. Root commands skip it, so run `go vet ./...` inside `desktop/` after changing code it uses.
- CI also tests with Go 1.25 and on Windows. Don't use Go 1.26-only features in the root module, and give Unix-only code a Windows counterpart.
- The plain `devx` binary must not import `internal/fleet` or SQLite. CI checks this.

## Web app

`web/dist` is gitignored but committed, because Go embeds it. After any change in `web/app`, use Node 22:

```bash
cd web/app
npm ci
npm run build
cd ../..
git add -f web/dist
```

- Commit the whole rebuilt folder, including deletions. Never copy a new build onto old file names: CDNs cache them. CI and the installer reject a stale build.
- `npm test` runs `node --test` and then Vitest. If a new test matches the `test:node` paths in `web/app/package.json`, add it to `exclude` in `web/app/vitest.config.js`, or Vitest runs it too.
- The phone pilot in `web/app/src/pilot/` shares the session list, header and chat components. Change the shared component, not a copy.
- Native calls go through `web/app/src/lib/desktopBridge.js` only.

## CI and releases

- The `main` ruleset requires an up-to-date branch and 16 named checks. If you rename a job or change a matrix (including Go versions), the names in the ruleset must change too, or no PR can merge.
- CI runs on PRs into `main` and on pushes to `main` and `jf-*`. A PR stacked on another branch gets no build or test run unless its own branch is named `jf-*`.
- Merging to `main` deploys nothing, with one exception: `install/install.sh` is served from `main`, so a change there is live at once.
- Pushing a `v*` tag publishes a GitHub release and updates the Homebrew tap. Tag only when the owner asks. The release notes come from the matching `## [vX.Y.Z]` section in `CHANGELOG.md`.

## Updating the owner's install

1. Ask the owner to quit DevX.app. If it is running, the script stops after it has already replaced the CLI, so the two versions differ.
2. Run `scripts/install-local.sh --app`. It builds pushed `origin/main`, not your working tree.
3. The script does not restart the web server. Run `devx web stop`. If it prints a launchd note, launchd starts the server again by itself. Otherwise run `devx web --daemon`.
4. Check that `devx web status` shows a new pid and `curl -fsS http://localhost:7777/` returns the page. `/api/health` returns 401 without a login.

`devx web stop` and `status` need `lsof`. If they say "not running" while the page loads, add `/usr/sbin` to `PATH`.

## Where things are

| Path | What |
|---|---|
| `cmd/` | CLI commands. `cmd/devx-manager` and `cmd/devx-access` are separate optional programs |
| `session/`, `config/`, `tui/` | Session lifecycle and storage, settings and project registry, terminal UI |
| `caddy/`, `cloudflare/` | Local and external hostnames. `caddy/config.go` writes and reloads routes; `caddy/routes.go` only reads them |
| `target/`, `docker/` | Where a session runs: host, Docker or Gatepost |
| `web/`, `web/app/` | HTTP server and Svelte app |
| `desktop/` | DevX.app (Wails). README, "Desktop app" |
| `pichat/` | Chat bridges: `bridge.mjs` for Pi, `acp-bridge.mjs` for agy. `docs/pi-chat.md`, `docs/agy-acp-notes.md` |
| `piagent/`, `artifactbridge/` | Managed agents and file exchange over MCP. `docs/pi-mcp.md` |
| `agy/`, `claude/` | Status hooks for those agents |
| `artifact/`, `ask/`, `usage/` | Session artifacts, questions between sessions, provider allowances |
| `internal/`, `deploy/boat/` | Session directory, phone pilot and Boat VMs. `docs/session-directory.md`, `docs/managed-browser-pilot.md` |

## Rules the code depends on

- All projects share `~/.config/devx/sessions.json`, and several DevX builds write it. Change it only through `SessionStore` methods such as `UpdateSession` and `Mutate`, which lock and re-read the file.
- A build keeps fields it does not know at the top level, in a session and in `local_only`, but drops them inside `target` and `review`. Very old builds drop them everywhere. To retire a session field, add it to `retiredSessionFields` in `session/unknown_fields.go`.
- Settings order is env vars, then project `.devx/`, then global `~/.config/devx/`. Agent commands are the exception: they come only from the owner's config, so a cloned repo cannot choose what DevX runs.
- `.devx/` is gitignored, but three files in it are tracked. New ones need `git add -f`.
