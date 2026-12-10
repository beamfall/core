// Navigate to any screen of the UI state inventory (ui-states.mjs), filling route parameters from
// the seeded harness or from small stubbed fixtures where the development seed has nothing to show.
// Shared by ui-states.spec.ts and responsive.spec.ts so both visit the same pages the same way.

import { expect, type Page } from "./test";

// Answer one GraphQL operation and pass every other request through.
export async function routeOperation(
  page: Page,
  operation: string,
  reply: { data?: unknown; errors?: unknown },
): Promise<void> {
  await page.route("**/api/graphql", async (route) => {
    const query = (route.request().postDataJSON() as { query?: string } | null)?.query ?? "";
    if (new RegExp(`\\b(query|mutation) ${operation}\\b`).test(query)) {
      await route.fulfill({ contentType: "application/json", body: JSON.stringify(reply) });
      return;
    }
    await route.fallback();
  });
}

// A fresh server: the wizard opens on its first step.
export async function routeFreshSetup(page: Page): Promise<void> {
  await page.route("**/api/setup", (route) =>
    route.fulfill({ contentType: "application/json", body: JSON.stringify({ required: true }) }),
  );
}

// The seeded library's node. Home and Ambient are nodes too, but /all needs a library behind it.
export async function libraryNodeHref(page: Page): Promise<string> {
  await page.goto("/web/");
  // On a phone the navigation is a dialog that mounts its links only while open.
  if ((page.viewportSize()?.width ?? Infinity) <= 760) {
    await page.getByRole("button", { name: "Navigation" }).click();
  }
  const link = page.locator('a[href*="/n/library-"]').first();
  await link.waitFor({ state: "attached" });
  const href = await link.getAttribute("href");
  expect(href, "a seeded library node link on the home page").toBeTruthy();
  // The sidebar links a Library to its last-used pivot (All by default); callers append the pivot they want.
  return (href as string).replace(/(\/n\/[^/?#]+).*$/, "$1");
}

// The development seed has no Collections; collection and playlist detail read this one.
export const FIXTURE_COLLECTION = {
  id: "collection-fixture",
  libraryID: "library-fixture",
  name: "Fixture Collection",
  sortOrder: 0,
  memberCount: 0,
  members: [],
};

// A smart playlist (CORE-2771) with no rules; its item read is answered empty.
export const FIXTURE_SMART_PLAYLIST = {
  id: "smart-fixture",
  libraryID: "library-fixture",
  name: "Fixture Smart Playlist",
  sourceExpr: JSON.stringify({ kind: "rules", match: "all", rules: [], limit: 25 }),
  sortExpr: JSON.stringify({ by: "title", dir: "asc" }),
};

// The development seed has no Tags; the tag manager reads this small tree, a long name included.
export const FIXTURE_TAGS = [
  { id: "tag-fav", name: "Favorites", assignmentCount: 42 },
  { id: "tag-week", name: "This week", parentTagID: "tag-fav", assignmentCount: 5 },
  {
    id: "tag-long",
    name: "A deliberately long tag name that has to truncate instead of pushing the row actions off",
    assignmentCount: 1280,
  },
  { id: "tag-arc", name: "Archive", assignmentCount: 96 },
  { id: "tag-old", name: "Holiday 2025", trashedAt: "2026-11-01T09:30:00Z", assignmentCount: 0 },
].map((tag) => ({
  parentTagID: null,
  trashedAt: null,
  createdAt: "2026-10-01T00:00:00Z",
  updatedAt: "2026-10-01T00:00:00Z",
  ...tag,
}));

// The development seed follows no feeds; the Following pivot and one feed's catalogue read these.
export const FIXTURE_SUBSCRIPTION = {
  id: "subscription-fixture",
  libraryID: "library-fixture",
  title: "Fixture Feed",
  downloadPolicy: "latest",
  downloadLatestN: 3,
  healthStatus: "healthy",
  lastErrorClass: null,
  failingSince: null,
  nextPollAt: "2026-11-21T12:00:00Z",
  lastPolledAt: "2026-11-21T08:00:00Z",
  entryCount: 1,
  downloadedCount: 0,
  catalogBytes: 0,
};

export const FIXTURE_FEED_ENTRY = {
  mediaID: "media-alpha",
  title: "Fixture Episode",
  publishedAt: "2026-11-20T08:00:00Z",
  feedPosition: 1,
  enclosureLength: 1048576,
  downloadState: "notDownloaded",
  availability: "available",
};

// The development seed loads no Integration Worker, so the plugin surface route reads this one.
export const FIXTURE_PLUGIN_SURFACE = {
  pluginID: "fixture-worker",
  surfaceID: "queue",
  placement: "workflow",
  slot: "",
  title: "Fixture Queue",
  navLabel: "Queue",
  description: "",
  searchPlaceholder: "",
  searchable: true,
  adminOnly: false,
  healthy: true,
  officialSigned: true,
  pluginProvenance: "First-Party",
  pluginTrustState: "Trusted",
  storeSensitivity: "",
};

// The development seed has no image Media (media-alpha is a video, which /view hands to the
// player); the image viewer reads this one.
export const FIXTURE_IMAGE = {
  id: "image-fixture",
  title: "Fixture Photo",
  mediaClass: "image",
  libraryID: "library-fixture",
  favorited: false,
  artworkSlots: {},
  credits: [],
};

export const FIXTURE_ENTITY = {
  id: "entity-fixture",
  kind: "category",
  title: "Fixture Category",
  fields: [],
};

// Navigate to a screen, filling route parameters from the seeded harness.
export async function gotoScreen(page: Page, screen: string): Promise<void> {
  switch (screen) {
    case "/setup":
      await routeFreshSetup(page);
      await page.goto("/web/setup");
      return;
    case "/n/:nodeId":
      await page.goto(await libraryNodeHref(page));
      return;
    case "/n/:nodeId/all":
      await page.goto(`${await libraryNodeHref(page)}/all`);
      // The page redirects away when the node has no library, so wait for its own toolbar.
      await expect(page.getByRole("button", { name: /^Sort by / })).toBeVisible();
      await expect(page).toHaveURL(/\/all$/);
      return;
    case "/n/:nodeId/collections":
    case "/n/:nodeId/categories": {
      const pivot = screen.slice(screen.lastIndexOf("/"));
      await page.goto(`${await libraryNodeHref(page)}${pivot}`);
      // The page redirects away when the node has no library, so wait for the pivot URL to hold.
      await expect(page.getByRole("heading", { level: 1 })).toBeVisible();
      await expect(page).toHaveURL(new RegExp(`${pivot}$`));
      return;
    }
    case "/n/:nodeId/feeds": {
      await routeOperation(page, "FeedSubscriptions", {
        data: { subscriptions: [FIXTURE_SUBSCRIPTION] },
      });
      await page.goto(`${await libraryNodeHref(page)}/feeds`);
      // The page redirects away when the node has no library, so wait for its own list.
      await expect(page.getByText(FIXTURE_SUBSCRIPTION.title).first()).toBeVisible();
      await expect(page).toHaveURL(/\/feeds$/);
      return;
    }
    case "/n/:nodeId/feeds/:subscriptionId": {
      await routeOperation(page, "FeedSubscriptions", {
        data: { subscriptions: [FIXTURE_SUBSCRIPTION] },
      });
      await routeOperation(page, "SubscriptionEntries", {
        data: { subscriptionEntries: [FIXTURE_FEED_ENTRY] },
      });
      await page.goto(`${await libraryNodeHref(page)}/feeds/${FIXTURE_SUBSCRIPTION.id}`);
      await expect(
        page.getByRole("heading", { level: 1, name: FIXTURE_SUBSCRIPTION.title }),
      ).toBeVisible();
      return;
    }
    case "/view/*":
      await routeOperation(page, "Media", { data: { media: FIXTURE_IMAGE } });
      await routeOperation(page, "MediaFields", { data: { mediaFields: [] } });
      await page.goto(`/web/view/${FIXTURE_IMAGE.id}`);
      {
        // The viewer hides its chrome after 3 s without pointer movement, which a slow load
        // can outlast; a move brings it back.
        const heading = page.getByRole("heading", { level: 1, name: FIXTURE_IMAGE.title });
        await expect(heading).toBeAttached();
        const size = page.viewportSize();
        if (size) await page.mouse.move(size.width / 2, size.height / 2);
        await expect(heading).toBeVisible();
      }
      return;
    case "/slideshow":
      await page.goto("/web/slideshow?source=all-items");
      await expect(page.getByRole("region")).toBeVisible();
      return;
    case "/entity/:entityId":
      // The development seed has no Entities, so the detail page reads a stubbed one.
      await routeOperation(page, "Entity", { data: { entity: FIXTURE_ENTITY } });
      await routeOperation(page, "MediaForEntity", { data: { mediaForEntity: [] } });
      await page.goto(`/web/entity/${FIXTURE_ENTITY.id}`);
      await expect(
        page.getByRole("heading", { level: 1, name: FIXTURE_ENTITY.title }),
      ).toBeVisible();
      return;
    case "/credits/*":
      await page.goto("/web/credits/media-alpha");
      // The heading renders only once the seeded Media has loaded; NotAvailable has its own.
      await expect(page.getByRole("heading", { level: 1, name: "Cast & Crew" })).toBeVisible();
      return;
    case "/seeall/:sourceId":
      await page.goto("/web/");
      await page.getByRole("button", { name: "See all" }).first().click();
      await expect(page).toHaveURL(/\/seeall\//);
      return;
    case "/collections/:libraryId/:collectionId":
      await routeOperation(page, "Collections", { data: { collections: [FIXTURE_COLLECTION] } });
      await routeOperation(page, "CollectionItems", { data: { sourceItems: [] } });
      await page.goto(`/web/collections/${FIXTURE_COLLECTION.libraryID}/${FIXTURE_COLLECTION.id}`);
      await expect(
        page.getByRole("heading", { level: 1, name: FIXTURE_COLLECTION.name }),
      ).toBeVisible();
      return;
    case "/playlists/:playlistId":
      await routeOperation(page, "Collections", { data: { collections: [FIXTURE_COLLECTION] } });
      await page.goto(`/web/playlists/${FIXTURE_COLLECTION.id}`);
      await expect(
        page.getByRole("heading", { level: 1, name: FIXTURE_COLLECTION.name }),
      ).toBeVisible();
      return;
    case "/playlists/smart/:smartId":
      await routeOperation(page, "SmartCollections", {
        data: { smartCollections: [FIXTURE_SMART_PLAYLIST] },
      });
      await routeOperation(page, "SmartCollectionItems", { data: { sourceItems: [] } });
      await page.goto(`/web/playlists/smart/${FIXTURE_SMART_PLAYLIST.id}`);
      await expect(
        page.getByRole("heading", { level: 1, name: FIXTURE_SMART_PLAYLIST.name }),
      ).toBeVisible();
      return;
    case "/manage/items/:mediaID":
      await page.goto("/web/manage/items/media-alpha");
      // The editor's Details section renders only once the seeded Media has loaded.
      await expect(page.getByRole("heading", { level: 3, name: "Details" })).toBeVisible();
      return;
    case "/party":
      // No live session: the host page shows its start form.
      await routeOperation(page, "PartySession", { data: { partySession: null } });
      await page.goto("/web/party");
      await expect(page.getByRole("heading", { level: 1, name: "Karaoke party" })).toBeVisible();
      return;
    case "/party/stage/:sessionID":
      // Between songs: the stage shows the join code and nothing plays.
      await routeOperation(page, "PartyScreenRegister", {
        data: {
          partyScreenRegister: {
            id: "screen-fixture",
            name: "Pop-out stage",
            kind: "popout",
            carrier: "local",
            lead: true,
            ticker: true,
            offsetMS: 0,
            rttMS: 0,
            reportedAt: "",
          },
        },
      });
      await routeOperation(page, "PartyScreenReport", { data: { partyScreenReport: true } });
      await routeOperation(page, "PartyStage", {
        data: {
          partyStage: {
            sessionID: "party-fixture",
            serverNowMS: Date.now(),
            current: null,
            playback: null,
            upNext: [],
            ticker: true,
            joinCode: "QZXW",
            joinPath: "/web/join/QZXW",
          },
        },
      });
      await page.goto("/web/party/stage/party-fixture");
      await expect(page.getByText("QZXW", { exact: true })).toBeVisible();
      return;
    case "/plugin/:pluginID/:surfaceID":
      await routeOperation(page, "PluginSurfaces", {
        data: { pluginSurfaces: [FIXTURE_PLUGIN_SURFACE] },
      });
      await routeOperation(page, "PluginSurfaceQuery", {
        data: {
          pluginSurfaceQuery: {
            title: FIXTURE_PLUGIN_SURFACE.title,
            emptyMessage: "Nothing queued",
            workflowSurfaceID: FIXTURE_PLUGIN_SURFACE.surfaceID,
            filters: [],
            headerToggles: [],
            headerActions: [],
            items: [],
          },
        },
      });
      await page.goto(
        `/web/plugin/${FIXTURE_PLUGIN_SURFACE.pluginID}/${FIXTURE_PLUGIN_SURFACE.surfaceID}`,
      );
      await expect(
        page.getByRole("heading", { level: 1, name: FIXTURE_PLUGIN_SURFACE.title }),
      ).toBeVisible();
      return;
    case "/watch/*":
      await page.goto("/web/watch/media-alpha");
      await expect(page.getByRole("button", { name: "Back" }).first()).toBeVisible();
      return;
    default:
      await page.goto(`/web${screen}`);
      if (screen.startsWith("/console")) {
        await expect(page.getByRole("navigation", { name: "Console" })).toBeVisible();
      }
  }
}
