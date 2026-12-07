# ZenitCast web

Angular 22 frontend of ZenitCast, built with [zenit-ui](https://github.com/KianHelmrich12/zenit-ui)
(installed as `zenit-ui@npm:@zenit-hosting/zenit-ui`, set up with `ng generate zenit-ui:ng-add --themes`).

```bash
npm ci
npm start        # dev server on :4200, proxies /api (incl. WebSocket) to localhost:8080
npm run build    # production build into ../internal/web/dist (embedded by the Go server)
npm test         # Vitest unit tests
npm run lint     # ESLint (incl. inline templates) and Stylelint (tokens only)
npm run e2e      # Playwright + axe end-to-end tests against the production build
```

End-to-end tests (`e2e/`): `npm run e2e` builds into `dist/e2e` (not the embedded dist), serves it with
`e2e/server.mjs` and mocks the REST API per test with Playwright routes (`e2e/mock-api.ts`). Every
checked page runs axe (fails on serious/critical violations) and must not scroll sideways; all tests run
at 1440px and 375px width. `E2E_AXE_ALL=1` also prints minor findings, `E2E_CHROMIUM=/path/to/chrome`
uses another Chromium binary.

Layout:

- `src/app/core`: typed API client (`api-client.ts`, `api.ts`, `models.ts`), session, guards, formatting
- `src/app/layout`: application shell (header, sidebar)
- `src/app/pages`: one standalone component per page
- `src/app/shared`: small helpers (load error, skeletons, text dialog, CLI session console)

Missing zenit-ui building blocks are not rebuilt here; see `../docs/zenit-ui-gaps.md` for the fallbacks used.
Node 22.22+ or 24.15+ is required by Angular 22.
