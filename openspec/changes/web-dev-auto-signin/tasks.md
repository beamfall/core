## 1. Web dev server

- [x] 1.1 `dev-signin-plugin.ts`: serve-only Vite plugin with loopback bind, proxy-target and
      per-request guards, one-shot refusal, password from file, env or the dev-run default
- [x] 1.2 Register it in `vite.config.ts`; add it to `tsconfig.node.json` and the vitest include;
      exclude it from Storybook's Vite config
- [x] 1.3 vitest: serve-only, off cases, every refused request, refusal stop, retry on 5xx and
      network errors, renewal and replacement, shared attempts, password order, the requests sent
      to Core
- [x] 1.4 Keep a session Core accepts; otherwise renew a device cookie through the proxied Core before deciding; share concurrent sign-ins

## 2. Verification

- [x] 2.1 Existing Core admin sign-in, LAN auto-join, rebinding and cookie tests pass with no Go
      change
- [x] 2.2 Live preview: a fresh browser on a loopback dev server opens Home signed in, and does
      so again after logout; a foreign device cookie is replaced and a known one renewed

## 3. Follow-ups (not in this change)

- [ ] 3.1 Point the hot-reload preview service at its password file with
      `BEAMFALL_DEV_ADMIN_PASSWORD_FILE`
