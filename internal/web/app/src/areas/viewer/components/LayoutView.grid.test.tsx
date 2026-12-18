import "@testing-library/jest-dom/vitest";
import { act, cleanup, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter, Route, Routes } from "react-router";
import { afterEach, expect, it, vi } from "vitest";
import * as tooltip from "@/components/ui/tooltip";
import type { Layout, Section, SourceItem } from "@/lib/graphql/types";
import type { SourceItemsVars } from "@/lib/graphql/viewer";
import { I18nProvider } from "@/lib/i18n";
import { clearViewerCache, viewerCacheSize } from "@/lib/viewerCache";
import { notifyEngagementChanged } from "../actions/engagementSync";
import { seeAllTargetFor } from "../lib/seeall";
import { SeeAllPage } from "../pages/SeeAllPage";
import { LayoutView } from "./LayoutView";
import * as cardMenu from "./MediaItemCardMenu";

const libraryID = "books";
const grid: Section = {
  id: "all-books",
  kind: "grid",
  title: "All Books",
  artworkSlot: "poster",
  source: { kind: "all-items" },
};
const configurableGrid: Section = {
  ...grid,
  progressFilterOptions: ["any", "not-started", "in-progress", "finished"],
  defaultProgressFilter: "in-progress",
  sortKeyOptions: [
    { sortKey: "title" },
    { sortKey: "person-relation", sortCreditRole: "author" },
    { sortKey: "person-relation", sortCreditRole: "narrator" },
    { sortKey: "ordered-container-position" },
    { sortKey: "recently-added" },
    { sortKey: "recently-played" },
  ],
  defaultSortKey: { sortKey: "person-relation", sortCreditRole: "narrator" },
};
const rows: SourceItem[] = Array.from({ length: 120 }, (_, index) => ({
  id: `book-${index}`,
  kind: "media",
  title: `Book ${index}`,
}));
let manifest: { libraries: { id: string }[]; layouts: Layout[] };

vi.mock("@/lib/session", () => ({
  useSession: () => ({ manifest, isManager: false }),
  useViewerIdentity: () => "grid-profile",
}));
vi.mock("@/components/chrome/AppShell", () => ({
  AppShell: ({ children }: { children: React.ReactNode }) => <>{children}</>,
}));
vi.mock("./ViewerActions", () => ({ ViewerActions: () => null }));

afterEach(() => {
  cleanup();
  clearViewerCache();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

function renderLayout(layout: Layout, locale: "en" | "fr" = "en") {
  manifest = { libraries: [{ id: libraryID }], layouts: [layout] };
  return render(
    <I18nProvider initialLocale={locale}>
      <MemoryRouter>
        <Routes>
          <Route
            path="/"
            element={
              <LayoutView
                layout={layout}
                libraryID={libraryID}
                buildSeeAll={(section) =>
                  seeAllTargetFor({ section, libraryID, entityID: "", returnTo: "/" })
                }
              />
            }
          />
          <Route path="/seeall/:sourceId" element={<SeeAllPage />} />
        </Routes>
      </MemoryRouter>
    </I18nProvider>,
  );
}

function recordRequests(read: (vars: SourceItemsVars) => SourceItem[] | Response) {
  const requests: { query: string; variables: SourceItemsVars }[] = [];
  vi.stubGlobal(
    "fetch",
    vi.fn(async (_url: string, init?: RequestInit) => {
      const request = JSON.parse(String(init?.body));
      requests.push(request);
      const result = read(request.variables);
      return result instanceof Response
        ? result
        : new Response(JSON.stringify({ data: { sourceItems: result } }));
    }),
  );
  return requests;
}

it("renders an optionless grid without controls and uses the legacy Source read", async () => {
  const requests = recordRequests(() => rows.slice(0, 1));
  renderLayout({ id: "plain", sections: [grid] });
  await screen.findByRole("link", { name: "Book 0" });
  expect(screen.queryByRole("combobox")).not.toBeInTheDocument();
  expect(requests[0].variables).toMatchObject({ kind: "all-items", offset: 0 });
  expect(requests[0].variables).not.toHaveProperty("layoutID");
  expect(requests[0].variables).not.toHaveProperty("sectionID");
});

it("shows the localized audiobook defaults in one row and lets Core apply them", async () => {
  const requests = recordRequests(() => rows.slice(0, 1));
  const allBooks = {
    ...configurableGrid,
    defaultProgressFilter: "any",
    defaultSortKey: { sortKey: "title" },
  };
  renderLayout({ id: "defaults", sections: [allBooks] }, "fr");
  const list = await screen.findByRole("list", { name: "All Books" });
  const progress = screen.getByRole("combobox", { name: "Progression" });
  const sort = screen.getByRole("combobox", { name: "Trier par" });
  expect(progress).toHaveTextContent("Tout");
  expect(sort).toHaveTextContent("Titre");
  expect(list.previousElementSibling).toContainElement(progress);
  expect(list.previousElementSibling).toContainElement(sort);
  expect(screen.getAllByRole("combobox")).toHaveLength(2);
  expect(requests[0].query).toContain("layoutID: $layoutID, sectionID: $sectionID");
  expect(requests[0].variables).toMatchObject({
    libraryID,
    layoutID: "defaults",
    sectionID: grid.id,
    offset: 0,
  });
  expect(requests[0].variables).not.toHaveProperty("progressFilter");
  expect(requests[0].variables).not.toHaveProperty("sortKey");
});

it("restarts at page one for each choice and keeps the menus available on empty results", async () => {
  const requests = recordRequests((vars) =>
    vars.progressFilter === "finished" ? [] : rows.slice(0, 1),
  );
  const user = userEvent.setup();
  const layout = { id: "changes", sections: [configurableGrid] };
  const view = renderLayout(layout);
  await screen.findByRole("link", { name: "Book 0" });
  await user.click(screen.getByRole("combobox", { name: "Progress" }));
  await user.click(await screen.findByRole("option", { name: "Finished" }));
  await screen.findByText("Nothing in this library matches these filters.");
  expect(screen.queryByRole("link", { name: "Book 0" })).not.toBeInTheDocument();
  const progressRequest = {
    libraryID,
    layoutID: layout.id,
    sectionID: grid.id,
    offset: 0,
    progressFilter: "finished",
  };
  expect(requests.at(-1)?.variables).toMatchObject(progressRequest);
  await user.click(screen.getByRole("combobox", { name: "Sort by" }));
  await user.click(await screen.findByRole("option", { name: "Author" }));
  const chosen = { ...progressRequest, sortKey: "person-relation", sortCreditRole: "author" };
  await waitFor(() => expect(requests.at(-1)?.variables).toMatchObject(chosen));

  view.unmount();
  clearViewerCache();
  const unrelated = renderLayout({ ...layout, id: "other-layout" });
  expect(screen.getByRole("combobox", { name: "Sort by" })).toHaveTextContent("Narrator");
  unrelated.unmount();
  renderLayout(layout);
  expect(screen.getByRole("combobox", { name: "Progress" })).toHaveTextContent("Finished");
  expect(screen.getByRole("combobox", { name: "Sort by" })).toHaveTextContent("Author");
  await waitFor(() => expect(requests.at(-1)?.variables).toMatchObject(chosen));

  await user.click(screen.getByRole("combobox", { name: "Sort by" }));
  await user.click(await screen.findByRole("option", { name: "Series order" }));
  await waitFor(() =>
    expect(requests.at(-1)?.variables).toMatchObject({
      ...progressRequest,
      sortKey: "ordered-container-position",
    }),
  );
  expect(requests.at(-1)?.variables).not.toHaveProperty("sortCreditRole");
});

function omitCardPopupsForPaging() {
  // Keep both full pages and the real sort and paging controls, skipping per-card popups.
  vi.spyOn(cardMenu, "MediaItemCardMenu").mockImplementation(() => <></>);
  vi.spyOn(tooltip, "ActionTooltip").mockImplementation(({ children }) => children);
}

it("uses the same addressed choice on every See All page and refreshes all loaded pages", async () => {
  omitCardPopupsForPaging();
  const requests = recordRequests(({ offset, limit }) => rows.slice(offset, offset + limit));
  const pageRequests = () =>
    requests.filter(({ variables }) => variables.limit === 60).map(({ variables }) => variables);
  const user = userEvent.setup();
  const layout = { id: "paged", sections: [configurableGrid] };
  renderLayout(layout);
  await screen.findByRole("link", { name: "Book 0" });
  await user.click(screen.getByRole("combobox", { name: "Sort by" }));
  await user.click(await screen.findByRole("option", { name: "Recently played" }));
  await user.click(await screen.findByRole("button", { name: "See all" }));
  await user.click(await screen.findByRole("button", { name: "Load more" }));
  // Wait for the second page to render before invalidating both pages.
  await screen.findByText("Book 0", { selector: 'li[aria-setsize="120"] *' });
  expect(pageRequests()).toHaveLength(2);
  act(() => notifyEngagementChanged());
  await waitFor(() => expect(pageRequests()).toHaveLength(4));
  const pages = pageRequests();
  expect(pages.map(({ offset }) => offset)).toEqual([0, 60, 0, 60]);
  for (const page of pages) {
    expect(page).toMatchObject({
      layoutID: layout.id,
      sectionID: grid.id,
      sortKey: "recently-played",
    });
  }
});

it("replaces both loaded See All pages with page one when a choice changes", async () => {
  omitCardPopupsForPaging();
  const requests = recordRequests(({ offset, limit, sortKey }) =>
    sortKey === "person-relation"
      ? [{ id: "new-order", kind: "media", title: "First by author" }]
      : rows.slice(offset, offset + limit),
  );
  const user = userEvent.setup();
  const layout = { id: "seeall-choice", sections: [configurableGrid] };
  renderLayout(layout);
  await user.click(await screen.findByRole("button", { name: "See all" }));
  await user.click(await screen.findByRole("button", { name: "Load more" }));
  await waitFor(() => {
    expect(screen.getByRole("link", { name: "Book 0" }).closest("li")).toHaveAttribute(
      "aria-setsize",
      "120",
    );
  });

  await user.click(screen.getByRole("combobox", { name: "Sort by" }));
  await user.click(await screen.findByRole("option", { name: "Author" }));
  await screen.findByRole("link", { name: "First by author" });
  expect(screen.getAllByRole("listitem")).toHaveLength(1);
  expect(screen.queryByRole("button", { name: "Load more" })).not.toBeInTheDocument();
  const pages = requests.filter(({ variables }) => variables.limit === 60);
  expect(pages.map(({ variables }) => variables.offset)).toEqual([0, 60, 0]);
  expect(pages[2].variables).toMatchObject({
    libraryID,
    layoutID: layout.id,
    sectionID: grid.id,
    sortKey: "person-relation",
    sortCreditRole: "author",
  });
});

it("drops every cached choice when the addressed section becomes unavailable", async () => {
  let available = true;
  recordRequests(() =>
    available
      ? rows.slice(0, 1)
      : new Response(
          JSON.stringify({
            errors: [{ message: "section not found", extensions: { code: "NOT_FOUND" } }],
          }),
        ),
  );
  const user = userEvent.setup();
  renderLayout({ id: "relocked", sections: [configurableGrid] });
  await screen.findByRole("link", { name: "Book 0" });
  await user.click(screen.getByRole("combobox", { name: "Progress" }));
  await user.click(await screen.findByRole("option", { name: "All" }));
  await waitFor(() => expect(viewerCacheSize()).toBe(2));

  available = false;
  act(() => notifyEngagementChanged());
  await screen.findByRole("button", { name: "Try again" });
  expect(screen.queryByRole("link", { name: "Book 0" })).not.toBeInTheDocument();
  expect(viewerCacheSize()).toBe(0);
});

it("reads a Library Layout's hero addressed so Core can skip its shelves' items (CORE-0219)", async () => {
  const requests = recordRequests(() => rows.slice(0, 1));
  const hero: Section = {
    id: "feature",
    kind: "hero",
    title: "Featured",
    artworkSlot: "backdrop",
    source: { kind: "recent" },
  };
  const shelf: Section = {
    id: "recent",
    kind: "shelf",
    title: "Recent",
    artworkSlot: "poster",
    source: { kind: "recent" },
  };
  renderLayout({ id: "library-home", sections: [hero, shelf] });
  await waitFor(() => expect(requests).toHaveLength(2));
  const heroRead = requests.find((request) => request.variables.sectionID === hero.id);
  expect(heroRead?.query).toContain("layoutID: $layoutID, sectionID: $sectionID");
  expect(heroRead?.variables).toMatchObject({
    libraryID,
    layoutID: "library-home",
    sectionID: hero.id,
    limit: 1,
    offset: 0,
  });
  const shelfRead = requests.find((request) => request !== heroRead);
  expect(shelfRead?.variables).toMatchObject({ kind: "recent", libraryID });
  expect(shelfRead?.variables).not.toHaveProperty("layoutID");
  expect(shelfRead?.variables).not.toHaveProperty("sectionID");
});
