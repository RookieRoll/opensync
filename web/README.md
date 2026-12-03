# opensync frontend

The frontend uses React, TypeScript, and Vite. Run commands below from `web/` with Node.js 22.12 or later.

## Development

Start the Go backend from the repository root, then run:

```sh
npm ci
npm run dev
```

Open `http://127.0.0.1:18023`. Requests under `/svr` are forwarded to `http://127.0.0.1:8023`. Set `TAO_DEV_PROXY_TARGET` to use another backend.

## Build and checks

```sh
npm run typecheck
npm test
npm run build
```

The build writes `dist/`. Embed it using the repository's [build instructions](../internal/webfs/README.md).

Browser tests use Playwright:

```sh
npx playwright install chromium
npm run test:e2e
```

Keep user-facing strings in both `src/locales/zh-CN.yaml` and `src/locales/en.yaml`.
