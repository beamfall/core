import { act, cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { Profiler, type ReactNode, StrictMode, useEffect, useRef, useState } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { DECLARED_LOCALE_TAGS } from "@/l10n/locales";
import { fetchItemState, setRating } from "@/lib/graphql";
import type { SourceItem } from "@/lib/graphql/types";
import { I18nProvider } from "@/lib/i18n";
import {
  clearPhotoCullDevice,
  type PhotoCullScope,
  photoCullRecordKey,
} from "@/lib/photoCullStore";
import { clearViewerCache } from "@/lib/viewerCache";
import { photoCullStrings } from "@/strings/photo-cull";
import { photoCullCompareStrings } from "@/strings/photo-cull-compare";
import { notifyEngagementChanged, useEngagementEpoch } from "../actions/engagementSync";
import type { LibraryItemsPage } from "../lib/libraryBrowse";
import { type PhotoCullRatingApi, PhotoCullRatings } from "../lib/photoCull";
import { PhotoCullSession } from "./PhotoCullSession";
import { forgetPhotoCullFilter, PhotoCullView } from "./PhotoCullView";

vi.mock("@/lib/graphql", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/graphql")>()),
  fetchItemState: vi.fn(async () => ({ rating: 0 })),
  setRating: vi.fn(async (_target: unknown, rating: number) => ({ rating })),
}));

class TestStorage implements Storage {
  readonly data = new Map<string, string>();
  get length() {
    return this.data.size;
  }
  clear() {
    this.data.clear();
  }
  getItem(key: string) {
    return this.data.get(key) ?? null;
  }
  key(index: number) {
    return [...this.data.keys()][index] ?? null;
  }
  removeItem(key: string) {
    this.data.delete(key);
  }
  setItem(key: string, value: string) {
    this.data.set(key, value);
  }
}

const SCOPE: PhotoCullScope = {
  server: "https://home.example/",
  profileID: "p1",
  libraryID: "lib1",
  revealed: false,
};

function photo(id: string): SourceItem {
  return { id, kind: "media", title: `Photo ${id}`, mediaClass: "image" } as SourceItem;
}

const ITEMS = ["a", "b", "c", "d", "e", "f"].map(photo);

function wrap(children: ReactNode) {
  return <I18nProvider initialLocale="en">{children}</I18nProvider>;
}

let storage: TestStorage;
let api: PhotoCullRatingApi & { read: ReturnType<typeof vi.fn>; write: ReturnType<typeof vi.fn> };

function renderView(
  over: Partial<Parameters<typeof PhotoCullView>[0]> = {},
): ReturnType<typeof render> {
  return render(
    wrap(
      <PhotoCullView
        items={ITEMS}
        scope={SCOPE}
        ratingApi={api}
        engagementEpoch={0}
        onExit={() => {}}
        storage={storage}
        platform="MacIntel"
        {...over}
      />,
    ),
  );
}

function press(key: string, init: Partial<KeyboardEventInit> = {}) {
  const code =
    init.code ??
    (/^[0-9]$/.test(key) ? `Digit${key}` : /^[a-z]$/i.test(key) ? `Key${key.toUpperCase()}` : "");
  fireEvent.keyDown(window, { key, code, ...init });
}

function card(container: HTMLElement, id: string): HTMLElement {
  const element = container.querySelector<HTMLElement>(`[data-media-id="${id}"]`);
  if (!element) throw new Error(`no card ${id}`);
  return element;
}

function shownCards(container: HTMLElement): string[] {
  return [...container.querySelectorAll<HTMLElement>("[data-media-id]")].map(
    (element) => element.dataset.mediaId ?? "",
  );
}

/**
 * Waits for card `id`, then for the effects of the render that showed it. A session's photos load
 * outside act(), so React runs that render's effects, the view's key listener among them, in a
 * later scheduler task, and waitFor can return first on a loaded host: a key pressed then is lost
 * (CORE-4833, CORE-4940). An empty act() does not run them; React does before its next render, so
 * this renders `ui` again unchanged.
 */
async function cardsReady(view: ReturnType<typeof render>, ui: ReactNode, id: string) {
  await waitFor(() => expect(view.container.querySelector(`[data-media-id="${id}"]`)).toBeTruthy());
  view.rerender(ui);
}

function scaleOf(letter: string): number {
  return Number(screen.getByTestId(`photo-cull-transform-${letter}`).dataset.scale);
}

function openCompareOf(count: number) {
  for (let index = 0; index < count; index += 1) {
    press(" ", { code: "Space" });
    if (index < count - 1) press("ArrowRight");
  }
  const selected = document.querySelectorAll('[data-media-id][aria-pressed="true"]').length;
  expect(selected, "selected before compare").toBe(count);
  press("c");
}

/** An IntersectionObserver that reports a card in view only when a test scrolls to it. */
class FakeIntersectionObserver {
  static live = new Set<FakeIntersectionObserver>();
  readonly targets = new Set<Element>();
  constructor(readonly callback: IntersectionObserverCallback) {
    FakeIntersectionObserver.live.add(this);
  }
  observe(target: Element) {
    this.targets.add(target);
  }
  unobserve(target: Element) {
    this.targets.delete(target);
  }
  disconnect() {
    this.targets.clear();
    FakeIntersectionObserver.live.delete(this);
  }
  takeRecords() {
    return [];
  }
}

function scrollTo(element: Element) {
  act(() => {
    for (const observer of FakeIntersectionObserver.live) {
      if (!observer.targets.has(element)) continue;
      const entry = { isIntersecting: true, target: element } as IntersectionObserverEntry;
      observer.callback([entry], observer as unknown as IntersectionObserver);
    }
  });
}

function readsOf(id: string): number {
  return api.read.mock.calls.filter(([read]) => read === id).length;
}

const RATINGS: Record<string, number> = { b: 8 };
const readRatings = async (id: string) => RATINGS[id] ?? 0;

beforeEach(() => {
  storage = new TestStorage();
  api = {
    // Reads stay pending unless a test answers them, so no update lands outside act.
    read: vi.fn(() => new Promise<number>(() => {})),
    write: vi.fn(async (_id: string, rating: number) => rating),
  };
  vi.mocked(fetchItemState).mockReset();
  vi.mocked(fetchItemState).mockImplementation(async () => ({ rating: 0 }) as never);
  vi.mocked(setRating).mockReset();
  vi.mocked(setRating).mockImplementation(async (_target, rating) => ({ rating }) as never);
});

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  FakeIntersectionObserver.live.clear();
  clearPhotoCullDevice(null);
  forgetPhotoCullFilter();
});

describe("keyboard-culling", () => {
  it("flags and rates the focused photo, keeps flags in this browser and announces", async () => {
    const { container } = renderView();
    press("p");
    expect(card(container, "a").dataset.flag).toBe("pick");
    expect(storage.getItem(photoCullRecordKey(SCOPE.server, "p1", "lib1"))).toContain('"a":"pick"');
    press("4");
    await waitFor(() => expect(api.write).toHaveBeenCalledWith("a", 8));
    expect(screen.getByTestId("photo-cull-live").textContent).toBe("4 of 5 stars");
    press("ArrowRight");
    press("x");
    expect(card(container, "b").dataset.flag).toBe("reject");
    press("u", { repeat: true });
    expect(card(container, "b").dataset.flag).toBe("reject");
    press("u");
    expect(card(container, "b").dataset.flag).toBe("");
  });

  it("announces a refused rating and keeps the failure in the photo's name", async () => {
    api.write.mockImplementation(async () => {
      throw new Error("read-only Library");
    });
    const { container } = renderView();
    press("4");
    await waitFor(() =>
      expect(screen.getByTestId("photo-cull-live").textContent).toBe(
        "Photo a, Not flagged, Rating not loaded, Rating not saved",
      ),
    );
    expect(card(container, "a").getAttribute("aria-label")).toContain("Rating not saved");
  });

  it("toggles the focused photo's selection with Space", () => {
    const { container } = renderView();
    press(" ", { code: "Space" });
    expect(card(container, "a").getAttribute("aria-pressed")).toBe("true");
    press(" ", { code: "Space" });
    expect(card(container, "a").getAttribute("aria-pressed")).toBe("false");
  });

  it("lets Space press a toolbar button and selects only from a card", () => {
    const { container } = renderView();
    const shortcuts = screen.getByRole("button", { name: "Shortcuts" });
    expect(fireEvent.keyDown(shortcuts, { key: " ", code: "Space" })).toBe(true);
    expect(card(container, "a").getAttribute("aria-pressed")).toBe("false");
    expect(fireEvent.keyDown(card(container, "a"), { key: " ", code: "Space" })).toBe(false);
    expect(card(container, "a").getAttribute("aria-pressed")).toBe("true");
  });

  it("leaves keys typed into a field alone", () => {
    const { container } = renderView();
    const field = document.createElement("input");
    document.body.append(field);
    fireEvent.keyDown(field, { key: "p", code: "KeyP" });
    expect(card(container, "a").dataset.flag).toBe("");
    field.remove();
  });

  it("shows a flag another tab saved for this Library", () => {
    const { container } = renderView();
    const key = photoCullRecordKey(SCOPE.server, "p1", "lib1");
    storage.setItem(key, JSON.stringify({ v: 1, flags: { c: "pick" } }));
    act(() => {
      window.dispatchEvent(new StorageEvent("storage", { key }));
    });
    expect(card(container, "c").dataset.flag).toBe("pick");
  });

  it("says a Revealed session's flags are not kept and writes nothing", () => {
    const { container } = renderView({ scope: { ...SCOPE, revealed: true } });
    press("p");
    expect(card(container, "a").dataset.flag).toBe("pick");
    expect(storage.length).toBe(0);
    expect(screen.getByText(/restricted items are revealed are not kept/)).toBeTruthy();
  });

  it("uses the singular for one photo and one cleared flag", async () => {
    const { container } = renderView({ items: [photo("a")] });
    expect(screen.getByTestId("photo-cull-count").textContent).toBe("1 of 1 photo");
    act(() => card(container, "a").focus());
    press("p");
    fireEvent.click(screen.getByRole("button", { name: "Clear flags" }));
    const dialog = await screen.findByRole("alertdialog");
    fireEvent.click(within(dialog).getByRole("button", { name: "Clear flags" }));
    await waitFor(() =>
      expect(screen.getByTestId("photo-cull-live").textContent).toBe("Cleared 1 flag."),
    );
  });

  it.each(DECLARED_LOCALE_TAGS)(
    "gives every counted culling line a plural form in %s",
    (locale) => {
      const catalogs = (table: object) => (table as Record<string, Record<string, string>>)[locale];
      const catalog: Record<string, string> = {
        ...catalogs(photoCullStrings),
        ...catalogs(photoCullCompareStrings),
      };
      for (const key of [
        "photoCullStars",
        "photoCullCheckingRatings",
        "photoCullCount",
        "photoCullCompareAction",
        "photoCullCleared",
        "photoCullCompareOpened",
        "photoCullSettingsLibrary",
        "photoCullSettingsCleared",
      ]) {
        expect(catalog[key], key).toMatch(/\{(count|total), plural, one \{.*\} other \{.*\}\}/);
      }
    },
  );

  it("a Revealed view's reset clears its own flags and keeps the Profile's kept record", async () => {
    const key = photoCullRecordKey(SCOPE.server, "p1", "lib1");
    storage.setItem(key, JSON.stringify({ v: 1, flags: { c: "pick" } }));
    const { container } = renderView({ scope: { ...SCOPE, revealed: true } });
    press("p");
    press("ArrowRight");
    press("x");
    fireEvent.click(screen.getByRole("button", { name: "Clear flags" }));
    const dialog = await screen.findByRole("alertdialog");
    fireEvent.click(within(dialog).getByRole("button", { name: "Clear flags" }));
    await waitFor(() =>
      expect(screen.getByTestId("photo-cull-live").textContent).toBe("Cleared 2 flags."),
    );
    expect(card(container, "a").dataset.flag).toBe("");
    expect(storage.getItem(key)).toContain('"c":"pick"');
  });

  it("re-reads ratings when engagement changes", async () => {
    api.read.mockImplementation(readRatings);
    const view = renderView();
    await waitFor(() => expect(api.read).toHaveBeenCalledTimes(ITEMS.length));
    view.rerender(
      wrap(
        <PhotoCullView
          items={ITEMS}
          scope={SCOPE}
          ratingApi={api}
          engagementEpoch={1}
          onExit={() => {}}
          storage={storage}
          platform="MacIntel"
        />,
      ),
    );
    await waitFor(() => expect(api.read).toHaveBeenCalledTimes(ITEMS.length * 2));
  });

  it("reads the ratings of cards scrolled into view after compare closes", async () => {
    vi.stubGlobal("IntersectionObserver", FakeIntersectionObserver);
    const { container } = renderView();
    openCompareOf(2);
    press("Escape");
    await waitFor(() => expect(container.querySelector("figure[data-pane]")).toBeNull());
    expect(readsOf("e")).toBe(0);
    scrollTo(card(container, "e"));
    expect(readsOf("e")).toBe(1);
  });

  it("re-reads the compared photos' ratings when engagement changes in compare", () => {
    vi.stubGlobal("IntersectionObserver", FakeIntersectionObserver);
    const view = renderView();
    openCompareOf(2);
    expect(readsOf("a")).toBe(1);
    view.rerender(
      wrap(
        <PhotoCullView
          items={ITEMS}
          scope={SCOPE}
          ratingApi={api}
          engagementEpoch={1}
          onExit={() => {}}
          storage={storage}
          platform="MacIntel"
        />,
      ),
    );
    expect(readsOf("a")).toBe(2);
    expect(readsOf("b")).toBe(2);
  });

  it("asks for the panes' ratings once, not on every zoom", () => {
    vi.stubGlobal("IntersectionObserver", FakeIntersectionObserver);
    const want = vi.spyOn(PhotoCullRatings.prototype, "want");
    try {
      renderView();
      openCompareOf(2);
      const asked = want.mock.calls.length;
      press("+", { shiftKey: true });
      press("-");
      expect(scaleOf("A")).toBe(1);
      expect(want.mock.calls.length).toBe(asked);
    } finally {
      want.mockRestore();
    }
  });

  it("reads the ratings of cards another filter shows in the same number", () => {
    vi.stubGlobal("IntersectionObserver", FakeIntersectionObserver);
    const { container } = renderView();
    press("p");
    press("ArrowRight");
    press("x");
    fireEvent.click(screen.getByRole("button", { name: "Picks" }));
    expect(shownCards(container)).toEqual(["a"]);
    fireEvent.click(screen.getByRole("button", { name: "Rejects" }));
    expect(shownCards(container)).toEqual(["b"]);
    scrollTo(card(container, "b"));
    expect(readsOf("b")).toBe(1);
  });

  // main.tsx mounts under StrictMode, which replays effect cleanups once on mount; the ratings
  // reader must survive that replay rather than stay disposed and drop every read and write.
  it("reads, writes and re-reads ratings under StrictMode", async () => {
    api.read.mockImplementation(readRatings);
    const view = (epoch: number) => (
      <StrictMode>
        {wrap(
          <PhotoCullView
            items={ITEMS}
            scope={SCOPE}
            ratingApi={api}
            engagementEpoch={epoch}
            onExit={() => {}}
            storage={storage}
            platform="MacIntel"
          />,
        )}
      </StrictMode>
    );
    const { container, rerender } = render(view(0));
    await waitFor(() =>
      expect(card(container, "b").getAttribute("aria-label")).toContain("4 of 5 stars"),
    );
    expect(card(container, "a").getAttribute("aria-label")).toContain("0 of 5 stars");

    press("3");
    await waitFor(() => expect(api.write).toHaveBeenCalledWith("a", 6));
    await waitFor(() =>
      expect(card(container, "a").getAttribute("aria-label")).toContain("3 of 5 stars"),
    );

    RATINGS.b = 2;
    try {
      const before = api.read.mock.calls.length;
      rerender(view(1));
      await waitFor(() =>
        expect(card(container, "b").getAttribute("aria-label")).toContain("1 of 5 stars"),
      );
      expect(api.read.mock.calls.length).toBeGreaterThan(before);
    } finally {
      RATINGS.b = 8;
    }
  });

  it("drops cached ratings and re-reads them when the scope changes", async () => {
    api.read.mockImplementation(readRatings);
    const view = (scope: PhotoCullScope) => (
      <StrictMode>
        {wrap(
          <PhotoCullView
            items={ITEMS}
            scope={scope}
            ratingApi={api}
            engagementEpoch={0}
            onExit={() => {}}
            storage={storage}
            platform="MacIntel"
          />,
        )}
      </StrictMode>
    );
    const { container, rerender } = render(view(SCOPE));
    await waitFor(() =>
      expect(card(container, "b").getAttribute("aria-label")).toContain("4 of 5 stars"),
    );
    // The new scope's reads stay pending, so only a dropped cache shows "not loaded".
    api.read.mockImplementation(() => new Promise<number>(() => {}));
    const before = api.read.mock.calls.length;
    rerender(view({ ...SCOPE, profileID: "p2" }));
    expect(card(container, "b").getAttribute("aria-label")).toContain("Rating not loaded");
    await waitFor(() => expect(api.read.mock.calls.length).toBeGreaterThan(before));
  });
});

describe("instant-filter", () => {
  it("filters flags instantly and ratings once known", async () => {
    api.read.mockImplementation(readRatings);
    const { container } = renderView();
    press("p");
    press("ArrowRight");
    press("ArrowRight");
    press("x");
    const filters = screen.getByRole("group", { name: "Show" });
    fireEvent.click(within(filters).getByRole("button", { name: "Picks" }));
    expect(shownCards(container)).toEqual(["a"]);
    expect(screen.getByTestId("photo-cull-count").textContent).toBe("1 of 6 photos");
    fireEvent.click(within(filters).getByRole("button", { name: "Rejects" }));
    expect(shownCards(container)).toEqual(["c"]);
    fireEvent.click(within(filters).getByRole("button", { name: "Rated" }));
    await waitFor(() => expect(shownCards(container)).toEqual(["b"]));
    fireEvent.click(within(filters).getByRole("button", { name: "Unrated" }));
    expect(shownCards(container)).toEqual(["a", "c", "d", "e", "f"]);
  });

  it("answers the filter control first and renders the grid after it", () => {
    // Each commit's filter button state and card count: a deferred grid commits the pressed
    // Picks button while the previous cards still show, then the filtered grid.
    const commits: [boolean, number][] = [];
    const { container } = render(
      <Profiler
        id="cull"
        onRender={() => {
          const picks = document.querySelector('[role="group"] button[aria-pressed="true"]');
          commits.push([picks?.textContent === "Picks", shownCards(document.body).length]);
        }}
      >
        {wrap(
          <PhotoCullView
            items={ITEMS}
            scope={SCOPE}
            ratingApi={api}
            engagementEpoch={0}
            onExit={() => {}}
            storage={storage}
            platform="MacIntel"
          />,
        )}
      </Profiler>,
    );
    press("p");
    commits.length = 0;
    const filters = screen.getByRole("group", { name: "Show" });
    fireEvent.click(within(filters).getByRole("button", { name: "Picks" }));
    expect(commits).toContainEqual([true, ITEMS.length]);
    expect(commits.at(-1)).toEqual([true, 1]);
    expect(container.querySelector("ul")?.getAttribute("aria-busy")).toBeNull();
  });

  it("moves focus to the first shown card when the filter hides the focused one", () => {
    const { container } = renderView();
    press("p");
    press("ArrowRight");
    press("p");
    fireEvent.click(screen.getByRole("button", { name: "Picks" }));
    act(() => card(container, "a").focus());
    press("u");
    expect(shownCards(container)).toEqual(["b"]);
    expect(document.activeElement).toBe(card(container, "b"));
  });

  it("moves focus to the next shown card in order, or the previous one at the end", () => {
    const { container } = renderView();
    for (const id of ["a", "c", "e"]) {
      act(() => card(container, id).focus());
      press("p");
    }
    fireEvent.click(screen.getByRole("button", { name: "Picks" }));
    act(() => card(container, "c").focus());
    press("u");
    expect(shownCards(container)).toEqual(["a", "e"]);
    expect(document.activeElement).toBe(card(container, "e"));
    press("u");
    expect(shownCards(container)).toEqual(["a"]);
    expect(document.activeElement).toBe(card(container, "a"));
  });

  it("leaves focus on another control when the filter hides the focused card", () => {
    const { container } = renderView();
    press("p");
    press("ArrowRight");
    press("p");
    fireEvent.click(screen.getByRole("button", { name: "Picks" }));
    act(() => card(container, "a").focus());
    const shortcuts = screen.getByRole("button", { name: "Shortcuts" });
    act(() => shortcuts.focus());
    press("u");
    expect(shownCards(container)).toEqual(["b"]);
    expect(document.activeElement).toBe(shortcuts);
  });

  it("reports progress instead of a false empty while ratings load", () => {
    const { container } = renderView();
    fireEvent.click(screen.getByRole("button", { name: "Unrated" }));
    expect(shownCards(container)).toEqual([]);
    expect(screen.getByTestId("photo-cull-count").textContent).toBe("Checking ratings: 0 of 6");
  });

  it("stops checking once only failed reads are left and retries just those", async () => {
    api.read.mockImplementation(async (id: string) => {
      if (id === "c") throw new Error("offline");
      return id === "b" ? 8 : 0;
    });
    const { container } = renderView();
    fireEvent.click(screen.getByRole("button", { name: "Unrated" }));
    const alert = await screen.findByText(/Some ratings could not be checked/);
    expect(alert.closest('[role="alert"]')).toBeTruthy();
    expect(shownCards(container)).toEqual(["a", "d", "e", "f"]);
    expect(screen.getByTestId("photo-cull-count").textContent).toBe("4 of 6 photos");
    const before = api.read.mock.calls.length;
    api.read.mockImplementation(async () => 0);
    fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    await waitFor(() => expect(shownCards(container)).toEqual(["a", "c", "d", "e", "f"]));
    expect(api.read.mock.calls.slice(before).map(([id]) => id)).toEqual(["c"]);
    expect(screen.queryByText(/Some ratings could not be checked/)).toBeNull();
  });

  it("reports a failed re-read of a rating already shown and retries it", async () => {
    api.read.mockImplementation(async (id: string) => (id === "b" ? 8 : 0));
    const view = renderView();
    fireEvent.click(screen.getByRole("button", { name: "Unrated" }));
    await waitFor(() => expect(shownCards(view.container)).toEqual(["a", "c", "d", "e", "f"]));
    api.read.mockImplementation(async (id: string) => {
      if (id === "c") throw new Error("offline");
      return id === "b" ? 8 : 0;
    });
    view.rerender(
      wrap(
        <PhotoCullView
          items={ITEMS}
          scope={SCOPE}
          ratingApi={api}
          engagementEpoch={1}
          onExit={() => {}}
          storage={storage}
          platform="MacIntel"
        />,
      ),
    );
    await screen.findByText(/Some ratings could not be checked/);
    const before = api.read.mock.calls.length;
    api.read.mockImplementation(async () => 0);
    fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    await waitFor(() => expect(screen.queryByText(/Some ratings could not be checked/)).toBeNull());
    expect(api.read.mock.calls.slice(before).map(([id]) => id)).toEqual(["c"]);
  });

  it("keeps the filter within a scope and forgets it when the viewer cache clears", () => {
    const first = renderView();
    fireEvent.click(screen.getByRole("button", { name: "Picks" }));
    first.unmount();
    // Same scope remounted: still Picks.
    const again = renderView();
    expect(screen.getByRole("button", { name: "Picks" }).getAttribute("aria-pressed")).toBe("true");
    again.unmount();
    clearViewerCache();
    renderView();
    expect(screen.getByRole("button", { name: "All" }).getAttribute("aria-pressed")).toBe("true");
  });
});

describe("cheat-sheet", () => {
  it("lists the grid shortcuts, closes with Escape and returns focus", async () => {
    renderView();
    const opener = screen.getByRole("button", { name: "Shortcuts" });
    opener.focus();
    press("?", { shiftKey: true });
    const sheet = await screen.findByTestId("photo-cull-sheet");
    expect(sheet.textContent).toContain("Select or deselect for compare");
    expect(sheet.textContent).not.toContain("Lock or unlock zoom and position");
    fireEvent.keyDown(document.activeElement ?? document.body, { key: "Escape", code: "Escape" });
    await waitFor(() => expect(screen.queryByTestId("photo-cull-sheet")).toBeNull());
    await waitFor(() => expect(document.activeElement).toBe(opener));
  });

  it("names Space, Shift and Escape in the reader's language", async () => {
    render(
      <I18nProvider initialLocale="fr">
        <PhotoCullView
          items={ITEMS}
          scope={SCOPE}
          ratingApi={api}
          engagementEpoch={0}
          onExit={() => {}}
          storage={storage}
          platform="MacIntel"
        />
      </I18nProvider>,
    );
    press("?", { shiftKey: true });
    const sheet = await screen.findByTestId("photo-cull-sheet");
    const caps = [...sheet.querySelectorAll("kbd")].map((kbd) => kbd.textContent);
    expect(caps).toEqual(expect.arrayContaining(["Espace", "Maj", "Échap"]));
    expect(caps).not.toContain("Space");
    expect(caps).not.toContain("Esc");
  });

  it("lists compare shortcuts with the platform's modifier name", async () => {
    renderView();
    openCompareOf(2);
    press("?", { shiftKey: true });
    const sheet = await screen.findByTestId("photo-cull-sheet");
    expect(sheet.textContent).toContain("Hold Option to show photo A in a pane");
    expect(sheet.textContent).not.toContain("Select or deselect for compare");
  });
});

describe("synced-compare", () => {
  it("opens two to four selected photos side by side and returns to the grid", async () => {
    const { container } = renderView();
    openCompareOf(3);
    const panes = container.querySelectorAll("figure[data-pane]");
    expect([...panes].map((pane) => pane.getAttribute("data-shown"))).toEqual(["a", "b", "c"]);
    // The selected card that had focus is gone; pane A's button takes it.
    expect(document.activeElement).toBe(panes[0].querySelector("button"));
    press("Escape");
    await waitFor(() => expect(container.querySelector("figure[data-pane]")).toBeNull());
    expect(shownCards(container)).toHaveLength(6);
  });

  it("refuses five photos and says the limit is four", () => {
    const { container } = renderView();
    openCompareOf(5);
    expect(container.querySelector("figure[data-pane]")).toBeNull();
    expect(screen.getByText(/at most four photos/)).toBeTruthy();
  });

  it("drops the limit notice once the selection is back within four", () => {
    const { container } = renderView();
    openCompareOf(5);
    expect(screen.getByText(/at most four photos/)).toBeTruthy();
    press(" ", { code: "Space" });
    expect(container.querySelectorAll('[data-media-id][aria-pressed="true"]')).toHaveLength(4);
    expect(screen.queryByText(/at most four photos/)).toBeNull();
  });

  it("flags the focused pane's photo from compare", () => {
    renderView();
    openCompareOf(2);
    press("ArrowRight");
    press("p");
    press("Escape");
    expect(storage.getItem(photoCullRecordKey(SCOPE.server, "p1", "lib1"))).toContain('"b":"pick"');
  });
});

describe("compare rating status", () => {
  it("names a refused rating in the pane's status", async () => {
    api.write.mockImplementation(async () => {
      throw new Error("read-only Library");
    });
    const { container } = renderView();
    openCompareOf(2);
    press("3");
    const paneA = () =>
      container.querySelector('figure[data-pane="A"] button[aria-label]') as HTMLElement;
    await waitFor(() => expect(paneA().getAttribute("aria-label")).toContain("Rating not saved"));
    expect(screen.getByTestId("photo-cull-live").textContent).toContain("Rating not saved");
  });
});

describe("lock-zoom-position", () => {
  it("zooms every pane while locked and only the focused pane once unlocked", () => {
    renderView();
    openCompareOf(2);
    press("+", { shiftKey: true });
    expect(scaleOf("A")).toBe(1.5);
    expect(scaleOf("B")).toBe(1.5);
    press("l");
    expect(
      screen.getByRole("button", { name: "Lock zoom and position" }).getAttribute("aria-pressed"),
    ).toBe("false");
    press("+", { shiftKey: true });
    expect(scaleOf("A")).toBeCloseTo(2.25);
    expect(scaleOf("B")).toBe(1.5);
    press("l");
    expect(scaleOf("B")).toBeCloseTo(2.25);
    expect(screen.getByTestId("photo-cull-zoom").textContent).toBe("Zoom 2.3×");
  });

  it("fades a pane's image in over its dominant colour once it loads", async () => {
    const items = ITEMS.map((item) =>
      item.id === "a" ? ({ ...item, artwork: { dominantColor: "#123456" } } as SourceItem) : item,
    );
    renderView({ items, imageURL: async (id) => `/full-${id}.jpg` });
    openCompareOf(2);
    const transform = screen.getByTestId("photo-cull-transform-A");
    expect(transform.style.backgroundColor).toBe("rgb(18, 52, 86)");
    const img = await waitFor(() => {
      const found = transform.querySelector("img");
      if (!found) throw new Error("no image yet");
      return found;
    });
    expect(img.dataset.loaded).toBeUndefined();
    fireEvent.load(img);
    expect(img.dataset.loaded).toBe("true");
  });

  it("keeps every zoom step when wheel events arrive before a render", async () => {
    renderView();
    openCompareOf(2);
    const transform = screen.getByTestId("photo-cull-transform-A");
    const pane = transform.parentElement as HTMLElement;
    vi.spyOn(pane, "getBoundingClientRect").mockReturnValue(
      DOMRect.fromRect({ x: 0, y: 0, width: 300, height: 200 }),
    );
    // Dispatched outside act, so React has not rendered between the two.
    const wheel = () =>
      new WheelEvent("wheel", { deltaY: -100, clientX: 150, clientY: 100, cancelable: true });
    pane.dispatchEvent(wheel());
    pane.dispatchEvent(wheel());
    await act(async () => {});
    expect(Number(transform.dataset.scale)).toBeCloseTo(1.15 * 1.15);
  });

  it("zooms at the pointer's place on a portrait photo, not the pane's", async () => {
    renderView({ imageURL: async () => "/full.jpg" });
    openCompareOf(2);
    const transform = screen.getByTestId("photo-cull-transform-A");
    const img = await waitFor(() => {
      const found = transform.querySelector("img");
      if (!found) throw new Error("no image yet");
      return found;
    });
    Object.defineProperty(img, "naturalWidth", { value: 1000 });
    Object.defineProperty(img, "naturalHeight", { value: 2000 });
    fireEvent.load(img);
    const pane = transform.parentElement as HTMLElement;
    vi.spyOn(pane, "getBoundingClientRect").mockReturnValue(
      DOMRect.fromRect({ x: 0, y: 0, width: 400, height: 300 }),
    );
    // The 1:2 photo fits 150 wide, centred: x 275 is its right edge, which must stay put.
    fireEvent.wheel(pane, { deltaY: -100, clientX: 275, clientY: 150 });
    expect(Number(transform.dataset.scale)).toBeCloseTo(1.15);
    expect(Number(transform.dataset.cx)).toBeCloseTo(1 - 0.5 / 1.15);
  });
});

describe("ab-loupe", () => {
  it("shows photo A in pane B while Option is held and restores it on release", () => {
    const { container } = renderView();
    openCompareOf(2);
    press("ArrowRight");
    const paneB = () =>
      container.querySelector('figure[data-pane="B"]')?.getAttribute("data-shown");
    fireEvent.keyDown(window, { key: "Alt", code: "AltLeft", altKey: true });
    expect(paneB()).toBe("a");
    fireEvent.keyDown(window, { key: "p", code: "KeyP", altKey: true });
    expect(storage.length).toBe(0);
    fireEvent.keyUp(window, { key: "Alt", code: "AltLeft" });
    expect(paneB()).toBe("b");
  });

  it("uses the focused B pane when the pointer rests on pane A", () => {
    const { container } = renderView();
    openCompareOf(2);
    press("ArrowRight");
    const figure = (letter: string) =>
      container.querySelector(`figure[data-pane="${letter}"]`) as HTMLElement;
    fireEvent.pointerEnter(figure("A"));
    fireEvent.keyDown(window, { key: "Alt", code: "AltLeft", altKey: true });
    expect(figure("B").getAttribute("data-shown")).toBe("a");
    fireEvent.keyUp(window, { key: "Alt", code: "AltLeft" });
    expect(figure("B").getAttribute("data-shown")).toBe("b");
  });

  it("keeps pane B's framing when the pointer zooms or drags during the loupe", () => {
    renderView();
    openCompareOf(2);
    press("ArrowRight");
    const transform = screen.getByTestId("photo-cull-transform-B");
    const pane = transform.parentElement as HTMLElement;
    vi.spyOn(pane, "getBoundingClientRect").mockReturnValue(
      DOMRect.fromRect({ x: 0, y: 0, width: 400, height: 300 }),
    );
    fireEvent.keyDown(window, { key: "Alt", code: "AltLeft", altKey: true });
    fireEvent.wheel(pane, { deltaY: -100, clientX: 200, clientY: 150 });
    fireEvent.pointerDown(pane, { clientX: 200, clientY: 150, pointerId: 1 });
    fireEvent.pointerMove(pane, { clientX: 100, clientY: 150, pointerId: 1 });
    fireEvent.pointerUp(pane, { pointerId: 1 });
    fireEvent.click(screen.getByRole("button", { name: "Zoom in" }));
    fireEvent.keyUp(window, { key: "Alt", code: "AltLeft" });
    expect(scaleOf("B")).toBe(1);
    expect(Number(transform.dataset.cx)).toBe(0.5);
  });

  it("ends when the window loses focus without a key release", () => {
    const { container } = renderView();
    openCompareOf(2);
    press("ArrowRight");
    fireEvent.keyDown(window, { key: "Alt", code: "AltLeft", altKey: true });
    expect(container.querySelector('figure[data-pane="B"]')?.getAttribute("data-shown")).toBe("a");
    act(() => {
      window.dispatchEvent(new Event("blur"));
    });
    expect(container.querySelector('figure[data-pane="B"]')?.getAttribute("data-shown")).toBe("b");
  });

  it("ends when the page is hidden", () => {
    const { container } = renderView();
    openCompareOf(2);
    press("ArrowRight");
    fireEvent.keyDown(window, { key: "Alt", code: "AltLeft", altKey: true });
    expect(container.querySelector('figure[data-pane="B"]')?.getAttribute("data-shown")).toBe("a");
    const visibility = vi.spyOn(document, "visibilityState", "get").mockReturnValue("hidden");
    act(() => {
      document.dispatchEvent(new Event("visibilitychange"));
    });
    visibility.mockRestore();
    expect(container.querySelector('figure[data-pane="B"]')?.getAttribute("data-shown")).toBe("b");
  });

  it("Escape ends the loupe and keeps compare open with the transform unchanged", () => {
    const { container } = renderView();
    openCompareOf(2);
    press("ArrowRight");
    press("+");
    const scale = scaleOf("B");
    fireEvent.keyDown(window, { key: "Alt", code: "AltLeft", altKey: true });
    fireEvent.keyDown(window, { key: "Escape", code: "Escape", altKey: true });
    expect(container.querySelector('figure[data-pane="B"]')?.getAttribute("data-shown")).toBe("b");
    expect(scaleOf("B")).toBe(scale);
    expect(storage.length).toBe(0);
  });

  it("ends on Alt release in a text field, a dialog or with the shortcut sheet open", async () => {
    const { container } = renderView();
    openCompareOf(2);
    press("ArrowRight");
    const paneB = () =>
      container.querySelector('figure[data-pane="B"]')?.getAttribute("data-shown");
    const holdAlt = () => {
      fireEvent.keyDown(window, { key: "Alt", code: "AltLeft", altKey: true });
      expect(paneB()).toBe("a");
    };
    // The Library search field, clicked while Alt is held.
    const field = document.body.appendChild(document.createElement("input"));
    const dialog = document.body.appendChild(document.createElement("div"));
    dialog.setAttribute("role", "dialog");
    const inDialog = dialog.appendChild(document.createElement("button"));
    try {
      holdAlt();
      fireEvent.keyUp(field, { key: "Alt", code: "AltLeft" });
      expect(paneB()).toBe("b");
      holdAlt();
      fireEvent.keyUp(inDialog, { key: "Alt", code: "AltLeft" });
      expect(paneB()).toBe("b");
    } finally {
      field.remove();
      dialog.remove();
    }
    holdAlt();
    fireEvent.click(screen.getByRole("button", { name: "Shortcuts" }));
    await screen.findByTestId("photo-cull-sheet");
    fireEvent.keyUp(window, { key: "Alt", code: "AltLeft" });
    expect(paneB()).toBe("b");
  });

  it("does nothing over pane A", () => {
    const { container } = renderView();
    openCompareOf(2);
    fireEvent.keyDown(window, { key: "Alt", code: "AltLeft", altKey: true });
    expect(container.querySelector('[data-cull-context="compare"]')).toBeTruthy();
  });
});

describe("photo cull session", () => {
  function page(items: SourceItem[], total = items.length): LibraryItemsPage {
    return { total, items } as unknown as LibraryItemsPage;
  }

  it("says culling is capped when a mixed gallery has items past the read bound", async () => {
    const video = (id: string) => ({ ...photo(id), mediaClass: "video" }) as SourceItem;
    const loadPage = vi.fn(async (request: { offset?: number; limit?: number }) => {
      const offset = request.offset ?? 0;
      const items = Array.from({ length: request.limit ?? 100 }, (_, index) =>
        index ? video(`v${offset + index}`) : photo(`p${offset}`),
      );
      return page(items, 5_000);
    });
    render(
      wrap(
        <PhotoCullSession
          libraryID="lib1"
          request={{ state: {} as never }}
          profileID="p1"
          revealed={false}
          engagementEpoch={0}
          onExit={() => {}}
          loadPage={loadPage as never}
        />,
      ),
    );
    await waitFor(() => expect(screen.getByText(/Culling covers the first/)).toBeTruthy());
    // Eleven pages of one photo and 99 videos each: 11 photos, far under the photo cap.
    expect(document.querySelectorAll("[data-media-id]")).toHaveLength(11);
  });

  it("drops a load that finishes after an identity switch", async () => {
    const resolvers: ((value: LibraryItemsPage) => void)[] = [];
    const signals: AbortSignal[] = [];
    const loadPage = vi.fn(
      (_request: unknown, signal?: AbortSignal) =>
        new Promise<LibraryItemsPage>((resolve) => {
          if (signal) signals.push(signal);
          resolvers.push(resolve);
        }),
    );
    const session = (identity: string) =>
      wrap(
        <PhotoCullSession
          key={identity}
          libraryID="lib1"
          request={{ state: {} as never }}
          profileID={identity}
          revealed={false}
          engagementEpoch={0}
          onExit={() => {}}
          loadPage={loadPage as never}
        />,
      );
    const view = render(session("p1"));
    view.rerender(session("p2"));
    expect(signals[0].aborted).toBe(true);
    await act(async () => {
      resolvers[0](page([photo("secret")]));
    });
    expect(screen.queryByText(/Photo secret/)).toBeNull();
    expect(await screen.findByText("Loading photos…")).toBeTruthy();
    await act(async () => {
      resolvers[1](page([photo("mine")]));
    });
    expect(view.container.querySelector('[data-media-id="mine"]')).toBeTruthy();
    expect(view.container.querySelector('[data-media-id="secret"]')).toBeNull();
  });

  function plainSession(loadPage: unknown, membershipEpoch = 0) {
    return wrap(
      <PhotoCullSession
        libraryID="lib1"
        request={{ state: {} as never }}
        profileID="p1"
        revealed={false}
        engagementEpoch={0}
        membershipEpoch={membershipEpoch}
        onExit={() => {}}
        loadPage={loadPage as never}
      />,
    );
  }

  it("holds the loading line back for a fast load", async () => {
    let resolve: (value: LibraryItemsPage) => void = () => {};
    const loadPage = vi.fn(() => new Promise<LibraryItemsPage>((done) => (resolve = done)));
    render(plainSession(loadPage));
    expect(screen.getByRole("status").getAttribute("aria-busy")).toBe("true");
    expect(screen.queryByText("Loading photos…")).toBeNull();
    expect(await screen.findByText("Loading photos…")).toBeTruthy();
    await act(async () => resolve(page([photo("a")])));
    expect(screen.queryByText("Loading photos…")).toBeNull();
  });

  it("offers a retry when the first load fails", async () => {
    const loadPage = vi
      .fn()
      .mockRejectedValueOnce(new Error("offline"))
      .mockResolvedValue(page([photo("a")]));
    const view = render(plainSession(loadPage));
    const alert = await screen.findByRole("alert");
    expect(alert.closest('[data-slot="state-view"]')).toBeTruthy();
    expect(alert.textContent).toContain("Photos could not be loaded for culling.");
    fireEvent.click(within(alert).getByRole("button", { name: "Retry" }));
    await waitFor(() => expect(view.container.querySelector('[data-media-id="a"]')).toBeTruthy());
  });

  it("keeps its photos and culling state when a reload fails, and retries in place", async () => {
    const loadPage = vi.fn(async () => page(["a", "b"].map(photo)));
    const view = render(plainSession(loadPage));
    await cardsReady(view, plainSession(loadPage), "b");
    press(" ", { code: "Space" });
    loadPage.mockRejectedValueOnce(new Error("offline"));
    view.rerender(plainSession(loadPage, 1));
    expect(
      await screen.findByText("The photo list could not be refreshed, so it may be out of date."),
    ).toBeTruthy();
    expect(shownCards(view.container)).toEqual(["a", "b"]);
    expect(card(view.container, "a").getAttribute("aria-pressed")).toBe("true");
    loadPage.mockResolvedValue(page([photo("a")]));
    fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    await waitFor(() => expect(shownCards(view.container)).toEqual(["a"]));
    expect(screen.queryByText(/could not be refreshed/)).toBeNull();
    expect(card(view.container, "a").getAttribute("aria-pressed")).toBe("true");
  });

  it("reloads its photos when the gallery's membership changes, keeping what still applies", async () => {
    let shown = ["a", "b", "c"];
    const loadPage = vi.fn(async () => page(shown.map(photo)));
    const session = (membershipEpoch: number) =>
      wrap(
        <PhotoCullSession
          libraryID="lib1"
          request={{ state: {} as never }}
          profileID="p1"
          revealed={false}
          engagementEpoch={0}
          membershipEpoch={membershipEpoch}
          onExit={() => {}}
          loadPage={loadPage as never}
        />,
      );
    const view = render(session(0));
    await cardsReady(view, session(0), "b");
    // Select a and b, then the gallery drops b (a rating or Hide watched change).
    press(" ", { code: "Space" });
    press("ArrowRight");
    press(" ", { code: "Space" });
    expect(document.querySelectorAll('[data-media-id][aria-pressed="true"]').length).toBe(2);
    shown = ["a", "c"];
    view.rerender(session(1));
    await waitFor(() => expect(view.container.querySelector('[data-media-id="b"]')).toBeNull());
    expect(loadPage).toHaveBeenCalledTimes(2);
    expect(view.container.querySelector('[data-media-id="c"]')).toBeTruthy();
    const selected = [...document.querySelectorAll('[data-media-id][aria-pressed="true"]')];
    expect(selected.map((card) => card.getAttribute("data-media-id"))).toEqual(["a"]);
  });

  it("reloads in place on a new gallery query, keeping the selection still in the set", async () => {
    let shown = ["a", "b", "c"];
    const loadPage = vi.fn(async () => page(shown.map(photo)));
    const session = (queryKey: string) =>
      wrap(
        <PhotoCullSession
          libraryID="lib1"
          request={{ state: {} as never }}
          queryKey={queryKey}
          profileID="p1"
          revealed={false}
          engagementEpoch={0}
          onExit={() => {}}
          loadPage={loadPage as never}
        />,
      );
    const view = render(session("q="));
    await cardsReady(view, session("q="), "b");
    press(" ", { code: "Space" });
    press("ArrowRight");
    press(" ", { code: "Space" });
    shown = ["a", "c"];
    view.rerender(session("q=dune"));
    await waitFor(() => expect(view.container.querySelector('[data-media-id="b"]')).toBeNull());
    expect(loadPage).toHaveBeenCalledTimes(2);
    const selected = [...document.querySelectorAll('[data-media-id][aria-pressed="true"]')];
    expect(selected.map((card) => card.getAttribute("data-media-id"))).toEqual(["a"]);
  });

  it("closes a compare whose photo left the gallery", async () => {
    let shown = ["a", "b", "c"];
    const loadPage = vi.fn(async () => page(shown.map(photo)));
    const session = (membershipEpoch: number) =>
      wrap(
        <PhotoCullSession
          libraryID="lib1"
          request={{ state: {} as never }}
          profileID="p1"
          revealed={false}
          engagementEpoch={0}
          membershipEpoch={membershipEpoch}
          onExit={() => {}}
          loadPage={loadPage as never}
        />,
      );
    const view = render(session(0));
    await cardsReady(view, session(0), "b");
    openCompareOf(2);
    expect(view.container.querySelector('[data-cull-context="compare"]')).toBeTruthy();
    shown = ["a", "c"];
    view.rerender(session(1));
    await waitFor(() =>
      expect(view.container.querySelector('[data-cull-context="grid"]')).toBeTruthy(),
    );
    expect(view.container.querySelector('[data-media-id="b"]')).toBeNull();
  });

  /**
   * A gallery that follows engagement, as LibraryBrowsePage does under a rating sort or filter:
   * every engagement change reloads its pages and moves the session's membership epoch.
   */
  function FollowingGallery({ loadPage }: { loadPage: unknown }) {
    const epoch = useEngagementEpoch();
    const seen = useRef(epoch);
    const [tick, setTick] = useState(0);
    const [engagementOnly, setEngagementOnly] = useState(false);
    useEffect(() => {
      if (seen.current === epoch) return;
      seen.current = epoch;
      setTick((n) => n + 1);
      setEngagementOnly(true);
    }, [epoch]);
    return (
      <PhotoCullSession
        libraryID="lib1"
        request={{ state: {} as never }}
        profileID="p1"
        revealed={false}
        engagementEpoch={epoch}
        membershipEpoch={tick}
        membershipEngagementOnly={engagementOnly}
        onExit={() => {}}
        loadPage={loadPage as never}
      />
    );
  }

  /** Server-side ratings; setRating stores one and, like the server, emits engagement-changed. */
  function serveRatings(stored: Record<string, number>) {
    const read = vi.mocked(fetchItemState);
    read.mockImplementation(
      async (target) => ({ rating: stored[(target as { mediaID: string }).mediaID] ?? 0 }) as never,
    );
    vi.mocked(setRating).mockImplementation(async (target, rating) => {
      stored[(target as { mediaID: string }).mediaID] = rating;
      // The server appends the invalidation before it answers, so the echo can beat the reply.
      notifyEngagementChanged();
      return { rating } as never;
    });
    return read;
  }

  it("keeps its ratings and photos when its own rating write echoes back", async () => {
    const read = serveRatings({});
    const loadPage = vi.fn(async () => page(["a", "b", "c"].map(photo)));
    const view = render(wrap(<FollowingGallery loadPage={loadPage} />));
    await waitFor(() => expect(read).toHaveBeenCalledTimes(3));
    await waitFor(() =>
      expect(card(view.container, "a").getAttribute("aria-label")).toContain("0 of 5 stars"),
    );
    fireEvent.click(screen.getByRole("button", { name: "Unrated" }));
    expect(shownCards(view.container)).toEqual(["a", "b", "c"]);
    // A refetch would now leave the photos unknown and the Unrated list partial.
    read.mockImplementation(() => new Promise(() => {}));
    act(() => card(view.container, "a").focus());
    press("3");
    await waitFor(() => expect(setRating).toHaveBeenCalledTimes(1));
    await act(async () => {});
    expect(shownCards(view.container)).toEqual(["b", "c"]);
    expect(screen.getByTestId("photo-cull-count").textContent).toBe("2 of 3 photos");
    expect(read).toHaveBeenCalledTimes(3);
    expect(loadPage).toHaveBeenCalledTimes(1);
  });

  it("re-reads ratings and reloads photos when another session changes them", async () => {
    const stored: Record<string, number> = {};
    const read = serveRatings(stored);
    const loadPage = vi.fn(async () => page(["a", "b", "c"].map(photo)));
    const view = render(wrap(<FollowingGallery loadPage={loadPage} />));
    await waitFor(() => expect(read).toHaveBeenCalledTimes(3));
    await waitFor(() =>
      expect(card(view.container, "a").getAttribute("aria-label")).toContain("0 of 5 stars"),
    );
    fireEvent.click(screen.getByRole("button", { name: "Unrated" }));
    // Another device rates b; the re-reads stay pending until the test answers them.
    const answers: (() => void)[] = [];
    read.mockImplementation(
      (target) =>
        new Promise((resolve) => {
          const id = (target as { mediaID: string }).mediaID;
          answers.push(() => resolve({ rating: stored[id] ?? 0 } as never));
        }),
    );
    stored.b = 6;
    act(() => notifyEngagementChanged());
    await waitFor(() => expect(loadPage).toHaveBeenCalledTimes(2));
    // While the re-reads are out, the list keeps what it showed instead of emptying.
    expect(shownCards(view.container)).toEqual(["a", "b", "c"]);
    expect(screen.getByTestId("photo-cull-count").textContent).toBe("3 of 3 photos");
    await waitFor(() => expect(read).toHaveBeenCalledTimes(6));
    await act(async () => {
      for (const answer of answers) answer();
    });
    expect(shownCards(view.container)).toEqual(["a", "c"]);
  });

  it("excludes blocked photos from the culling set", async () => {
    const loadPage = vi.fn(async () =>
      page([photo("ok"), { ...photo("blocked"), locked: true } as SourceItem]),
    );
    const view = render(
      wrap(
        <PhotoCullSession
          libraryID="lib1"
          request={{ state: {} as never }}
          profileID="p1"
          revealed={false}
          engagementEpoch={0}
          onExit={() => {}}
          loadPage={loadPage as never}
        />,
      ),
    );
    await waitFor(() => expect(view.container.querySelector('[data-media-id="ok"]')).toBeTruthy());
    expect(view.container.querySelector('[data-media-id="blocked"]')).toBeNull();
  });
});
