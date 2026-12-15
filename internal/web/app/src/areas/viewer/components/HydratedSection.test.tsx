import "@testing-library/jest-dom/vitest";
import { act, cleanup, render, screen, waitFor } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { afterEach, describe, expect, it, vi } from "vitest";
import { ApiError, subscribeEvents } from "@/lib/api";
import { fetchMultiItemContainers } from "@/lib/graphql";
import type { Section, SourceItem } from "@/lib/graphql/types";
import { I18nProvider } from "@/lib/i18n";
import {
  clearViewerCache,
  readViewerCache,
  VIEWER_CACHE_STALE_MS,
  writeViewerCache,
} from "@/lib/viewerCache";
import {
  clearContinueWatchingRemoved,
  removeFromContinueWatching,
} from "../actions/continueWatching";
import { notifyEngagementChanged, useEngagementEvents } from "../actions/engagementSync";
import { fetchSectionItems } from "../lib/sections";
import { HydratedSection, SECTION_LOAD_TIMEOUT_MS, sectionCacheKey } from "./HydratedSection";

const identityMock = vi.hoisted(() => ({ identity: null as string | null }));

vi.mock("@/lib/api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/api")>();
  return { ...actual, subscribeEvents: vi.fn(() => () => {}) };
});

vi.mock("../lib/sections", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../lib/sections")>();
  return { ...actual, fetchSectionItems: vi.fn() };
});

vi.mock("@/lib/graphql", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/graphql")>()),
  fetchMultiItemContainers: vi.fn(async () => new Set<string>()),
  setContinueWatchingHidden: vi.fn(async () => ({
    id: "media-1",
    kind: "media",
    watched: false,
    watchlisted: false,
    rating: 0,
  })),
}));

// No identity by default: the state-family cases run uncached, as without a
// SessionProvider. The cache cases bind one explicitly.
vi.mock("@/lib/session", () => ({
  useViewerIdentity: () => identityMock.identity,
}));

const section: Section = {
  id: "sec-recent",
  kind: "shelf",
  title: { en: "Recent" },
  artworkSlot: "poster",
  source: { kind: "recent" } as Section["source"],
};

const item: SourceItem = {
  id: "media-1",
  kind: "media",
  title: "Visible item",
  artwork: { poster: "/poster.jpg" },
};

function renderSection(onConnectionLost = vi.fn()) {
  return render(
    <I18nProvider>
      <MemoryRouter>
        <HydratedSection
          section={section}
          libraryID="lib1"
          entityID=""
          onConnectionLost={onConnectionLost}
        />
      </MemoryRouter>
    </I18nProvider>,
  );
}

afterEach(() => {
  cleanup();
  vi.useRealTimers();
  vi.mocked(fetchSectionItems).mockReset();
  identityMock.identity = null;
  clearViewerCache();
});

describe("HydratedSection state-family conformance", () => {
  it("renders a fixed, inert skeleton while loading, then resolves without changing the slot shape", async () => {
    vi.mocked(fetchSectionItems).mockResolvedValue([item]);
    const { container } = renderSection();

    expect(container.innerHTML).toContain('aria-hidden="true"');
    expect(container.innerHTML).toContain("aspect-[2/3]");
    expect(container.querySelectorAll(".bf-shimmer")).toHaveLength(8);

    expect(await screen.findByRole("list", { name: "Recent" })).toBeInTheDocument();
    expect(screen.getByRole("link", { name: /^Visible item/ })).toBeVisible();
  });

  it("times out loading into the error path instead of spinning forever", () => {
    vi.useFakeTimers();
    vi.mocked(fetchSectionItems).mockReturnValue(new Promise(() => {}));
    const onConnectionLost = vi.fn();
    const { container } = renderSection(onConnectionLost);

    act(() => {
      vi.advanceTimersByTime(SECTION_LOAD_TIMEOUT_MS);
    });

    expect(onConnectionLost).toHaveBeenCalledTimes(1);
    expect(container).toBeEmptyDOMElement();
  });

  it("reports an uncached failure as failed, never as empty", async () => {
    vi.mocked(fetchSectionItems).mockRejectedValue(new Error("offline"));
    const onHydrationStateChange = vi.fn();
    render(
      <I18nProvider>
        <MemoryRouter>
          <HydratedSection
            section={section}
            libraryID="lib1"
            entityID=""
            onHydrationStateChange={onHydrationStateChange}
          />
        </MemoryRouter>
      </I18nProvider>,
    );

    await waitFor(() => expect(onHydrationStateChange).toHaveBeenLastCalledWith("failed"));
    expect(onHydrationStateChange).not.toHaveBeenCalledWith("empty");
  });

  it("collapses a no-access Source result exactly like a genuine empty Source result", async () => {
    vi.mocked(fetchSectionItems).mockResolvedValue([]);
    const empty = renderSection();
    await act(async () => {});
    const genuineEmpty = empty.container.innerHTML;
    cleanup();

    vi.mocked(fetchSectionItems).mockResolvedValue([]);
    const noAccess = renderSection();
    await act(async () => {});

    expect(noAccess.container.innerHTML).toBe(genuineEmpty);
    expect(noAccess.container.textContent).not.toMatch(
      /access|restricted|hidden|permission|count/i,
    );
  });
});

describe("HydratedSection Home scope (CORE-2360)", () => {
  it("asks for Home rows when rendering Home and keeps them in their own cache slot", async () => {
    vi.mocked(fetchSectionItems).mockResolvedValue([item]);
    render(
      <I18nProvider>
        <MemoryRouter>
          <HydratedSection section={section} libraryID="" entityID="" home />
        </MemoryRouter>
      </I18nProvider>,
    );

    await screen.findByRole("list", { name: "Recent" });
    expect(fetchSectionItems).toHaveBeenCalledWith(
      section,
      expect.objectContaining({ libraryID: "", home: true }),
      expect.any(AbortSignal),
    );
    expect(sectionCacheKey(section, "", "", null, true)).not.toBe(
      sectionCacheKey(section, "", "", null),
    );
  });

  it("does not ask for Home rows elsewhere", async () => {
    vi.mocked(fetchSectionItems).mockResolvedValue([item]);
    renderSection();

    await screen.findByRole("list", { name: "Recent" });
    expect(fetchSectionItems).toHaveBeenCalledWith(
      section,
      expect.objectContaining({ libraryID: "lib1", home: false }),
      expect.any(AbortSignal),
    );
  });
});

describe("HydratedSection identity-scoped cache", () => {
  const identity = JSON.stringify(["viewer", "p1", "adult", false]);
  const key = sectionCacheKey(section, "lib1", "", undefined);
  const fresh: SourceItem = { ...item, id: "media-2", title: "Fresh item" };

  it("renders cached items without a skeleton, then revalidates and stores the result", async () => {
    identityMock.identity = identity;
    writeViewerCache(identity, key, [item]);
    let resolve!: (value: SourceItem[]) => void;
    vi.mocked(fetchSectionItems).mockReturnValue(new Promise((r) => (resolve = r)));

    const { container } = renderSection();

    expect(container.querySelectorAll(".bf-shimmer")).toHaveLength(0);
    expect(screen.getByRole("link", { name: /^Visible item/ })).toBeVisible();
    expect(fetchSectionItems).toHaveBeenCalledTimes(1);

    await act(async () => resolve([fresh]));
    expect(screen.getByRole("link", { name: /^Fresh item/ })).toBeVisible();
    expect(screen.queryByRole("link", { name: /^Visible item/ })).toBeNull();
    expect(readViewerCache(identity, key)).toEqual([fresh]);
  });

  it("never renders items cached for a different identity", () => {
    writeViewerCache(identity, key, [item]);
    identityMock.identity = JSON.stringify(["viewer", "p1", "adult", true]);
    vi.mocked(fetchSectionItems).mockReturnValue(new Promise(() => {}));

    const { container } = renderSection();

    expect(container.querySelectorAll(".bf-shimmer")).toHaveLength(8);
    expect(screen.queryByRole("link", { name: /^Visible item/ })).toBeNull();
  });

  it("aborts the in-flight fetch on unmount and neither renders nor caches its result", async () => {
    identityMock.identity = identity;
    let resolve!: (value: SourceItem[]) => void;
    vi.mocked(fetchSectionItems).mockReturnValue(new Promise((r) => (resolve = r)));

    const view = renderSection();
    const signal = vi.mocked(fetchSectionItems).mock.calls[0][2];
    expect(signal?.aborted).toBe(false);

    view.unmount();
    expect(signal?.aborted).toBe(true);
    await act(async () => resolve([fresh]));
    expect(readViewerCache(identity, key)).toBeUndefined();
  });

  it("keeps cached items and raises connection-lost when revalidation fails", async () => {
    identityMock.identity = identity;
    writeViewerCache(identity, key, [item]);
    vi.mocked(fetchSectionItems).mockRejectedValue(new Error("offline"));
    const onConnectionLost = vi.fn();

    renderSection(onConnectionLost);

    await waitFor(() => expect(onConnectionLost).toHaveBeenCalledTimes(1));
    expect(screen.getByRole("link", { name: /^Visible item/ })).toBeVisible();
    expect(readViewerCache(identity, key)).toEqual([item]);
  });

  it("drops the cache and the cached items when revalidation is rejected as unauthorized", async () => {
    identityMock.identity = identity;
    writeViewerCache(identity, key, [item]);
    writeViewerCache(identity, "entity:other", { id: "other" });
    vi.mocked(fetchSectionItems).mockRejectedValue(new ApiError("forbidden", 403));

    const { container } = renderSection();

    await waitFor(() => expect(container).toBeEmptyDOMElement());
    expect(readViewerCache(identity, key)).toBeUndefined();
    expect(readViewerCache(identity, "entity:other")).toBeUndefined();
  });

  it("skips redundant background re-fetch on immediate revisit when fresh, then revalidates once stale", async () => {
    vi.useFakeTimers();
    vi.setSystemTime(new Date("2026-12-15T00:00:00Z"));
    identityMock.identity = identity;
    vi.mocked(fetchSectionItems).mockResolvedValue([item]);

    const first = renderSection();
    await act(async () => {});
    expect(fetchSectionItems).toHaveBeenCalledTimes(1);
    first.unmount();

    // Immediate back/forward revisit within VIEWER_CACHE_STALE_MS skips network revalidation.
    const onHydrationStateChange = vi.fn();
    const second = render(
      <I18nProvider>
        <MemoryRouter>
          <HydratedSection
            section={section}
            libraryID="lib1"
            entityID=""
            onHydrationStateChange={onHydrationStateChange}
          />
        </MemoryRouter>
      </I18nProvider>,
    );
    expect(screen.getByRole("link", { name: /^Visible item/ })).toBeVisible();
    expect(fetchSectionItems).toHaveBeenCalledTimes(1);
    expect(onHydrationStateChange).toHaveBeenLastCalledWith("visible");
    second.unmount();

    // Once stale, remounting revalidates in the background.
    vi.advanceTimersByTime(VIEWER_CACHE_STALE_MS);
    vi.mocked(fetchSectionItems).mockResolvedValue([fresh]);
    renderSection();
    await act(async () => {});
    expect(fetchSectionItems).toHaveBeenCalledTimes(2);
    expect(screen.getByRole("link", { name: /^Fresh item/ })).toBeVisible();
  });
});

describe("HydratedSection Continue Watching removal (CORE-2017)", () => {
  afterEach(() => act(() => clearContinueWatchingRemoved()));

  it("drops a removed card at once and empties the row when it was the last", async () => {
    const continueRow: Section = {
      ...section,
      id: "sec-continue",
      title: { en: "Continue Watching" },
      source: { kind: "continue-watching" } as Section["source"],
    };
    vi.mocked(fetchSectionItems).mockResolvedValue([item]);
    const onHydrationStateChange = vi.fn();
    render(
      <I18nProvider>
        <MemoryRouter>
          <HydratedSection
            section={continueRow}
            libraryID=""
            entityID=""
            onHydrationStateChange={onHydrationStateChange}
          />
        </MemoryRouter>
      </I18nProvider>,
    );
    expect(await screen.findByRole("link", { name: /^Visible item/ })).toBeVisible();
    // The revalidation the removal starts never settles, so only the local
    // removal can take the card off the row.
    vi.mocked(fetchSectionItems).mockReturnValue(new Promise(() => {}));
    await act(() => removeFromContinueWatching("media-1", "Visible item"));
    expect(screen.queryByRole("link", { name: /^Visible item/ })).toBeNull();
    expect(onHydrationStateChange).toHaveBeenLastCalledWith("empty");
  });

  it("shows each row the server's answer to a read started after the write", async () => {
    const continueRow = (id: string): Section => ({
      ...section,
      id,
      title: { en: id },
      source: { kind: "continue-watching" } as Section["source"],
    });
    const other: SourceItem = { ...item, id: "media-2", title: "Other item" };
    const reads: Record<string, Array<(items: SourceItem[]) => void>> = { all: [], filtered: [] };
    vi.mocked(fetchSectionItems).mockImplementation(
      (s) => new Promise((resolve) => reads[s.id].push(resolve)),
    );
    render(
      <I18nProvider>
        <MemoryRouter>
          <HydratedSection section={continueRow("all")} libraryID="" entityID="" />
          <HydratedSection section={continueRow("filtered")} libraryID="" entityID="" />
        </MemoryRouter>
      </I18nProvider>,
    );
    await act(async () => {
      reads.all[0]([item]);
      reads.filtered[0]([other]);
    });
    expect(await screen.findByRole("link", { name: /^Visible item/ })).toBeVisible();
    await act(() => removeFromContinueWatching("media-1", "Visible item"));
    expect(screen.queryByRole("link", { name: /^Visible item/ })).toBeNull();
    // Both rows revalidate after the write. A filtered row that never listed
    // the card answers first: the other row keeps it out.
    expect(reads.all).toHaveLength(2);
    expect(reads.filtered).toHaveLength(2);
    await act(async () => reads.filtered[1]([other]));
    expect(screen.queryByRole("link", { name: /^Visible item/ })).toBeNull();
    // The card's own row lists it again (it was played since): show it.
    await act(async () => reads.all[1]([item]));
    expect(screen.getByRole("link", { name: /^Visible item/ })).toBeVisible();
  });

  it("keeps a card a fresh read showed again through a cached revalidation", async () => {
    identityMock.identity = "viewer-cw";
    const continueRow: Section = {
      ...section,
      id: "sec-continue-cached",
      title: { en: "Continue Watching" },
      source: { kind: "continue-watching" } as Section["source"],
    };
    const reads: Array<(items: SourceItem[]) => void> = [];
    vi.mocked(fetchSectionItems).mockImplementation(
      () => new Promise((resolve) => reads.push(resolve)),
    );
    render(
      <I18nProvider>
        <MemoryRouter>
          <HydratedSection section={continueRow} libraryID="" entityID="" />
        </MemoryRouter>
      </I18nProvider>,
    );
    await act(async () => reads[0]([item]));
    await act(() => removeFromContinueWatching("media-1", "Visible item"));
    expect(screen.queryByRole("link", { name: /^Visible item/ })).toBeNull();
    // The read after the write lists the card again (it was played since).
    await act(async () => reads[1]([{ ...item }]));
    expect(screen.getByRole("link", { name: /^Visible item/ })).toBeVisible();
    // Another revalidation serves that read from the cache while it runs: the
    // cached list keeps its read sequence, so the card stays.
    act(() => notifyEngagementChanged());
    expect(reads).toHaveLength(3);
    expect(screen.getByRole("link", { name: /^Visible item/ })).toBeVisible();
  });

  it("refreshes shelf card progress and finished marks when an engagement-changed SSE arrives", async () => {
    vi.mocked(subscribeEvents).mockClear();
    let currentItem: SourceItem = { ...item };
    vi.mocked(fetchSectionItems).mockImplementation(async () => [currentItem]);

    function OpenShelfPage() {
      useEngagementEvents();
      return <HydratedSection section={section} libraryID="" entityID="" />;
    }

    render(
      <I18nProvider>
        <MemoryRouter>
          <OpenShelfPage />
        </MemoryRouter>
      </I18nProvider>,
    );

    expect(await screen.findByRole("link", { name: "Visible item" })).toBeVisible();
    const deliver = vi.mocked(subscribeEvents).mock.calls[0]?.[0];
    expect(deliver).toBeTypeOf("function");

    const sendInvalidation = (reason: string) =>
      act(() => {
        deliver?.(
          new MessageEvent("client.invalidate", {
            data: JSON.stringify({
              kind: "client.invalidate",
              aggregateType: "invalidation",
              aggregateID: "profile-default",
              payload: { profileID: "profile-default", reason },
            }),
          }),
        );
      });

    // Unrelated invalidation leaves the shelf alone.
    const readsBefore = vi.mocked(fetchSectionItems).mock.calls.length;
    sendInvalidation("access-changed");
    expect(vi.mocked(fetchSectionItems).mock.calls.length).toBe(readsBefore);

    // Pausing on another client publishes engagement-changed -> card shows progress.
    currentItem = { ...item, engagement: { positionSeconds: 60, durationSeconds: 120 } };
    sendInvalidation("engagement-changed");
    expect(await screen.findByRole("link", { name: "Visible item, 1 minute left" })).toBeVisible();

    // Finishing on another client publishes engagement-changed -> card shows Finished.
    currentItem = { ...item, engagement: { completed: true } };
    sendInvalidation("engagement-changed");
    expect(await screen.findByRole("link", { name: "Visible item, Finished" })).toBeVisible();
  });

  it("folds multi-track albums on music playback shelves while preserving 1-track singles", async () => {
    vi.mocked(fetchMultiItemContainers).mockResolvedValue(new Set(["album-revolver"]));
    const mostPlayed: Section = {
      id: "most-played",
      kind: "shelf",
      title: { en: "Most Played" },
      artworkSlot: "poster",
      source: { kind: "most-played" },
    };
    const track = (id: string, title: string, albumID: string, albumTitle: string): SourceItem => ({
      id,
      kind: "media",
      title,
      mediaClass: "audio",
      container: { id: albumID, title: albumTitle, artwork: { poster: `/art/${albumID}.jpg` } },
    });
    vi.mocked(fetchSectionItems).mockResolvedValue([
      track("t1", "Taxman", "album-revolver", "Revolver"),
      track("t2", "What Was I Made For", "album-single", "What Was I Made For"),
    ]);

    render(
      <I18nProvider>
        <MemoryRouter>
          <HydratedSection section={mostPlayed} libraryID="lib-music" entityID="" />
        </MemoryRouter>
      </I18nProvider>,
    );

    expect(await screen.findByRole("link", { name: "Revolver" })).toHaveAttribute(
      "href",
      "/entity/album-revolver",
    );
    expect(screen.getByRole("link", { name: /^What Was I Made For/ })).toHaveAttribute(
      "href",
      "/media/t2",
    );
  });

  it("reports failed rather than empty when a cached empty section fails to revalidate", async () => {
    const identity = JSON.stringify(["viewer", "p1", "adult", false]);
    const key = sectionCacheKey(section, "lib1", "", undefined);
    identityMock.identity = identity;
    writeViewerCache(identity, key, []);
    vi.mocked(fetchSectionItems).mockRejectedValue(new Error("offline"));
    const onHydrationStateChange = vi.fn();
    const onConnectionLost = vi.fn();

    render(
      <I18nProvider>
        <MemoryRouter>
          <HydratedSection
            section={section}
            libraryID="lib1"
            entityID=""
            onHydrationStateChange={onHydrationStateChange}
            onConnectionLost={onConnectionLost}
          />
        </MemoryRouter>
      </I18nProvider>,
    );

    await waitFor(() => expect(onConnectionLost).toHaveBeenCalledTimes(1));
    expect(onHydrationStateChange).toHaveBeenLastCalledWith("failed");
  });
});

describe("HydratedSection viewport gating and priority hints", () => {
  it("defers below-the-fold fetches until IntersectionObserver triggers with rootMargin 400px 0px", async () => {
    vi.mocked(fetchSectionItems).mockResolvedValue([item]);
    let observerCallback: IntersectionObserverCallback | undefined;
    let observerOptions: IntersectionObserverInit | undefined;
    const observe = vi.fn();
    const disconnect = vi.fn();

    class MockIntersectionObserver {
      constructor(cb: IntersectionObserverCallback, options?: IntersectionObserverInit) {
        observerCallback = cb;
        observerOptions = options;
      }
      observe = observe;
      disconnect = disconnect;
      unobserve = vi.fn();
      takeRecords = vi.fn(() => []);
      root = null;
      rootMargin = "";
      thresholds = [];
    }

    vi.stubGlobal("IntersectionObserver", MockIntersectionObserver);
    try {
      render(
        <I18nProvider>
          <MemoryRouter>
            <HydratedSection section={section} libraryID="lib1" entityID="" />
          </MemoryRouter>
        </I18nProvider>,
      );

      expect(observe).toHaveBeenCalledTimes(1);
      expect(observerOptions).toEqual({ rootMargin: "400px 0px" });
      expect(fetchSectionItems).not.toHaveBeenCalled();

      act(() => {
        observerCallback?.(
          [{ isIntersecting: true } as IntersectionObserverEntry],
          {} as IntersectionObserver,
        );
      });

      expect(await screen.findByRole("link", { name: /^Visible item/ })).toBeVisible();
      expect(fetchSectionItems).toHaveBeenCalledTimes(1);
      expect(disconnect).toHaveBeenCalled();
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it("fetches eager sections immediately even before intersection and prioritizes the first 6 cards", async () => {
    const items: SourceItem[] = Array.from({ length: 8 }, (_, idx) => ({
      id: `m-${idx}`,
      kind: "media",
      title: `Item ${idx}`,
      artwork: { poster: `/poster-${idx}.jpg` },
    }));
    vi.mocked(fetchSectionItems).mockResolvedValue(items);

    class MockIntersectionObserver {
      observe = vi.fn();
      disconnect = vi.fn();
      unobserve = vi.fn();
      takeRecords = vi.fn(() => []);
      root = null;
      rootMargin = "";
      thresholds = [];
    }

    vi.stubGlobal("IntersectionObserver", MockIntersectionObserver);
    try {
      const { container } = render(
        <I18nProvider>
          <MemoryRouter>
            <HydratedSection section={section} libraryID="lib1" entityID="" eager />
          </MemoryRouter>
        </I18nProvider>,
      );

      expect(await screen.findByRole("link", { name: /^Item 0/ })).toBeVisible();
      expect(fetchSectionItems).toHaveBeenCalledTimes(1);
      const imgs = Array.from(container.querySelectorAll(".bf-poster img"));
      expect(imgs).toHaveLength(8);
      for (let i = 0; i < 6; i += 1) {
        expect(imgs[i]).toHaveAttribute("loading", "eager");
        expect(imgs[i]).toHaveAttribute("fetchpriority", "high");
        expect(imgs[i]).toHaveAttribute("decoding", "async");
      }
      for (let i = 6; i < 8; i += 1) {
        expect(imgs[i]).toHaveAttribute("loading", "lazy");
        expect(imgs[i]).not.toHaveAttribute("fetchpriority");
        expect(imgs[i]).toHaveAttribute("decoding", "async");
      }
    } finally {
      vi.unstubAllGlobals();
    }
  });
});
