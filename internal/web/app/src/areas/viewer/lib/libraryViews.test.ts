import { beforeEach, describe, expect, it, vi } from "vitest";
import { graphql } from "@/lib/api";
import { clearViewerCache } from "@/lib/viewerCache";
import { notifyEngagementChanged } from "../actions/engagementSync";
import { DEFAULT_BROWSE_STATE, parseBrowseState } from "./libraryBrowse";
import { FOLDER_VIEW } from "./libraryFolders";
import {
  cachedLibraryEntities,
  clearLibraryEntitiesCache,
  entityCardLine,
  fetchLibraryEntities,
  type LibraryEntityChildKind,
  type LibraryEntityItem,
  libraryCategorySearch,
  libraryEntitiesVariables,
  libraryViews,
  MEDIA_VIEW,
  selectedView,
  viewSearchParams,
} from "./libraryViews";

vi.mock("@/lib/api", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/api")>()),
  graphql: vi.fn(),
}));

const kinds = [
  { kind: "maker", label: { en: "Makers", fr: "Créateurs" }, total: 2 },
  { kind: "record", kindDisplayName: { en: "Record" }, total: 5 },
  { kind: "bare", total: 1 },
];

function entity(patch: Partial<LibraryEntityItem>): LibraryEntityItem {
  return {
    id: "e1",
    kind: "entity",
    title: "One",
    childCount: 0,
    childCounts: [],
    mediaCount: 0,
    parents: [],
    ...patch,
  };
}

describe("library views (CORE-2362)", () => {
  it("lists one view per kind in server order, then the Media and Folders views", () => {
    expect(libraryViews(kinds, { en: "Library" }, "en", "All items", "Folders")).toEqual([
      { id: "maker", kind: "maker", label: "Makers" },
      { id: "record", kind: "record", label: "Record" },
      { id: "bare", kind: "bare", label: "bare" },
      { id: MEDIA_VIEW, label: "Library" },
      { id: FOLDER_VIEW, label: "Folders" },
    ]);
  });

  it("labels views in the display locale and falls back for the Media view", () => {
    const views = libraryViews(kinds, undefined, "fr", "Tous les éléments", "Dossiers");
    expect(views[0].label).toBe("Créateurs");
    expect(views.at(-2)).toEqual({ id: MEDIA_VIEW, label: "Tous les éléments" });
    expect(views.at(-1)).toEqual({ id: FOLDER_VIEW, label: "Dossiers" });
  });

  it("offers the Media and Folders views when the Library has no browse kinds", () => {
    expect(libraryViews([], { en: "Library" }, "en", "All items", "Folders")).toEqual([
      { id: MEDIA_VIEW, label: "Library" },
      { id: FOLDER_VIEW, label: "Folders" },
    ]);
  });

  it("leads with the Timeline in place of the Media view's own label (CORE-2985)", () => {
    expect(
      libraryViews(kinds, { en: "Library" }, "en", "All items", "Folders", "Timeline").map(
        (view) => view.id,
      ),
    ).toEqual([MEDIA_VIEW, "maker", "record", "bare", FOLDER_VIEW]);
    const views = libraryViews(kinds, { en: "Library" }, "en", "All items", "Folders", "Timeline");
    expect(views[0]).toEqual({ id: MEDIA_VIEW, label: "Timeline" });
    expect(selectedView(views, null)?.id).toBe(MEDIA_VIEW);
  });

  it("selects the named view, else the first", () => {
    const views = libraryViews(kinds, undefined, "en", "All items", "Folders");
    expect(selectedView(views, "record")?.id).toBe("record");
    expect(selectedView(views, MEDIA_VIEW)?.id).toBe(MEDIA_VIEW);
    expect(selectedView(views, "gone")?.id).toBe("maker");
    expect(selectedView(views, null)?.id).toBe("maker");
    expect(selectedView([], "maker")).toBeUndefined();
  });

  it("sets the view and keeps the other search parameters", () => {
    const current = new URLSearchParams("sort=year&view=maker");
    const next = viewSearchParams(current, MEDIA_VIEW);
    expect(next.toString()).toBe("sort=year&view=media");
    expect(current.get("view")).toBe("maker");
  });

  it("names a card's parents, else counts its Media, else says nothing", () => {
    const count = (n: number) => `${n} items`;
    expect(
      entityCardLine(
        entity({
          mediaCount: 4,
          parents: [
            { id: "p1", title: "First" },
            { id: "p2", title: "" },
            { id: "p3", title: "Second" },
          ],
        }),
        [],
        "en",
        count,
      ),
    ).toBe("First, Second");
    expect(entityCardLine(entity({ mediaCount: 4 }), [], "en", count)).toBe("4 items");
    expect(entityCardLine(entity({}), [], "en", count)).toBe("");
  });

  it("counts a card's children by kind in the plugin's singular and plural words (CORE-2891)", () => {
    const count = (n: number) => `${n} items`;
    const kinds: LibraryEntityChildKind[] = [
      {
        kind: "record",
        kindDisplayName: { en: "Record", fr: "Disque" },
        kindPluralDisplayName: { en: "Records", fr: "Disques" },
      },
      { kind: "sleeve", kindDisplayName: { en: "Sleeve" } },
    ];
    const four = entity({ mediaCount: 47, childCounts: [{ kind: "record", count: 4 }] });
    expect(entityCardLine(four, kinds, "en", count)).toBe("4 Records");
    expect(entityCardLine(four, kinds, "fr", count)).toBe("4 Disques");
    const one = entity({ mediaCount: 9, childCounts: [{ kind: "record", count: 1 }] });
    expect(entityCardLine(one, kinds, "en", count)).toBe("1 Record");
    const mixed = entity({
      childCounts: [
        { kind: "record", count: 2 },
        { kind: "sleeve", count: 3 },
      ],
    });
    expect(entityCardLine(mixed, kinds, "en", count)).toBe("2 Records · 3 Sleeve");
    // A kind the response does not name is skipped, and none left means the Media count.
    const unknown = entity({ mediaCount: 3, childCounts: [{ kind: "gone", count: 2 }] });
    expect(entityCardLine(unknown, kinds, "en", count)).toBe("3 items");
    // Parents still win over children.
    const under = entity({
      childCounts: [{ kind: "record", count: 4 }],
      parents: [{ id: "p", title: "Parent" }],
    });
    expect(entityCardLine(under, kinds, "en", count)).toBe("Parent");
  });
});

describe("library category search (CORE-2437)", () => {
  it("opens the Media view filtered to one grouping value and nothing else", () => {
    const search = libraryCategorySearch("genre", "Sci-Fi & Fantasy");
    const params = new URLSearchParams(search);
    expect(params.get("view")).toBe("media");
    const state = parseBrowseState(params);
    expect(state.groups).toEqual({ genre: "Sci-Fi & Fantasy" });
    expect(state.watch).toBeFalsy();
  });
});

describe("library entities variables (CORE-2440)", () => {
  it("sends the kind with title order when no browse state is given", () => {
    expect(
      libraryEntitiesVariables({ libraryID: "lib", kind: "maker", limit: 10, offset: 20 }),
    ).toEqual({
      libraryID: "lib",
      kind: "maker",
      sort: "title",
      direction: "asc",
      limit: 10,
      offset: 20,
    });
  });

  it("sends the Media view's sort and filters under the same names", () => {
    const state = parseBrowseState(
      new URLSearchParams(
        "q=space+rock&sort=year&dir=desc&watch=unwatched&group.genre=Rock&decade=1990&quality=uhd&rated=8",
      ),
    );
    expect(libraryEntitiesVariables({ libraryID: "lib", state, limit: 100, offset: 0 })).toEqual({
      libraryID: "lib",
      query: "space rock",
      sort: "year",
      direction: "desc",
      watch: "unwatched",
      groupFilters: { genre: "Rock" },
      yearFrom: 1990,
      yearTo: 1999,
      quality: "uhd",
      minRating: 8,
      limit: 100,
      offset: 0,
    });
    expect(
      libraryEntitiesVariables({
        libraryID: "lib",
        state: DEFAULT_BROWSE_STATE,
        limit: 1,
        offset: 0,
      }),
    ).not.toHaveProperty("kind");
  });
});

describe("libraryEntities cache (CORE-3064)", () => {
  const request = { libraryID: "lib-1", limit: 100, offset: 0 };
  const served = {
    libraryEntities: { kinds: [], kind: "maker", total: 1, items: [{ id: "e1", title: "One" }] },
  };

  beforeEach(() => {
    clearLibraryEntitiesCache();
    vi.mocked(graphql).mockReset();
  });

  it("shares one read between concurrent callers and caches it, also under the kind served", async () => {
    vi.mocked(graphql).mockResolvedValue(served);
    expect(cachedLibraryEntities(request)).toBeUndefined();
    const [a, b] = await Promise.all([
      fetchLibraryEntities(request),
      fetchLibraryEntities(request),
    ]);
    expect(graphql).toHaveBeenCalledTimes(1);
    expect(a).toBe(b);
    expect(cachedLibraryEntities(request)?.items.map((item) => item.id)).toEqual(["e1"]);
    expect(cachedLibraryEntities({ ...request, kind: "maker" })).toBe(a);
    expect(cachedLibraryEntities({ ...request, offset: 100 })).toBeUndefined();
    await fetchLibraryEntities(request);
    expect(graphql).toHaveBeenCalledTimes(2);
  });

  it("never serves a read made before an engagement change", async () => {
    vi.mocked(graphql).mockResolvedValue(served);
    await fetchLibraryEntities(request);
    notifyEngagementChanged();
    expect(cachedLibraryEntities(request)).toBeUndefined();
  });

  // Codex stack 5 review: a caller after an engagement change must not join
  // an older read, and that older read must not overwrite the newer answer.
  it("reads afresh after an engagement change and keeps the newer answer", async () => {
    const answers: ((value: unknown) => void)[] = [];
    vi.mocked(graphql).mockImplementation(() => new Promise((resolve) => answers.push(resolve)));
    const before = fetchLibraryEntities(request);
    notifyEngagementChanged();
    const after = fetchLibraryEntities(request);
    expect(graphql).toHaveBeenCalledTimes(2);
    const newer = {
      libraryEntities: { ...served.libraryEntities, items: [{ id: "e2", title: "Two" }] },
    };
    answers[1]!(newer);
    expect((await after).items.map((item) => item.id)).toEqual(["e2"]);
    answers[0]!(served);
    await before;
    expect(cachedLibraryEntities(request)?.items.map((item) => item.id)).toEqual(["e2"]);
  });

  it("never lets a kindless read's alias replace a read of that kind", async () => {
    const answers: ((value: unknown) => void)[] = [];
    vi.mocked(graphql).mockImplementation(() => new Promise((resolve) => answers.push(resolve)));
    const kindless = fetchLibraryEntities(request);
    const named = fetchLibraryEntities({ ...request, kind: "maker" });
    const fresh = {
      libraryEntities: { ...served.libraryEntities, items: [{ id: "e2", title: "Two" }] },
    };
    answers[1]!(fresh);
    await named;
    answers[0]!(served);
    await kindless;
    expect(
      cachedLibraryEntities({ ...request, kind: "maker" })?.items.map((item) => item.id),
    ).toEqual(["e2"]);
  });

  it("rejects an aborted caller and still caches the shared read", async () => {
    let finish: (value: unknown) => void = () => {};
    vi.mocked(graphql).mockReturnValue(new Promise((resolve) => (finish = resolve)));
    const controller = new AbortController();
    const aborted = fetchLibraryEntities(request, controller.signal);
    controller.abort();
    await expect(aborted).rejects.toBeDefined();
    finish(served);
    await vi.waitFor(() => expect(cachedLibraryEntities(request)).toBeDefined());
  });

  it("caches nothing from a failed read", async () => {
    vi.mocked(graphql).mockRejectedValue(new Error("offline"));
    await expect(fetchLibraryEntities(request)).rejects.toThrow("offline");
    expect(cachedLibraryEntities(request)).toBeUndefined();
  });

  // CORE-2993: the cache is not keyed by identity, so a sign-out or profile
  // switch drops it, and a read begun before the switch never refills it.
  it("drops every read when the viewer changes, and a read begun before never lands", async () => {
    vi.mocked(graphql).mockResolvedValue(served);
    await fetchLibraryEntities(request);
    clearViewerCache();
    expect(cachedLibraryEntities(request)).toBeUndefined();
    let finish: (value: unknown) => void = () => {};
    vi.mocked(graphql).mockReturnValue(new Promise((resolve) => (finish = resolve)));
    const before = fetchLibraryEntities(request);
    clearViewerCache();
    finish(served);
    await before;
    expect(cachedLibraryEntities(request)).toBeUndefined();
  });
});
