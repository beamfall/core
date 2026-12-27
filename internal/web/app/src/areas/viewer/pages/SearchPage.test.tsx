import { type ReactNode, Suspense, use } from "react";
import "@testing-library/jest-dom/vitest";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter, useLocation, useNavigate } from "react-router";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { fetchClientPrefs, fetchSemanticCapability, searchResult } from "@/lib/graphql";
import type { HomeMediaView } from "@/lib/graphql/types";
import { I18nProvider } from "@/lib/i18n";
import { notifyEngagementChanged } from "../actions/engagementSync";
import { SearchPage } from "./SearchPage";

vi.mock("@/components/chrome/AppShell", () => ({
  AppShell: ({ children }: { children: ReactNode }) => <>{children}</>,
}));
vi.mock("../components/ViewerActions", () => ({ ViewerActions: () => null }));
vi.mock("../components/MediaItemCard", () => ({
  MediaItemCard: ({ item, queue }: { item: { title: string }; queue?: { id: string }[] }) => (
    <li data-queue={queue?.map((entry) => entry.id).join(",")}>{item.title}</li>
  ),
}));

vi.mock("@/lib/graphql", () => ({
  searchResult: vi.fn(),
  fetchSemanticCapability: vi.fn(),
  fetchClientPrefs: vi.fn(),
}));
let mediaView: HomeMediaView = "all";
vi.mock("@/lib/session", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/session")>()),
  useHomeMediaView: () => mediaView,
}));

// Radix Select drives pointer-capture / scrollIntoView APIs that jsdom does not
// implement; stub them so the Select can be opened in tests (standard workaround).
beforeEach(() => {
  mediaView = "all";
  if (!Element.prototype.hasPointerCapture) {
    Element.prototype.hasPointerCapture = () => false;
  }
  if (!Element.prototype.setPointerCapture) {
    Element.prototype.setPointerCapture = () => {};
  }
  if (!Element.prototype.releasePointerCapture) {
    Element.prototype.releasePointerCapture = () => {};
  }
  if (!Element.prototype.scrollIntoView) {
    Element.prototype.scrollIntoView = () => {};
  }
  vi.mocked(searchResult).mockReset();
  vi.mocked(fetchSemanticCapability).mockReset();
  vi.mocked(fetchClientPrefs).mockReset();
  vi.mocked(fetchSemanticCapability).mockResolvedValue([]);
  vi.mocked(fetchClientPrefs).mockResolvedValue([]);
  vi.mocked(searchResult).mockResolvedValue({
    mode: "keyword",
    items: [{ id: "m1", kind: "media", title: "Hit", mode: "keyword", score: 0 }],
    restrictedResultsPresent: false,
  });
});

function renderPage(entry = "/search") {
  return render(
    <I18nProvider>
      <MemoryRouter initialEntries={[entry]}>
        <SearchPage />
      </MemoryRouter>
    </I18nProvider>,
  );
}

// feature:web-browse-search-nav (ADR-0083: search, paging and in-flight states)
describe("SearchPage mode exposure", () => {
  it("hides the mode toggle when only keyword is available", async () => {
    renderPage();
    await waitFor(() => expect(fetchSemanticCapability).toHaveBeenCalled());
    expect(screen.queryByLabelText("Search by")).toBeNull();
  });

  it("shows the semantic option when the plugin is active", async () => {
    vi.mocked(fetchSemanticCapability).mockResolvedValue([
      { libraryID: "l1", pluginActive: true, state: "ready" },
    ]);
    renderPage();
    expect(await screen.findByLabelText("Search by")).toBeInTheDocument();
  });

  it("searches as the user types and renders results with a count", async () => {
    const user = userEvent.setup();
    renderPage();
    expect(screen.queryByRole("heading", { name: "Search results" })).toBeNull();
    await user.type(screen.getByLabelText("Search"), "hello");
    expect(await screen.findByText("Hit")).toBeInTheDocument();
    expect(searchResult).toHaveBeenLastCalledWith("hello", "keyword", expect.any(AbortSignal));
    expect(screen.getByRole("heading", { name: "Search results" })).toBeInTheDocument();
    expect(screen.getByRole("status")).toHaveTextContent("1 result for “hello”");
  });

  it("keeps every letter while the route is pending and leaves search in one Back", async () => {
    const user = userEvent.setup();
    // Hold URL changes open while more keystrokes reach the same input.
    const pending = vi.fn();
    let release = () => {};
    let slow = true;
    const ready = new Promise<void>((resolve) => {
      release = resolve;
    });
    function SlowRoute() {
      const { pathname, search } = useLocation();
      const navigate = useNavigate();
      const query = new URLSearchParams(search).get("q");
      if (slow && query && query !== "me") {
        pending(query);
        use(ready);
      }
      return (
        <>
          <output data-testid="url">
            {pathname}
            {search}
          </output>
          <button type="button" onClick={() => navigate(-1)}>
            Back
          </button>
          <button type="button" onClick={() => navigate(1)}>
            Forward
          </button>
        </>
      );
    }

    const initial = "/search?mode=listen&q=me&shared=old";
    render(
      <I18nProvider>
        <MemoryRouter initialEntries={["/home", initial]}>
          <Suspense>
            <SearchPage />
            <SlowRoute />
          </Suspense>
        </MemoryRouter>
      </I18nProvider>,
    );

    const field = screen.getByRole<HTMLInputElement>("searchbox", { name: "Search" });
    async function type(text: string) {
      for (const letter of text) {
        await act(async () => {
          fireEvent.input(field, { target: { value: field.value + letter } });
        });
      }
    }
    const url = screen.getByTestId("url");
    expect(field).toHaveValue("me");
    field.focus();
    await type("a");
    expect(pending).toHaveBeenCalledWith("mea");
    expect(url.textContent).toBe(initial);
    expect(field).toHaveFocus();
    expect(field).toHaveValue("mea");
    await type("dow");
    expect(field).toHaveValue("meadow");
    expect(url.textContent).toBe(initial);
    await act(async () => {
      slow = false;
      release();
      await ready;
    });
    await waitFor(() => expect(url.textContent).toBe("/search?mode=listen&q=meadow"));
    expect(field).toHaveValue("meadow");
    await user.click(screen.getByRole("button", { name: "Back" }));
    expect(url.textContent).toBe("/home");
    expect(field).toHaveValue("");
    await user.click(screen.getByRole("button", { name: "Forward" }));
    expect(field).toHaveValue("meadow");
  });

  it("runs the search named in the URL and clears it", async () => {
    const user = userEvent.setup();
    renderPage("/search?q=Hit");
    expect(screen.getByLabelText("Search")).toHaveValue("Hit");
    expect(await screen.findByText("Hit")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Clear search" }));
    expect(screen.getByLabelText("Search")).toHaveValue("");
    expect(screen.getByText("Search across your libraries")).toBeInTheDocument();
    expect(screen.queryByRole("heading", { name: "Search results" })).toBeNull();
  });

  it("offers Clear search in the no-results state (CWEB-14)", async () => {
    vi.mocked(searchResult).mockResolvedValue({
      mode: "keyword",
      items: [],
      restrictedResultsPresent: false,
    });
    const user = userEvent.setup();
    renderPage("/search?q=zzz");
    const empty = await screen.findByText("No results for “zzz”");
    const clear = within(empty.closest(".bf-empty") as HTMLElement).getByRole("button", {
      name: "Clear search",
    });
    // The button is not part of the announced status text.
    expect(within(screen.getByRole("status")).queryByRole("button")).toBeNull();
    await user.click(clear);
    expect(screen.getByLabelText("Search")).toHaveValue("");
  });

  it("clears an in-flight search without leaving search controls disabled", async () => {
    let inflightSignal: AbortSignal | undefined;
    vi.mocked(searchResult).mockImplementation((term, _mode, signal) => {
      if (term === "hang") {
        inflightSignal = signal;
        return new Promise(() => {});
      }
      return Promise.resolve({
        mode: "keyword",
        items: [{ id: "m2", kind: "media", title: "Fresh Hit", mode: "keyword", score: 0 }],
        restrictedResultsPresent: false,
      });
    });

    const user = userEvent.setup();
    renderPage("/search?q=hang");
    await waitFor(() => expect(inflightSignal).toBeDefined());

    await user.click(screen.getByRole("button", { name: "Clear search" }));
    expect(inflightSignal?.aborted).toBe(true);
    expect(screen.getByLabelText("Search")).toHaveValue("");
    expect(screen.getByLabelText("Search")).toBeEnabled();

    await user.type(screen.getByLabelText("Search"), "fresh");
    expect(await screen.findByText("Fresh Hit")).toBeInTheDocument();
  });

  it("renders restricted-result empties exactly like normal no-match empties", async () => {
    vi.mocked(searchResult).mockResolvedValue({
      mode: "keyword",
      items: [],
      restrictedResultsPresent: true,
    });
    const user = userEvent.setup();
    renderPage();
    await user.type(screen.getByLabelText("Search"), "x");
    expect(await screen.findByText("No results for “x”")).toBeInTheDocument();
    expect(screen.getByRole("status")).toHaveTextContent(
      "No results for “x”Check the spelling or try fewer words.",
    );
    expect(screen.queryByText(/hidden by your access settings/i)).toBeNull();
  });

  it("surfaces the keyword-fallback notice when semantic degrades", async () => {
    vi.mocked(fetchSemanticCapability).mockResolvedValue([
      { libraryID: "l1", pluginActive: true, state: "empty" },
    ]);
    vi.mocked(searchResult).mockResolvedValue({
      mode: "keyword",
      items: [],
      restrictedResultsPresent: false,
    });
    const user = userEvent.setup();
    renderPage();
    await screen.findByLabelText("Search by");
    // Select semantic, then search.
    await user.click(screen.getByLabelText("Search by"));
    await user.click(await screen.findByRole("option", { name: "Similar meaning" }));
    await user.type(screen.getByLabelText("Search"), "x");
    expect(await screen.findByText(/these results match your words/i)).toBeInTheDocument();
    expect(searchResult).toHaveBeenLastCalledWith("x", "semantic", expect.any(AbortSignal));
  });

  it("holds the keyword-fallback notice until the new mode has answered", async () => {
    vi.mocked(fetchSemanticCapability).mockResolvedValue([
      { libraryID: "l1", pluginActive: true, state: "ready" },
    ]);
    let answerSemantic: (value: Awaited<ReturnType<typeof searchResult>>) => void = () => {};
    vi.mocked(searchResult).mockImplementation((_query, mode) => {
      if (mode === "semantic") {
        return new Promise((resolve) => {
          answerSemantic = resolve;
        });
      }
      return Promise.resolve({
        mode: "keyword",
        items: [{ id: "m1", kind: "media", title: "Hit", mode: "keyword", score: 0 }],
        restrictedResultsPresent: false,
      });
    });
    const user = userEvent.setup();
    renderPage();
    await screen.findByLabelText("Search by");
    await user.type(screen.getByLabelText("Search"), "x");
    expect(await screen.findByText("Hit")).toBeInTheDocument();

    await user.click(screen.getByLabelText("Search by"));
    await user.click(await screen.findByRole("option", { name: "Similar meaning" }));
    await waitFor(() =>
      expect(searchResult).toHaveBeenLastCalledWith("x", "semantic", expect.any(AbortSignal)),
    );
    expect(screen.queryByText(/these results match your words/i)).toBeNull();

    answerSemantic({
      mode: "semantic",
      items: [{ id: "m2", kind: "media", title: "Near", mode: "semantic", score: 0 }],
      restrictedResultsPresent: false,
    });
    expect(await screen.findByText("Near")).toBeInTheDocument();
    expect(screen.queryByText(/these results match your words/i)).toBeNull();
  });

  it("cancels a slower previous search and ignores its results", async () => {
    const user = userEvent.setup();
    let resolveSlow: (value: Awaited<ReturnType<typeof searchResult>>) => void = () => {};
    let slowSignal: AbortSignal | undefined;
    vi.mocked(searchResult).mockImplementation((query, _mode, signal) => {
      if (query === "slow") {
        slowSignal = signal;
        return new Promise((resolve) => {
          resolveSlow = resolve;
        });
      }
      return Promise.resolve({
        mode: "keyword",
        items: [{ id: "fast", kind: "media", title: "Fast", mode: "keyword", score: 0 }],
        restrictedResultsPresent: false,
      });
    });

    renderPage();
    const input = screen.getByLabelText("Search");
    await user.type(input, "slow");
    await waitFor(() => expect(slowSignal).toBeDefined());
    await user.clear(input);
    await user.type(input, "fast");
    expect(await screen.findByText("Fast")).toBeInTheDocument();
    expect(slowSignal?.aborted).toBe(true);

    resolveSlow({
      mode: "keyword",
      items: [{ id: "slow", kind: "media", title: "Slow", mode: "keyword", score: 0 }],
      restrictedResultsPresent: false,
    });
    await waitFor(() => expect(screen.queryByText("Slow")).toBeNull());
    expect(screen.getByText("Fast")).toBeInTheDocument();
  });

  it("hands the playable results to each card as the player's queue (CORE-1143)", async () => {
    vi.mocked(searchResult).mockResolvedValue({
      mode: "keyword",
      items: [
        { id: "m1", kind: "media", title: "One", mode: "keyword", score: 0 },
        { id: "e1", kind: "entity", title: "Album", mode: "keyword", score: 0 },
        { id: "m2", kind: "media", title: "Two", mode: "keyword", score: 0 },
      ],
      restrictedResultsPresent: false,
    });
    const user = userEvent.setup();
    renderPage();
    await user.type(screen.getByLabelText("Search"), "hello");
    expect(await screen.findByText("One")).toHaveAttribute("data-queue", "m1,m2");
    expect(screen.getByText("Album")).toHaveAttribute("data-queue", "m1,m2");
  });

  it("refreshes the shown results in place when engagement changes", async () => {
    const user = userEvent.setup();
    renderPage();
    act(() => notifyEngagementChanged());
    expect(searchResult).not.toHaveBeenCalled();

    await user.type(screen.getByLabelText("Search"), "hello");
    expect(await screen.findByText("Hit")).toBeInTheDocument();

    vi.mocked(searchResult).mockResolvedValue({
      mode: "keyword",
      items: [{ id: "m1", kind: "media", title: "Hit, Finished", mode: "keyword", score: 0 }],
      restrictedResultsPresent: false,
    });
    act(() => notifyEngagementChanged());

    expect(await screen.findByText("Hit, Finished")).toBeInTheDocument();
    expect(vi.mocked(searchResult).mock.calls.at(-1)?.slice(0, 2)).toEqual(["hello", "keyword"]);
  });
});

describe("keyword pagination (CORE-2321)", () => {
  it("loads beyond fifty, retains earlier rows, and stops after the last page", async () => {
    const user = userEvent.setup();
    const rows = Array.from({ length: 65 }, (_, i) => ({
      id: `page-${i}`,
      kind: "media" as const,
      title: `Page ${i}`,
      mode: "keyword" as const,
      score: 0,
    }));
    vi.mocked(searchResult).mockResolvedValueOnce({
      mode: "keyword",
      restrictedResultsPresent: false,
      items: rows.slice(0, 50),
      hasMore: true,
    });
    vi.mocked(searchResult).mockResolvedValueOnce({
      mode: "keyword",
      restrictedResultsPresent: false,
      items: rows.slice(50),
      hasMore: false,
    });
    renderPage("/search?q=Page");
    expect(await screen.findByText("Page 49")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Load more" }));
    expect(await screen.findByText("Page 64")).toBeInTheDocument();
    expect(screen.getByText("Page 0")).toBeInTheDocument();
    expect(searchResult).toHaveBeenLastCalledWith("Page", "keyword", expect.any(AbortSignal), {
      offset: 50,
    });
    expect(screen.queryByRole("button", { name: "Load more" })).toBeNull();
    expect(screen.getByRole("status")).toHaveTextContent("65 results for “Page”");
  });
});

it("keeps results after a page failure and retries the same offset", async () => {
  const user = userEvent.setup();
  vi.mocked(searchResult).mockResolvedValueOnce({
    mode: "keyword",
    items: [{ id: "old", kind: "media", title: "Old result", mode: "keyword", score: 0 }],
    restrictedResultsPresent: false,
    hasMore: true,
  });
  vi.mocked(searchResult).mockRejectedValueOnce(new Error("offline"));
  vi.mocked(searchResult).mockResolvedValueOnce({
    mode: "keyword",
    items: [{ id: "next", kind: "media", title: "Next result", mode: "keyword", score: 0 }],
    restrictedResultsPresent: false,
    hasMore: false,
  });
  renderPage("/search?q=word");
  await screen.findByText("Old result");
  await user.click(screen.getByRole("button", { name: "Load more" }));
  expect(await screen.findByRole("alert")).toBeInTheDocument();
  expect(screen.getByText("Old result")).toBeInTheDocument();
  await user.click(screen.getByRole("button", { name: "Load more" }));
  expect(await screen.findByText("Next result")).toBeInTheDocument();
  expect(screen.queryByRole("alert")).toBeNull();
  expect(
    vi
      .mocked(searchResult)
      .mock.calls.slice(1)
      .map((call) => call[3]),
  ).toEqual([{ offset: 1 }, { offset: 1 }]);
});

it("aborts an additional page when the query changes and ignores its late response", async () => {
  const user = userEvent.setup();
  let finish: (value: Awaited<ReturnType<typeof searchResult>>) => void = () => {};
  let signal: AbortSignal | undefined;
  vi.mocked(searchResult).mockResolvedValueOnce({
    mode: "keyword",
    items: [{ id: "old", kind: "media", title: "Old result", mode: "keyword", score: 0 }],
    restrictedResultsPresent: false,
    hasMore: true,
  });
  vi.mocked(searchResult).mockImplementationOnce((_term, _mode, pendingSignal) => {
    signal = pendingSignal;
    return new Promise((resolve) => {
      finish = resolve;
    });
  });
  vi.mocked(searchResult).mockResolvedValue({
    mode: "keyword",
    items: [{ id: "new", kind: "media", title: "New result", mode: "keyword", score: 0 }],
    restrictedResultsPresent: false,
    hasMore: false,
  });
  renderPage("/search?q=old");
  await screen.findByText("Old result");
  await user.click(screen.getByRole("button", { name: "Load more" }));
  await user.clear(screen.getByLabelText("Search"));
  await user.type(screen.getByLabelText("Search"), "new");
  expect(await screen.findByText("New result")).toBeInTheDocument();
  expect(signal?.aborted).toBe(true);
  await act(async () =>
    finish({
      mode: "keyword",
      restrictedResultsPresent: false,
      items: [{ id: "late", kind: "media", title: "Late result", mode: "keyword", score: 0 }],
      hasMore: false,
    }),
  );
  expect(screen.queryByText("Late result")).toBeNull();
  expect(screen.queryByText("Old result")).toBeNull();
});

it("refreshes engagement on every loaded page beyond fifty results", async () => {
  const user = userEvent.setup();
  let refreshed = false;
  const rows = Array.from({ length: 115 }, (_, i) => ({
    id: `refresh-${i}`,
    kind: "media" as const,
    title: `Result ${i}`,
    mode: "keyword" as const,
    score: 0,
  }));
  vi.mocked(searchResult).mockImplementation(async (_term, _mode, _signal, page) => {
    const offset = page?.offset ?? 0;
    const limit = page?.limit ?? 50;
    return {
      mode: "keyword",
      restrictedResultsPresent: false,
      hasMore: offset + limit < rows.length,
      items: rows
        .slice(offset, offset + limit)
        .map((row) => ({ ...row, title: row.title + (refreshed ? " updated" : "") })),
    };
  });
  renderPage("/search?q=Result");
  await screen.findByText("Result 49");
  await user.click(screen.getByRole("button", { name: "Load more" }));
  await screen.findByText("Result 99");
  await user.click(screen.getByRole("button", { name: "Load more" }));
  await screen.findByText("Result 114");
  refreshed = true;
  act(() => notifyEngagementChanged());
  expect(await screen.findByText("Result 114 updated")).toBeInTheDocument();
  expect(screen.getByText("Result 0 updated")).toBeInTheDocument();
  expect(screen.getByText("Result 50 updated")).toBeInTheDocument();
  expect(screen.getByRole("status")).toHaveTextContent("115 results");
});

it("replaces every loaded page when the Home media view changes", async () => {
  vi.mocked(searchResult).mockImplementation(async (_term, _mode, _signal, page) => {
    const offset = page?.offset ?? 0;
    return {
      mode: "keyword",
      restrictedResultsPresent: false,
      hasMore: offset === 0,
      items: [
        {
          id: `${mediaView}-${offset}`,
          kind: "media",
          title: `${mediaView} page ${offset}`,
          mode: "keyword",
          score: 0,
        },
      ],
    };
  });
  const user = userEvent.setup();
  const page = () => (
    <I18nProvider>
      <MemoryRouter initialEntries={["/search?q=Quartz"]}>
        <SearchPage />
      </MemoryRouter>
    </I18nProvider>
  );
  const screenView = render(page());
  await screen.findByText("all page 0");
  await user.click(screen.getByRole("button", { name: "Load more" }));
  await screen.findByText("all page 1");
  mediaView = "listen";
  screenView.rerender(page());
  expect(screen.queryByText("all page 0")).toBeNull();
  expect(await screen.findByText("listen page 1")).toBeInTheDocument();
  expect(screen.getByText("listen page 0")).toBeInTheDocument();
  expect(screen.queryByText("all page 1")).toBeNull();
});
