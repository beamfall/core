import { afterEach, describe, expect, it } from "vitest";
import {
  clearPhotoCullDevice,
  clearPhotoCullLibrary,
  clearPhotoCullProfile,
  clearPhotoCullScope,
  notePhotoCullIdentity,
  PHOTO_CULL_MAX_FLAGS,
  PHOTO_CULL_PREFIX,
  PhotoCullFlagStore,
  type PhotoCullScope,
  photoCullIndexKey,
  photoCullLibraryCounts,
  photoCullRecordKey,
} from "./photoCullStore";
import { clearViewerCache } from "./viewerCache";

/** A Storage whose writes can be made to fail like a full quota. */
class TestStorage implements Storage {
  readonly data = new Map<string, string>();
  full = false;
  unreadable = false;
  get length() {
    return this.data.size;
  }
  clear() {
    this.data.clear();
  }
  getItem(key: string) {
    if (this.unreadable) throw new DOMException("denied", "SecurityError");
    return this.data.get(key) ?? null;
  }
  key(index: number) {
    return [...this.data.keys()][index] ?? null;
  }
  removeItem(key: string) {
    this.data.delete(key);
  }
  setItem(key: string, value: string) {
    if (this.full) throw new DOMException("full", "QuotaExceededError");
    this.data.set(key, value);
  }
}

const SERVER = "https://home.example/";
const scope = (over: Partial<PhotoCullScope> = {}): PhotoCullScope => ({
  server: SERVER,
  profileID: "p1",
  libraryID: "lib1",
  revealed: false,
  ...over,
});

afterEach(() => {
  clearPhotoCullDevice(null);
});

describe("photo cull flag store", () => {
  it("round-trips flags across store instances and clears with null", () => {
    const storage = new TestStorage();
    const first = new PhotoCullFlagStore(scope(), storage);
    expect(first.set("m1", "pick")).toBe("ok");
    expect(first.set("m2", "reject")).toBe("ok");
    const second = new PhotoCullFlagStore(scope(), storage);
    expect(second.get("m1")).toBe("pick");
    expect(second.get("m2")).toBe("reject");
    second.set("m1", null);
    expect(new PhotoCullFlagStore(scope(), storage).get("m1")).toBeUndefined();
    expect(second.notKept).toBe("");
  });

  it("isolates Profiles, Libraries and servers", () => {
    const storage = new TestStorage();
    new PhotoCullFlagStore(scope(), storage).set("m1", "pick");
    expect(new PhotoCullFlagStore(scope({ profileID: "p2" }), storage).get("m1")).toBeUndefined();
    expect(new PhotoCullFlagStore(scope({ libraryID: "lib2" }), storage).get("m1")).toBeUndefined();
    expect(
      new PhotoCullFlagStore(scope({ server: "https://other.example/" }), storage).get("m1"),
    ).toBeUndefined();
  });

  it("escapes key segments so a dotted ID cannot collide with another scope", () => {
    expect(photoCullRecordKey(SERVER, "a.b", "c")).not.toBe(photoCullRecordKey(SERVER, "a", "b.c"));
    expect(photoCullRecordKey(SERVER, "p", "l").startsWith(PHOTO_CULL_PREFIX)).toBe(true);
  });

  it.each([
    "not json",
    JSON.stringify({ v: 2, flags: {} }),
    JSON.stringify({ v: 1, flags: { m1: "maybe" } }),
    JSON.stringify({ v: 1, flags: [] }),
  ])("discards a corrupt record %s", (raw) => {
    const storage = new TestStorage();
    storage.setItem(photoCullRecordKey(SERVER, "p1", "lib1"), raw);
    const store = new PhotoCullFlagStore(scope(), storage);
    expect(store.discarded).toBe(true);
    expect(store.size).toBe(0);
    expect(storage.getItem(photoCullRecordKey(SERVER, "p1", "lib1"))).toBeNull();
  });

  it("keeps flags in memory when storage is blocked or full", () => {
    const blocked = new PhotoCullFlagStore(scope(), null);
    expect(blocked.notKept).toBe("unavailable");
    blocked.set("m1", "pick");
    expect(blocked.get("m1")).toBe("pick");

    const storage = new TestStorage();
    storage.full = true;
    const full = new PhotoCullFlagStore(scope({ libraryID: "lib9" }), storage);
    expect(full.set("m1", "reject")).toBe("ok");
    expect(full.notKept).toBe("unavailable");
    expect(full.get("m1")).toBe("reject");
    expect(storage.length).toBe(0);
  });

  it("never writes a Revealed session's flags and drops them at an identity change", () => {
    const storage = new TestStorage();
    const revealed = new PhotoCullFlagStore(scope({ revealed: true }), storage);
    expect(revealed.notKept).toBe("revealed");
    revealed.set("restricted", "pick");
    expect(storage.length).toBe(0);
    expect(new PhotoCullFlagStore(scope({ revealed: true }), storage).get("restricted")).toBe(
      "pick",
    );
    expect(new PhotoCullFlagStore(scope(), storage).get("restricted")).toBeUndefined();
    notePhotoCullIdentity({ profileID: "p1", revealed: true });
    notePhotoCullIdentity({ profileID: "p1", revealed: false });
    expect(
      new PhotoCullFlagStore(scope({ revealed: true }), storage).get("restricted"),
    ).toBeUndefined();
  });

  it("keeps in-memory flags across a viewer-cache clear that leaves the identity unchanged", () => {
    notePhotoCullIdentity({ profileID: "p1", revealed: false });
    new PhotoCullFlagStore(scope(), null).set("m1", "pick");
    // An admin edit or a refused request clears the viewer cache; the signed-in identity stays.
    clearViewerCache();
    notePhotoCullIdentity({ profileID: "p1", revealed: false });
    expect(new PhotoCullFlagStore(scope(), null).get("m1")).toBe("pick");
    notePhotoCullIdentity(null);
    expect(new PhotoCullFlagStore(scope(), null).get("m1")).toBeUndefined();
  });

  it("refuses a new flag past the bound without dropping one", () => {
    const storage = new TestStorage();
    const flags = Object.fromEntries(
      Array.from({ length: PHOTO_CULL_MAX_FLAGS }, (_, i) => [`m${i}`, "pick"]),
    );
    storage.setItem(photoCullRecordKey(SERVER, "p1", "lib1"), JSON.stringify({ v: 1, flags }));
    const store = new PhotoCullFlagStore(scope(), storage);
    expect(store.set("new", "pick")).toBe("limit");
    expect(store.set("m0", "reject")).toBe("ok");
    expect(store.size).toBe(PHOTO_CULL_MAX_FLAGS);
  });
});

describe("photo cull stores in two tabs", () => {
  const stored = (storage: TestStorage) =>
    JSON.parse(storage.getItem(photoCullRecordKey(SERVER, "p1", "lib1")) ?? "null")?.flags ?? null;

  it("a stale tab does not restore flags another tab reset", () => {
    const storage = new TestStorage();
    const first = new PhotoCullFlagStore(scope(), storage);
    first.set("m1", "pick");
    first.set("m2", "reject");
    const stale = new PhotoCullFlagStore(scope(), storage);
    expect(clearPhotoCullLibrary(SERVER, "p1", "lib1", storage)).toBe(2);
    expect(stale.set("m3", "pick")).toBe("ok");
    expect(stored(storage)).toEqual({ m3: "pick" });
    expect(stale.get("m1")).toBeUndefined();
    expect(photoCullLibraryCounts(SERVER, "p1", storage)).toEqual([
      { libraryID: "lib1", count: 1 },
    ]);
  });

  it("keeps the flags it loaded when storage becomes unreadable between edits", () => {
    const storage = new TestStorage();
    const store = new PhotoCullFlagStore(scope(), storage);
    store.set("m1", "pick");
    store.set("m2", "reject");
    storage.unreadable = true;
    storage.full = true;
    store.set("m3", "pick");
    expect(store.get("m1")).toBe("pick");
    expect(store.get("m2")).toBe("reject");
    expect(store.get("m3")).toBe("pick");
    expect(store.size).toBe(3);
  });

  it("keeps another tab's flag when this tab writes", () => {
    const storage = new TestStorage();
    const left = new PhotoCullFlagStore(scope(), storage);
    const right = new PhotoCullFlagStore(scope(), storage);
    left.set("m1", "pick");
    right.set("m2", "reject");
    expect(stored(storage)).toEqual({ m1: "pick", m2: "reject" });
    left.set("m2", null);
    expect(stored(storage)).toEqual({ m1: "pick" });
  });

  it("refreshes an open store when another tab changes its record or clears storage", () => {
    const storage = new TestStorage();
    const left = new PhotoCullFlagStore(scope(), storage);
    const right = new PhotoCullFlagStore(scope(), storage);
    const other = new PhotoCullFlagStore(scope({ libraryID: "lib2" }), storage);
    let changes = 0;
    const stop = right.subscribe(() => {
      changes += 1;
    });
    left.set("m1", "pick");
    other.set("m9", "pick");
    window.dispatchEvent(
      new StorageEvent("storage", { key: photoCullRecordKey(SERVER, "p1", "lib2") }),
    );
    expect(changes).toBe(0);
    window.dispatchEvent(
      new StorageEvent("storage", { key: photoCullRecordKey(SERVER, "p1", "lib1") }),
    );
    expect(changes).toBe(1);
    expect(right.get("m1")).toBe("pick");
    storage.clear();
    window.dispatchEvent(new StorageEvent("storage", { key: null }));
    expect(changes).toBe(2);
    expect(right.get("m1")).toBeUndefined();
    stop();
    left.set("m2", "reject");
    window.dispatchEvent(
      new StorageEvent("storage", { key: photoCullRecordKey(SERVER, "p1", "lib1") }),
    );
    expect(changes).toBe(2);
    expect(right.get("m2")).toBeUndefined();
  });
});

describe("photo cull resets", () => {
  function seeded() {
    const storage = new TestStorage();
    new PhotoCullFlagStore(scope(), storage).set("m1", "pick");
    const lib2 = new PhotoCullFlagStore(scope({ libraryID: "lib2" }), storage);
    lib2.set("m2", "pick");
    lib2.set("m3", "reject");
    new PhotoCullFlagStore(scope({ profileID: "p2" }), storage).set("m1", "reject");
    storage.setItem("beamfall.prefs.other", "kept");
    return storage;
  }

  it("lists the Profile's Libraries with counts", () => {
    expect(photoCullLibraryCounts(SERVER, "p1", seeded())).toEqual([
      { libraryID: "lib1", count: 1 },
      { libraryID: "lib2", count: 2 },
    ]);
  });

  it("clears one Library and nothing else", () => {
    const storage = seeded();
    expect(clearPhotoCullLibrary(SERVER, "p1", "lib1", storage)).toBe(1);
    expect(new PhotoCullFlagStore(scope(), storage).get("m1")).toBeUndefined();
    expect(new PhotoCullFlagStore(scope({ libraryID: "lib2" }), storage).size).toBe(2);
    expect(new PhotoCullFlagStore(scope({ profileID: "p2" }), storage).get("m1")).toBe("reject");
    expect(storage.getItem("beamfall.prefs.other")).toBe("kept");
  });

  it("clears every Library of one Profile only", () => {
    const storage = seeded();
    expect(clearPhotoCullProfile(SERVER, "p1", storage)).toBe(3);
    expect(photoCullLibraryCounts(SERVER, "p1", storage)).toEqual([]);
    expect(photoCullLibraryCounts(SERVER, "p2", storage)).toEqual([
      { libraryID: "lib1", count: 1 },
    ]);
  });

  it("lists and clears a record whose index entry was never written", () => {
    const storage = seeded();
    // The record was saved, then the index write failed on a full quota; the page reloaded.
    const orphan = photoCullRecordKey(SERVER, "p1", "lib.3");
    storage.setItem(orphan, JSON.stringify({ v: 1, flags: { m7: "pick", m8: "reject" } }));
    expect(photoCullLibraryCounts(SERVER, "p1", storage)).toEqual([
      { libraryID: "lib1", count: 1 },
      { libraryID: "lib2", count: 2 },
      { libraryID: "lib.3", count: 2 },
    ]);
    expect(photoCullLibraryCounts(SERVER, "p2", storage)).toEqual([
      { libraryID: "lib1", count: 1 },
    ]);
    expect(clearPhotoCullLibrary(SERVER, "p1", "lib.3", storage)).toBe(2);
    expect(storage.getItem(orphan)).toBeNull();
    expect(photoCullLibraryCounts(SERVER, "p1", storage)).toEqual([
      { libraryID: "lib1", count: 1 },
      { libraryID: "lib2", count: 2 },
    ]);
  });

  it("counts flags held in memory once, alongside stored ones", () => {
    const storage = seeded();
    // lib1 fell back to memory after a full quota, holding m1 again plus m4.
    storage.full = true;
    const full = new PhotoCullFlagStore(scope(), storage);
    full.set("m4", "pick");
    expect(full.notKept).toBe("unavailable");
    storage.full = false;
    new PhotoCullFlagStore(scope({ revealed: true }), storage).set("r1", "pick");
    expect(clearPhotoCullLibrary(SERVER, "p1", "lib1", storage)).toBe(3);
    expect(new PhotoCullFlagStore(scope(), storage).size).toBe(0);
    expect(new PhotoCullFlagStore(scope({ revealed: true }), storage).size).toBe(0);
  });

  it("lists Libraries with in-memory flags, counting each photo once", () => {
    const storage = seeded();
    storage.full = true;
    const full = new PhotoCullFlagStore(scope(), storage);
    full.set("m4", "pick");
    storage.full = false;
    new PhotoCullFlagStore(scope({ libraryID: "lib.3" }), null).set("m5", "pick");
    new PhotoCullFlagStore(scope({ libraryID: "lib2", revealed: true }), null).set("r1", "pick");
    expect(photoCullLibraryCounts(SERVER, "p1", storage)).toEqual([
      { libraryID: "lib1", count: 2 },
      { libraryID: "lib2", count: 3 },
      { libraryID: "lib.3", count: 1 },
    ]);
    expect(photoCullLibraryCounts(SERVER, "p1", null)).toEqual([
      { libraryID: "lib1", count: 2 },
      { libraryID: "lib.3", count: 1 },
      { libraryID: "lib2", count: 1 },
    ]);
  });

  it("counts a blocked browser's in-memory flags", () => {
    new PhotoCullFlagStore(scope(), null).set("m1", "pick");
    new PhotoCullFlagStore(scope({ libraryID: "lib2" }), null).set("m2", "pick");
    new PhotoCullFlagStore(scope({ revealed: true }), null).set("r1", "reject");
    expect(clearPhotoCullLibrary(SERVER, "p1", "lib2", null)).toBe(1);
    expect(clearPhotoCullProfile(SERVER, "p1", null)).toBe(2);
    expect(new PhotoCullFlagStore(scope(), null).size).toBe(0);
  });

  it("a Revealed view's reset clears only its own flags, never the kept record", () => {
    const storage = seeded();
    new PhotoCullFlagStore(scope({ revealed: true }), storage).set("r1", "pick");
    expect(clearPhotoCullScope(scope({ revealed: true }), storage)).toBe(1);
    expect(new PhotoCullFlagStore(scope({ revealed: true }), storage).size).toBe(0);
    expect(new PhotoCullFlagStore(scope(), storage).get("m1")).toBe("pick");
    expect(photoCullLibraryCounts(SERVER, "p1", storage)).toHaveLength(2);
  });

  it("a plain view's reset leaves a Revealed session's flags alone", () => {
    const storage = seeded();
    new PhotoCullFlagStore(scope({ revealed: true }), storage).set("r1", "pick");
    expect(clearPhotoCullScope(scope(), storage)).toBe(1);
    expect(new PhotoCullFlagStore(scope(), storage).size).toBe(0);
    expect(new PhotoCullFlagStore(scope({ revealed: true }), storage).get("r1")).toBe("pick");
  });

  it("device removal leaves no culling record and keeps other storage", () => {
    const storage = seeded();
    clearPhotoCullDevice(storage);
    expect([...storage.data.keys()].sort()).toEqual([
      "beamfall.photoCull.v1.cleared",
      "beamfall.prefs.other",
    ]);
  });

  it("a tab open before another tab signed out does not write its record back", () => {
    const storage = seeded();
    const stale = new PhotoCullFlagStore(scope(), storage);
    clearPhotoCullDevice(storage);
    expect(stale.set("m3", "pick")).toBe("ok");
    expect(stale.get("m3")).toBe("pick");
    expect(stale.notKept).toBe("unavailable");
    expect(storage.getItem(photoCullRecordKey(SERVER, "p1", "lib1"))).toBeNull();
    expect(storage.getItem(photoCullIndexKey(SERVER, "p1"))).toBeNull();
    // A store opened after the sign-out (the next page) keeps flags as usual.
    const fresh = new PhotoCullFlagStore(scope({ libraryID: "lib9" }), storage);
    fresh.set("n1", "reject");
    expect(fresh.notKept).toBe("");
    expect(storage.getItem(photoCullRecordKey(SERVER, "p1", "lib9"))).toContain("n1");
  });
});
