// Stubs and fixtures shared by the UI state specs (ui-states.spec.ts, catalog.spec.ts).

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
  return href as string;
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

// The catalog's frozen browser clock (catalog.spec.ts FIXED_NOW) plus the server's default
// 15-minute Admin Session (store.DefaultAdminSessionMinutes). A catalog state that changes the
// console's Admin Session length would need its own expiry here.
const CATALOG_ADMIN_SESSION_EXPIRY = new Date(Date.UTC(2026, 11, 1, 12, 15)).toISOString();

// The server stamps an Admin Session's expiry from its own wall clock (unlock + 15 min), while
// the page counts the top-bar badge down from the frozen catalog clock, so "N days left" grew by
// one every day. Keep the server's answer (active or not) and move only an open session's
// expiry onto the frozen clock.
async function routeAdminSessionExpiry(page: Page): Promise<void> {
  await page.route("**/api/graphql", async (route) => {
    const query = (route.request().postDataJSON() as { query?: string } | null)?.query ?? "";
    const field = /\bquery AdminSession\b/.test(query)
      ? "adminSession"
      : /\bmutation VerifyAdminSession\b/.test(query)
        ? "verifyAdminSession"
        : null;
    if (field === null) {
      await route.fallback();
      return;
    }
    const response = await route.fetch();
    let body: { data?: Record<string, { active?: boolean; expiresAt?: string | null } | null> };
    try {
      body = await response.json();
    } catch {
      // Not JSON (an error page): pass the server's answer through unchanged.
      await route.fulfill({ response });
      return;
    }
    const session = body.data?.[field];
    if (session?.active && session.expiresAt) session.expiresAt = CATALOG_ADMIN_SESSION_EXPIRY;
    await route.fulfill({ response, json: body });
  });
}

// The seeded server's activity log, device list, engagement summary and watch history grow with
// every test that enrols a device, mints a code or plays media, and carry real-clock times. A
// catalog shot must not depend on which tests ran before it, so these reads are fixed.
export async function routeVolatileData(page: Page): Promise<void> {
  const at = (hours: number) => new Date(Date.UTC(2026, 11, 1, 12 - hours)).toISOString();
  await routeAdminSessionExpiry(page);
  // Due times count from the server's real start, so the seeded Schedules keep their rows only.
  await page.route("**/api/graphql", async (route) => {
    const query = (route.request().postDataJSON() as { query?: string } | null)?.query ?? "";
    if (!/\bquery Schedules\b/.test(query)) return route.fallback();
    const response = await route.fetch();
    const json = (await response.json()) as {
      data?: { schedules?: { nextDue: string | null; lastEnqueued: string | null }[] | null };
    };
    for (const schedule of json.data?.schedules ?? []) {
      if (schedule.nextDue) schedule.nextDue = at(-1);
      if (schedule.lastEnqueued) schedule.lastEnqueued = at(23);
    }
    return route.fulfill({ response, json });
  });
  await routeOperation(page, "ActivityRecords", {
    data: {
      activityLog: [
        {
          id: "4",
          occurredAt: at(1),
          action: "media.trash",
          profileID: null,
          deviceID: null,
          targetType: "media",
          targetID: "m-1",
          libraryID: null,
          reversible: false,
        },
        {
          id: "3",
          occurredAt: at(5),
          action: "admin.login",
          profileID: null,
          deviceID: null,
          targetType: null,
          targetID: null,
          libraryID: null,
          reversible: false,
        },
        {
          id: "2",
          occurredAt: at(26),
          action: "admin.login",
          profileID: null,
          deviceID: null,
          targetType: null,
          targetID: null,
          libraryID: null,
          reversible: false,
        },
        {
          id: "1",
          occurredAt: at(50),
          action: "media.trash",
          profileID: null,
          deviceID: null,
          targetType: "media",
          targetID: "m-2",
          libraryID: null,
          reversible: false,
        },
      ],
    },
  });
  const device = (id: string, name: string, role: string, current = false) => ({
    deviceID: id,
    name,
    role,
    revoked: false,
    current,
    signedIn: true,
    playerProfileID: null,
    playerDisplayName: null,
  });
  await routeOperation(page, "Devices", {
    data: {
      devices: [
        device("d-this", "This browser", "MANAGER", true),
        device("d-mac", "Manager", "MANAGER"),
        device("d-tv", "TV", "VIEWER"),
        device("d-phone", "Phone", "VIEWER"),
      ],
    },
  });
  await routeOperation(page, "MyDataSummary", {
    data: {
      myDataSummary: {
        plays: 12,
        watched: 5,
        favorites: 3,
        queueEntries: 2,
        libraryCount: 1,
        libraryBreakdown: [],
        firstActivity: at(24 * 20),
        lastActivity: at(2),
      },
    },
  });
  // Watch history as a profile that has played nothing: a player state run earlier on the same
  // worker's viewer would otherwise add its play to the mydata shots.
  await routeOperation(page, "MyPlayStats", {
    data: {
      myPlayStats: {
        windowDays: 30,
        since: at(24 * 30),
        until: at(0),
        totalPlays: 0,
        totalWatchedSeconds: 0,
        profiles: [],
        items: [],
        devices: [],
        methods: [],
        days: [],
      },
    },
  });
  await routeOperation(page, "MyPlayHistory", { data: { myPlayHistory: [] } });
  await routeOperation(page, "MySessions", {
    data: {
      mySessions: {
        sessions: [
          {
            id: "s-1",
            deviceID: "d-this",
            deviceName: "This browser",
            deviceRole: "VIEWER",
            current: true,
            expiresAt: at(-24 * 30),
          },
          {
            id: "s-2",
            deviceID: "d-tv",
            deviceName: "TV",
            deviceRole: "VIEWER",
            current: false,
            expiresAt: at(-24 * 20),
          },
        ],
        streamTokens: [],
      },
    },
  });
  await routeOperation(page, "HostMetrics", {
    data: {
      hostMetrics: {
        intervalSeconds: 60,
        samples: Array.from({ length: 30 }, (_, i) => ({
          at: at(0.5 - (29 - i) / 60),
          cpuPercent: 12 + (i % 5),
          cpuKnown: true,
          memoryUsedBytes: 32 * 1024 ** 3,
          memoryTotalBytes: 64 * 1024 ** 3,
          sentBytesPerSecond: 0,
          receivedBytesPerSecond: 0,
        })),
      },
    },
  });
}
