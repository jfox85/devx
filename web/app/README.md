# DevX web app

Run these commands from `web/app` with Node 22, matching CI.

```sh
npm ci
npm run dev
```

The Vite server proxies API and terminal requests to the Go server. Start
`devx web` separately or set `DEVX_WEB_ORIGIN` to an existing server.
The default is `http://localhost:7777`.

## Tests

```sh
npm test
npx playwright install chromium
npm run test:ui
```

The first command runs Node and Vitest tests. Playwright starts its own
Vite server on port 4173. Set `DEVX_CAPTURE_EVIDENCE=1` to save optional
review screenshots. Failure traces are retained independently.

## Embedded build

Run `npm run build` before building the Go binary. Vite replaces
`web/dist`, which Go embeds. From the repository root, stage the entire
rebuilt directory with `git add -f web/dist`, including deletions and
new hashed filenames. Rebuild and check that `git diff --exit-code web/dist`
and `git ls-files --others web/dist` produce no output.

The separate `web/dist-classic` snapshot backs the classic UI switch.
Leave it intact when rebuilding the current app.
