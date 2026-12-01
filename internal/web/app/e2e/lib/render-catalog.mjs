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

// fixture: what the harness seed or a routed reply supplies for the state.
const SEED = "development seed";
export const RENDER_STATES = Object.freeze([
  row("enroll.signed-out", web("enroll.signed-out", "desktop", "mobile"), "unenrolled", "/", {
    fixture: "no device session",
  }),
  row("enroll.invalid-code", web("enroll.invalid-code"), "unenrolled", "/", {
    fixture: "routed enroll 400",
  }),
  row("browse.populated", web("browse.populated", "desktop", "mobile"), "viewer", "/", {
    fixture: SEED,
  }),
  row("browse.reveal-locked", web("browse.reveal-locked"), "viewer", "/library-all", {
    fixture: `${SEED}, Archive locked`,
  }),
  row("browse.revealed", web("browse.revealed"), "viewer", "/", { fixture: `${SEED}, PIN reveal` }),
  row("browse.managed", web("browse.managed"), "managed-viewer", "/", {
    fixture: `${SEED}, Managed profile`,
  }),
  row("browse.connection-lost", web("browse.connection-lost"), "viewer", "/", {
    fixture: "GraphQL aborted after first render",
  }),
  row("profile.switcher-open", web("profile.switcher-open"), "viewer", "/profiles", {
    fixture: SEED,
  }),
  row("reveal.pin-entry", web("reveal.pin-entry"), "viewer", "/", { fixture: SEED }),
  row("reveal.pin-denied", web("reveal.pin-denied"), "viewer", "/", {
    fixture: `${SEED}, wrong PIN`,
  }),
  row(
    "entity-detail.populated",
    web("entity-detail.populated"),
    "viewer",
    "/entity/render-entity",
    { fixture: "routed Entity reply" },
  ),
  row("see-all.populated", web("see-all.populated"), "viewer", "/see-all", { fixture: SEED }),
  row("search.results", web("search.results"), "viewer", "/search", {
    fixture: `${SEED}, query "Sample"`,
  }),
  row("search.empty", web("search.empty"), "viewer", "/search", {
    fixture: `${SEED}, query with no match`,
  }),
  row(
    "manage.libraries",
    web("manage.libraries", "desktop", "mobile"),
    "console",
    "/manage/libraries",
    { fixture: SEED },
  ),
  row("manage.tags", web("manage.tags"), "console", "/manage/tags", {
    fixture: "routed Tags reply",
  }),
  row("promote.code-entry", web("promote.code-entry"), "viewer", "/promote", { fixture: SEED }),
  row("console.locked", web("console.locked"), "manager", "/console", {
    fixture: "manager, no admin session",
  }),
  row("console.unlocked", web("console.unlocked"), "console", "/console", {
    fixture: "manager + admin session",
  }),
  row("player.terminal-hidden", web("player.terminal-hidden"), "viewer", "/watch/media-archive", {
    fixture: `${SEED}, restricted media while locked`,
  }),
  row("console.onboarding-wizard", web("console.onboarding-wizard"), "console", "/setup", {
    fixture: "routed /api/setup required",
  }),
  row("console.admin-login", web("console.admin-login"), "manager", "/console/libraries", {
    fixture: "manager, no admin session",
  }),
  row("console.libraries", web("console.libraries"), "console", "/console/libraries", {
    fixture: SEED,
  }),
  row("console.plugins", web("console.plugins"), "console", "/console/plugins", { fixture: SEED }),
  row(
    "console.identification",
    web("console.identification"),
    "console",
    "/console/identification",
    { fixture: SEED },
  ),
  row("console.profiles-access", web("console.profiles-access"), "console", "/console/access", {
    fixture: SEED,
  }),
  row("console.layout-editor", web("console.layout-editor"), "console", "/manage/navigation", {
    fixture: SEED,
  }),
  row("console.restrictions", web("console.restrictions"), "console", "/manage/restrictions", {
    fixture: SEED,
  }),
  row("console.operations-jobs", web("console.operations-jobs"), "console", "/console/operations", {
    fixture: SEED,
  }),
  row(
    "console.operations-live-sessions",
    web("console.operations-live-sessions"),
    "console",
    "/console/sessions",
    { fixture: SEED },
  ),
  row(
    "console.operations-transcode",
    web("console.operations-transcode"),
    "console",
    "/console/config",
    { fixture: SEED },
  ),
  row("console.operations-trash", web("console.operations-trash"), "console", "/manage/trash", {
    fixture: SEED,
  }),
  row("console.activity", web("console.activity"), "console", "/console/activity", {
    fixture: `${SEED}, times masked`,
  }),
  row("mydata.export", web("mydata.export"), "viewer", "/mydata", { fixture: SEED }),
  row("mydata.delete-confirm", web("mydata.delete-confirm"), "viewer", "/mydata", {
    fixture: SEED,
  }),
  row("migration-wizard.empty", web("migration-wizard.empty"), "console", "/console/migrate", {
    fixture: SEED,
  }),
  row(
    "migration-wizard.run-confirm",
    web("migration-wizard.run-confirm"),
    "console",
    "/console/migrate",
    { fixture: "routed importer list" },
  ),
  row("pairing-mint.viewer-code", web("pairing-mint.viewer-code"), "console", "/console/access", {
    fixture: `${SEED}, code masked`,
  }),
  row("pairing-mint.manager-code", web("pairing-mint.manager-code"), "console", "/console/access", {
    fixture: `${SEED}, code masked`,
  }),
  row("pairing-mint.error", web("pairing-mint.error"), "console", "/console/access", {
    fixture: "routed mint failure",
  }),
]);

// Player states: evidence is CORE-0045's goldens (both viewports), each of
// which renders the decoded fixture frame under the named control.
export const PLAYER_OWNER = Object.freeze({
  ticket: "CORE-0045",
  spec: "WEB-PLAYER-VISUAL-PARITY-1",
});
export const PLAYER_GOLDEN_DIRS = Object.freeze({
  desktop: "e2e/goldens/player-desktop/player.spec.ts",
  mobile: "e2e/goldens/player-mobile/player.spec.ts",
});
const player = (state, golden) =>
  row(`player.${state}`, web(`player.${state}`), "owned", "/watch/media-alpha", {
    golden: `${golden}.png`,
  });
export const PLAYER_STATES = Object.freeze([
  player("transport-overlay", "player-playback-slider-focused-selected"),
  player("audio-menu", "player-audio-listbox-open-focused-selected"),
  player("subtitle-menu", "player-subtitles-listbox-open-focused-selected"),
  player("quality-menu", "player-quality-listbox-open-focused-selected"),
  player("info-overlay", "player-details-dialog-open-focused"),
  player("decoded-frame", "player-volume-slider-focused-selected"),
]);
