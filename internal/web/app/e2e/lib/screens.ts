// Navigate to any screen of the UI state inventory (ui-states.mjs), filling route parameters from
// the seeded harness or from small stubbed fixtures where the development seed has nothing to show.
// Shared by ui-states.spec.ts and responsive.spec.ts so both visit the same pages the same way.

import { expect, type Page } from "./test";
import {
  FIXTURE_COLLECTION,
  FIXTURE_ENTITY,
  FIXTURE_FEED_ENTRY,
  FIXTURE_IMAGE,
  FIXTURE_PLUGIN_SURFACE,
  FIXTURE_SMART_PLAYLIST,
  FIXTURE_SUBSCRIPTION,
  FIXTURE_TAGS,
  libraryNodeHref,
  routeFreshSetup,
  routeOperation,
} from "./ui-fixtures";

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
    case "/live/:libraryId/:sourceId":
      // No tuner in the development seed: an empty lineup and a tune with no stream show the
      // player's unavailable state without a failed request.
      await routeOperation(page, "LiveSources", { data: { liveSources: [] } });
      await page.route("**/api/playback-info", (route) =>
        route.fulfill({ contentType: "application/json", body: JSON.stringify({ streams: [] }) }),
      );
      await page.goto("/web/live/library-fixture/source-fixture");
      await expect(page.getByRole("alert")).toBeVisible();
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
      await page.getByRole("link", { name: "See all" }).first().click();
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
    case "/manage/items/:mediaID/:tab?":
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
        await expect(page.getByRole("navigation", { name: "Server" })).toBeVisible();
      }
  }
}
