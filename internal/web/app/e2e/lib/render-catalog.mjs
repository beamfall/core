// UIFIX-COREWEB-RENDER-CATALOG-1 (CORE-0057): the Core Web states the UI catalog
// (ui-catalog/manifest.json) used to list without a render. Each row is one
// production state, recorded by e2e/render-catalog.spec.ts at both governed
// viewports through the real router against the harness server. `ids` are the
// catalog entries the render stands for; `auth` is the harness storage state
// (global-setup.ts) or "unenrolled"; `path` is the route under /web.
//
// Player states are owned by WEB-PLAYER-VISUAL-PARITY-1 (CORE-0045): their
// evidence is that ticket's player-desktop/player-mobile goldens, bound here
// by name and never re-recorded by this catalog.

export const RENDER_CATALOG_TICKET = "UIFIX-COREWEB-RENDER-CATALOG-1";

// The governed viewports, by Playwright project.
export const RENDER_VIEWPORTS = Object.freeze({
  "render-catalog": { name: "desktop", width: 1440, height: 900 },
  "render-catalog-mobile": { name: "mobile", width: 390, height: 844 },
});

const row = (state, ids, auth, path, extra = {}) =>
  Object.freeze({ state, ids: Object.freeze(ids), auth, path, ...extra });
const web = (state, ...viewports) =>
  (viewports.length ? viewports : ["desktop"]).map((v) => `web.${state}.${v}`);
