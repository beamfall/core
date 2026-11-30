import "@testing-library/jest-dom/vitest";
import { act, cleanup, render, screen } from "@testing-library/react";
import type { ReactNode } from "react";
import { MemoryRouter, Route, Routes } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { I18nProvider } from "@/lib/i18n";
import { clearViewerCache } from "@/lib/viewerCache";
import { resetHomeNetworkProbeForTest } from "../lib/watchTogether";
import { MediaDetailPage } from "./MediaDetailPage";

// CORE-3790: a locked title swaps the actions for Ask a parent (managed only),
// from the fresh read's locked flag, and shows the stored verdict on first load.

const mocks = vi.hoisted(() => ({
  identity: JSON.stringify(["viewer", "p1", "managed", false]),
  profile: "managed",
}));

vi.mock("@/lib/session", () => ({
  useViewerIdentity: () => mocks.identity,
  useSession: () => ({
    manifest: null,
    revealed: false,
    session: { profileID: "p1", profile: mocks.profile },
  }),
}));
vi.mock("@/components/chrome/AppShell", () => ({
  AppShell: ({ children }: { children: ReactNode }) => <main>{children}</main>,
}));
vi.mock("../components/ViewerActions", () => ({ ViewerActions: () => null }));
vi.mock("../player/preload", () => ({ preloadPlayer: vi.fn() }));

const base = {
  id: "m1",
  title: "A Film",
  summary: "Summary",
  year: 2001,
  durationSeconds: 8100,
  mediaClass: "video",
  libraryID: "lib-films",
  favorited: false,
  artworkSlots: { poster: "/api/media/artwork/m1/poster?v=1" },
};
let media: Record<string, unknown> = base;

beforeEach(() => {
  resetHomeNetworkProbeForTest();
  vi.stubGlobal(
    "fetch",
    vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      if (!String(input).endsWith("/api/graphql")) return new Response("{}", { status: 404 });
      const { query } = JSON.parse(String(init?.body)) as { query: string };
      const field = /\s*(\w+)/.exec(query.slice(query.indexOf("{") + 1))?.[1] ?? "";
      const answers: Record<string, unknown> = {
        media,
        mediaRelations: { locked: false, media: [] },
        pendingAccessRequests: [],
        itemState: { id: "m1", kind: "media", watched: false, watchlisted: false, rating: 0 },
      };
      const data = { [field]: field in answers ? answers[field] : null };
      return new Response(JSON.stringify({ data }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }),
  );
});

afterEach(() => {
  cleanup();
  clearViewerCache();
  vi.unstubAllGlobals();
  window.localStorage.clear();
});

async function open(profile: "adult" | "managed") {
  mocks.profile = profile;
  mocks.identity = JSON.stringify(["viewer", "p1", profile, false]);
  render(
    <I18nProvider>
      <MemoryRouter initialEntries={["/media/m1"]}>
        <Routes>
          <Route path="/media/*" element={<MediaDetailPage />} />
        </Routes>
      </MemoryRouter>
    </I18nProvider>,
  );
  await screen.findByRole("heading", { level: 1, name: "A Film" });
  await act(async () => new Promise((r) => setTimeout(r, 20)));
}

describe("MediaDetailPage locked title (CORE-3790)", () => {
  it("swaps Play for Ask a parent for a managed profile on a direct link", async () => {
    media = { ...base, locked: true };
    await open("managed");
    expect(screen.getByRole("button", { name: "Ask a parent" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /^Play A Film$/ })).toBeNull();
    expect(screen.queryByRole("button", { name: /Watch together/i })).toBeNull();
    expect(screen.queryByRole("button", { name: /on another device/i })).toBeNull();
  });

  it("keeps Play for a locked title when the caller is an adult", async () => {
    media = { ...base, locked: true };
    await open("adult");
    expect(screen.queryByRole("button", { name: "Ask a parent" })).toBeNull();
    expect(screen.getByRole("button", { name: /^Play A Film$/ })).toBeInTheDocument();
  });

  it("shows the denied state from the stored request on a fresh load", async () => {
    media = {
      ...base,
      locked: true,
      accessRequest: {
        id: "r1",
        profileID: "p1",
        mediaID: "m1",
        status: "resolved",
        verdict: "denied",
        createdAt: "2026-06-20T00:00:00Z",
        ttlExpiresAt: "2026-06-27T00:00:00Z",
        responder: "",
      },
    };
    await open("managed");
    expect(screen.getByText("Not approved right now")).toBeInTheDocument();
  });

  it("offers no Ask when the fresh read is not locked", async () => {
    media = base;
    await open("managed");
    expect(screen.queryByRole("button", { name: "Ask a parent" })).toBeNull();
  });
});
