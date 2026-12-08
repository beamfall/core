import "@testing-library/jest-dom/vitest";
import { act, cleanup, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router";
import { afterEach, describe, expect, it, vi } from "vitest";
import {
  fetchFeedCategories,
  fetchFollowSuggestions,
  fetchTrendingFeeds,
  libraryHasFeedSubscriptions,
} from "@/lib/graphql";
import type { Section } from "@/lib/graphql/types";
import { I18nProvider } from "@/lib/i18n";
import { resetLibraryFeedsCache } from "../lib/feeds";
import { fetchSectionItems } from "../lib/sections";
import { LayoutView } from "./LayoutView";

// Empty-as-activation (onboarding-funnel §6): an empty browse is an ACTIVATION
// surface for the owner/manager (Start scan / Migrate), but stays a plain inert
// empty for every other surface — a managed/locked Profile or any no-access
// Reveal-filtered empty must be byte-indistinguishable from genuine-empty
// (ADR-0101 §2 / ADR-0004).

const mockSession = vi.fn();
vi.mock("@/lib/session", () => ({
  useSession: () => mockSession(),
  useViewerIdentity: () => null,
}));
vi.mock("../lib/sections", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../lib/sections")>();
  return { ...actual, fetchSectionItems: vi.fn() };
});
vi.mock("@/lib/graphql", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/graphql")>();
  return {
    ...actual,
    libraryHasFeedSubscriptions: vi.fn().mockResolvedValue(false),
    fetchTrendingFeeds: vi.fn().mockResolvedValue([]),
    fetchFeedCategories: vi.fn().mockResolvedValue([]),
    fetchFollowSuggestions: vi.fn().mockResolvedValue([]),
  };
});

function renderEmpty(isManager: boolean) {
  mockSession.mockReturnValue({ manifest: null, isManager });
  return render(
    <I18nProvider>
      <MemoryRouter>
        {/* A layout with no sections renders the empty branch. */}
        <LayoutView layout={{ id: "browse", sections: [] }} libraryID="lib1" />
      </MemoryRouter>
    </I18nProvider>,
  );
}

afterEach(() => {
  cleanup();
  resetLibraryFeedsCache();
  mockSession.mockReset();
  vi.mocked(fetchSectionItems).mockReset();
  vi.mocked(libraryHasFeedSubscriptions).mockReset().mockResolvedValue(false);
  vi.mocked(fetchTrendingFeeds).mockReset().mockResolvedValue([]);
  vi.mocked(fetchFeedCategories).mockReset().mockResolvedValue([]);
  vi.mocked(fetchFollowSuggestions).mockReset().mockResolvedValue([]);
});

describe("LayoutView empty-as-activation", () => {
  it("offers Start-scan / Migrate activation to the owner/manager", () => {
    renderEmpty(true);

    // Start first scan scans the existing Library in place (CORE-1606).
    expect(screen.getByRole("button", { name: /start first scan/i })).toBeInTheDocument();
    expect(screen.getByRole("link", { name: /migrate a library/i })).toHaveAttribute(
      "href",
      "/console/migrate",
    );
  });

  it("stays inert (no activation CTA) for a non-manager / no-access empty", () => {
    renderEmpty(false);

    // The original inert copy, and crucially NO activation links that could
    // betray hidden content on a Reveal-filtered or managed-profile surface.
    expect(screen.getByText(/nothing to show in this library yet/i)).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /start first scan/i })).toBeNull();
    expect(screen.queryByRole("link", { name: /migrate/i })).toBeNull();
  });

  it("renders nothing for an empty detail Layout inside an Entity", async () => {
    vi.mocked(fetchSectionItems).mockResolvedValue([]);
    mockSession.mockReturnValue({ manifest: null, isManager: true });
    const info: Section = {
      id: "info",
      kind: "info",
      title: { en: "About" },
      artworkSlot: "poster",
      source: { kind: "entity-media" } as Section["source"],
    };
    for (const sections of [[], [info]]) {
      const { container, unmount } = render(
        <I18nProvider>
          <MemoryRouter>
            <LayoutView layout={{ id: "detail", sections }} libraryID="" entityID="e1" />
          </MemoryRouter>
        </I18nProvider>,
      );
      await act(async () => {});
      expect(screen.queryByRole("status")).toBeNull();
      expect(screen.queryByRole("button", { name: /start first scan/i })).toBeNull();
      expect(container.textContent).toBe("");
      unmount();
    }
  });

  it("never offers the owner first-scan CTA when every Section failed to load", async () => {
    vi.mocked(fetchSectionItems).mockRejectedValue(new Error("offline"));
    mockSession.mockReturnValue({ manifest: null, isManager: true });
    const shelf: Section = {
      id: "recent",
      kind: "shelf",
      title: { en: "Recent" },
      artworkSlot: "poster",
      source: { kind: "recent" } as Section["source"],
    };
    render(
      <I18nProvider>
        <MemoryRouter>
          <LayoutView layout={{ id: "browse", sections: [shelf] }} libraryID="lib1" />
        </MemoryRouter>
      </I18nProvider>,
    );

    expect(await screen.findByRole("button", { name: /try again/i })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /start first scan/i })).toBeNull();
    expect(screen.queryByRole("link", { name: /migrate/i })).toBeNull();
  });

  it("treats a missing manifest as a load failure whose retry reloads the session", async () => {
    const refresh = vi.fn().mockResolvedValue(undefined);
    mockSession.mockReturnValue({ manifest: null, isManager: true, refresh });
    render(
      <I18nProvider>
        <MemoryRouter>
          <LayoutView layout={null} libraryID="" />
        </MemoryRouter>
      </I18nProvider>,
    );

    expect(screen.getByText(/could not reach the server/i)).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /start first scan/i })).toBeNull();
    await userEvent.setup().click(screen.getByRole("button", { name: /try again/i }));
    expect(refresh).toHaveBeenCalledTimes(1);
  });

  it("renders FeedFollowPanel with Trending Top Shows on an empty feed-backed library", async () => {
    vi.mocked(libraryHasFeedSubscriptions).mockResolvedValue(true);
    vi.mocked(fetchTrendingFeeds).mockResolvedValue([
      {
        feedURL: "https://feeds.example.com/top.xml",
        title: "Top Science Show",
        artworkURL: "",
        description: "Weekly science",
        source: "directory-chart",
      },
    ]);
    mockSession.mockReturnValue({
      session: { profile: "adult", deviceRole: "manager" },
      manifest: null,
      isManager: true,
    });

    render(
      <I18nProvider>
        <MemoryRouter>
          <LayoutView layout={{ id: "browse", sections: [] }} libraryID="lib-podcasts" />
        </MemoryRouter>
      </I18nProvider>,
    );

    expect(await screen.findByText("Top Science Show")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /start first scan/i })).toBeNull();
  });
});
