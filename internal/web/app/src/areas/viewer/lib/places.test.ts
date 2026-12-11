import { afterEach, describe, expect, it, vi } from "vitest";
import { clearViewerCache } from "@/lib/viewerCache";
import { fetchLibraryEntities } from "./libraryViews";
import { fetchPlaces, groupPlaces, isPlacesLibrary, placeCover, splitPlace } from "./places";

vi.mock("@/lib/session", () => ({ useSession: () => ({ manifest: null }) }));
vi.mock("./libraryViews", () => ({ fetchLibraryEntities: vi.fn() }));
const fetchSourceItems = vi.hoisted(() => vi.fn());
vi.mock("@/lib/graphql", () => ({ fetchSourceItems }));

afterEach(() => {
  vi.mocked(fetchLibraryEntities).mockReset();
  fetchSourceItems.mockReset();
  clearViewerCache();
});

const place = (id: string, title: string, mediaCount: number) => ({ id, title, mediaCount });

describe("splitPlace", () => {
  it("splits City, Country at the last comma", () => {
    expect(splitPlace("Paris, France")).toEqual({ city: "Paris", country: "France" });
    expect(splitPlace("Washington, D.C., United States")).toEqual({
      city: "Washington, D.C.",
      country: "United States",
    });
  });

  it("treats a title without a country as all city", () => {
    expect(splitPlace("Atlantis")).toEqual({ city: "Atlantis", country: "" });
    expect(splitPlace(", France")).toEqual({ city: ", France", country: "" });
    expect(splitPlace("Paris,")).toEqual({ city: "Paris,", country: "" });
  });
});

describe("groupPlaces", () => {
  it("groups by country, then city, and hides places with no visible photo", () => {
    const groups = groupPlaces(
      [
        place("p1", "Lyon, France", 3),
        place("p2", "Berlin, Germany", 2),
        place("p3", "Paris, France", 5),
        place("p4", "Nice, France", 0),
        place("p5", "Atlantis", 1),
        place("p6", "  ", 4),
        place("p7", "Hamburg, Germany", -1),
      ],
      "en",
    );
    expect(groups.map((group) => [group.country, group.count])).toEqual([
      ["France", 8],
      ["Germany", 2],
      ["", 1],
    ]);
    expect(groups[0]?.places.map((entry) => entry.city)).toEqual(["Lyon", "Paris"]);
    expect(groups[2]?.places.map((entry) => entry.id)).toEqual(["p5"]);
  });

  it("is empty when no place has a visible photo", () => {
    expect(groupPlaces([place("p1", "Rome, Italy", 0)], "en")).toEqual([]);
  });

  it("sorts countries in the display locale", () => {
    const groups = groupPlaces(
      [place("a", "Zürich, Schweiz", 1), place("b", "Wien, Österreich", 1)],
      "de",
    );
    expect(groups.map((group) => group.country)).toEqual(["Österreich", "Schweiz"]);
  });
});

describe("isPlacesLibrary", () => {
  it("is true only for a photos plugin Library", () => {
    const manifest = {
      libraries: [
        { id: "lib-p", pluginID: "photos" },
        { id: "lib-f", pluginID: "films" },
      ],
    };
    expect(isPlacesLibrary(manifest, "lib-p")).toBe(true);
    expect(isPlacesLibrary(manifest, "lib-f")).toBe(false);
    expect(isPlacesLibrary(manifest, "")).toBe(false);
    expect(isPlacesLibrary(null, "lib-p")).toBe(false);
  });
});

describe("fetchPlaces", () => {
  const page = (offset: number, count: number, total: number, kind = "location") => ({
    kinds: [],
    childKinds: [],
    kind,
    total,
    letters: [],
    items: Array.from({ length: count }, (_, i) => ({
      ...place(`p${offset + i}`, `City ${offset + i}, Land`, 1),
      kind,
      childCount: 0,
      childCounts: [],
      parents: [],
    })),
  });

  it("reads the location kind a page at a time", async () => {
    vi.mocked(fetchLibraryEntities).mockImplementation(async (request) =>
      page(request.offset, request.offset === 0 ? 200 : 50, 250),
    );
    const items = await fetchPlaces("lib-p");
    expect(items).toHaveLength(250);
    expect(vi.mocked(fetchLibraryEntities).mock.calls.map(([request]) => request)).toEqual([
      { libraryID: "lib-p", kind: "location", limit: 200, offset: 0 },
      { libraryID: "lib-p", kind: "location", limit: 200, offset: 200 },
    ]);
  });

  it("has no places when the Library declares no location kind", async () => {
    vi.mocked(fetchLibraryEntities).mockResolvedValue(page(0, 3, 3, "album"));
    expect(await fetchPlaces("lib-f")).toEqual([]);
  });
});

describe("placeCover", () => {
  const photo = { id: "m1", kind: "photo", title: "", artworkSlots: { thumb: "/art/m1" } };

  it("reads a place's first photo once, and again after the viewer changes", async () => {
    fetchSourceItems.mockResolvedValue([photo]);
    expect(await placeCover("lib-p", "p1")).toBe("/art/m1");
    expect(await placeCover("lib-p", "p1")).toBe("/art/m1");
    expect(fetchSourceItems).toHaveBeenCalledTimes(1);
    expect(fetchSourceItems).toHaveBeenCalledWith({
      kind: "entity-media",
      libraryID: "lib-p",
      entityID: "p1",
      fieldFilters: null,
      limit: 1,
      offset: 0,
    });
    clearViewerCache();
    fetchSourceItems.mockResolvedValue([]);
    expect(await placeCover("lib-p", "p1")).toBe("");
    expect(fetchSourceItems).toHaveBeenCalledTimes(2);
  });

  it("reads at most four covers at once", async () => {
    const releases: Array<() => void> = [];
    fetchSourceItems.mockImplementation(
      () => new Promise((resolve) => releases.push(() => resolve([photo]))),
    );
    const reads = Array.from({ length: 6 }, (_, i) => placeCover("lib-p", `q${i}`));
    await Promise.resolve();
    expect(fetchSourceItems).toHaveBeenCalledTimes(4);
    releases[0]?.();
    await vi.waitFor(() => expect(fetchSourceItems).toHaveBeenCalledTimes(5));
    for (const release of releases.slice(1)) release();
    await vi.waitFor(() => expect(fetchSourceItems).toHaveBeenCalledTimes(6));
    releases[5]?.();
    expect(await Promise.all(reads)).toEqual(Array(6).fill("/art/m1"));
  });

  it("forgets a failed read so the next view tries again", async () => {
    fetchSourceItems.mockRejectedValueOnce(new Error("offline")).mockResolvedValue([photo]);
    expect(await placeCover("lib-p", "r1")).toBe("");
    expect(await placeCover("lib-p", "r1")).toBe("/art/m1");
  });
});
