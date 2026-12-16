import { act, renderHook, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { getExpectedProfile, graphql } from "@/lib/api";
import { setClientPref } from "@/lib/graphql/viewer";
import { changeBinding, encodeBinding, loadBindings, useProfileBindings } from "./circleBindings";

vi.mock("@/lib/api", () => ({
  getExpectedProfile: vi.fn(),
  getIdentityEpochSignal: () => undefined,
  graphql: vi.fn(),
}));
vi.mock("@/lib/graphql/viewer", () => ({ setClientPref: vi.fn() }));
const server = new Map<string, string>();
const ids = new Map([
  ["Development", "local"],
  ["Production", "peer-id"],
]);
const film = {
  id: "movies",
  name: "Movies",
  plugin: "demo",
  keys: ['["local","abc"]', '["peer-id","def"]'],
};
const storage = "circles.bindings.p";
const key = "circles.library.v1.movies";
const marker = "circles.library.v1.initialized";
const signal = new AbortController().signal;
const load = () => loadBindings("p", signal, ids);
beforeEach(() => {
  vi.resetAllMocks();
  server.clear();
  vi.mocked(getExpectedProfile).mockReturnValue("p");
  vi.mocked(graphql).mockImplementation(async () => ({
    clientPrefs: Array.from(server, ([key, value]) => ({ key, value })),
  }));
  vi.mocked(setClientPref).mockImplementation(async (key, value) => {
    expect(key).toBe("circles-library-v1");
    const { expected, changes } = JSON.parse(value) as {
      expected: Record<string, string>;
      changes: Record<string, string>;
    };
    const current = Object.fromEntries(
      [...server].filter(([k]) => k.startsWith("circles.library.v1.")),
    );
    if (JSON.stringify(expected) !== JSON.stringify(current))
      throw Error("circle_bindings_changed");
    for (const [k, v] of Object.entries(changes)) {
      if (v) server.set(k, v);
      else server.delete(k);
    }
    server.set(marker, "1");
    return { key };
  });
  localStorage.setItem(
    storage,
    JSON.stringify([{ ...film, keys: ['["Development","abc"]', '["Production","def"]'] }]),
  );
});
describe("merged library profile preferences", () => {
  it("leaves migration open when an empty device connects first", async () => {
    const old = localStorage.getItem(storage)!;
    localStorage.removeItem(storage);
    expect(await load()).toEqual([]);
    expect(setClientPref).not.toHaveBeenCalled();
    localStorage.setItem(storage, old);
    expect(await load()).toEqual([film]);
  });
  it("imports once and another browser can load without local state", async () => {
    expect(await load()).toEqual([film]);
    expect(JSON.parse(server.get(key)!)).toEqual({
      name: "Movies",
      pluginID: "demo",
      members: [
        { serverID: "local", libraryID: "abc" },
        { serverID: "peer-id", libraryID: "def" },
      ],
    });
    localStorage.removeItem(storage);
    expect(await load()).toEqual([film]);
    expect(setClientPref).toHaveBeenCalledTimes(1);
  });
  it("keeps an explicit empty set even with stale local settings", async () => {
    await load();
    await changeBinding("p", signal, film, undefined);
    expect(await load()).toEqual([]);
    expect(server.get(marker)).toBe("1");
  });
  it("ends migration when an empty browser explicitly creates and removes a group", async () => {
    const stale = localStorage.getItem(storage)!;
    localStorage.removeItem(storage);
    await changeBinding("p", signal, undefined, film);
    expect(server.get(marker)).toBe("1");
    await changeBinding("p", signal, film, undefined);
    localStorage.setItem(storage, stale);
    expect(await load()).toEqual([]);
  });
  it("refuses overlapping changes after both devices have read the original", async () => {
    await load();
    const results = await Promise.allSettled(
      ["First", "Second"].map((name) => changeBinding("p", signal, film, { ...film, name })),
    );
    expect(results.filter((r) => r.status === "fulfilled")).toHaveLength(1);
    expect(results.filter((r) => r.status === "rejected")).toHaveLength(1);
  });
  it("does not retry on an older server or send unrelated preferences", async () => {
    server.set("web.theme", "private");
    vi.mocked(setClientPref).mockRejectedValueOnce(Error("preference key must be namespaced"));
    await expect(load()).rejects.toThrow("namespaced");
    expect(setClientPref).toHaveBeenCalledTimes(1);
    expect(vi.mocked(setClientPref).mock.calls[0][1]).not.toContain("private");
    expect(server.has(marker)).toBe(false);
    expect(localStorage.getItem(storage)).not.toBeNull();
  });
  it("never seeds over an unreadable profile", async () => {
    vi.mocked(graphql).mockRejectedValueOnce(Error("offline"));
    await expect(load()).rejects.toThrow("offline");
    expect(setClientPref).not.toHaveBeenCalled();
  });
  it("resumes an interrupted import, preserving existing records", async () => {
    server.set(key, encodeBinding({ ...film, name: "Server" }));
    vi.mocked(setClientPref).mockRejectedValueOnce(Error("offline"));
    await expect(load()).rejects.toThrow();
    expect(server.has(marker)).toBe(false);
    expect((await load())[0].name).toBe("Server");
  });
  it("detects a profile change between reading and writing", async () => {
    vi.mocked(getExpectedProfile).mockReturnValueOnce("p").mockReturnValue("another");
    await expect(load()).rejects.toMatchObject({ name: "AbortError" });
    expect(setClientPref).not.toHaveBeenCalled();
  });
  it("preserves unrelated edits and refuses stale saves", async () => {
    await load();
    const other = { ...film, id: "second", name: "Second" };
    await changeBinding("p", signal, undefined, other);
    await changeBinding("p", signal, film, { ...film, name: "Renamed" });
    await expect(changeBinding("p", signal, film, undefined)).rejects.toThrow(/changed/);
    expect((await load()).map((b) => b.name)).toEqual(["Renamed", "Second"]);
  });
  it("rejects invalid IDs, duplicate members and oversize encoded data", () => {
    expect(() => encodeBinding({ ...film, id: "../other" })).toThrow();
    expect(() => encodeBinding({ ...film, keys: [film.keys[0], film.keys[0]] })).toThrow();
    expect(() =>
      encodeBinding({
        ...film,
        keys: [film.keys[0], JSON.stringify(["remote", "文".repeat(1400)])],
      }),
    ).toThrow(RangeError);
  });
});

it("shares a pending legacy import with overlapping refreshes and allows later reads", async () => {
  const { result, unmount } = renderHook(() => useProfileBindings("p", ids));
  try {
    expect(graphql).toHaveBeenCalledTimes(1);
    act(() => {
      window.dispatchEvent(new Event("focus"));
      void result.current.reloadBindings();
    });
    await waitFor(() => expect(result.current.bindingState).toBe("ready"));
    expect(result.current.bindings).toEqual([film]);
    expect(setClientPref).toHaveBeenCalledTimes(1);
    const reads = vi.mocked(graphql).mock.calls.length;
    await act(async () => {
      await result.current.reloadBindings();
    });
    expect(graphql).toHaveBeenCalledTimes(reads + 1);
  } finally {
    unmount();
  }
});
