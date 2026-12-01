import { beforeEach, expect, it, vi } from "vitest";
import { graphql } from "@/lib/api";
import { fetchLiveSchedule, fetchLiveSources } from "./live";

vi.mock("@/lib/api", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/api")>()),
  graphql: vi.fn(),
}));

beforeEach(() => vi.mocked(graphql).mockReset());

it("reads the lineup by Library, with an optional instant", async () => {
  vi.mocked(graphql).mockResolvedValue({ liveSources: null });
  await expect(fetchLiveSources("tv")).resolves.toEqual([]);
  expect(vi.mocked(graphql).mock.calls[0][1]).toEqual({ libraryID: "tv" });
  await fetchLiveSources("tv", { at: new Date("2026-11-30T20:00:00.123Z") });
  expect(vi.mocked(graphql).mock.calls[1][1]).toEqual({
    libraryID: "tv",
    at: "2026-11-30T20:00:00Z",
  });
  expect(vi.mocked(graphql).mock.calls[1][3]).toEqual({ adminUnlock: false });
});

it("reads a guide window as RFC 3339 bounds", async () => {
  vi.mocked(graphql).mockResolvedValue({
    liveSchedule: { from: "a", to: "b", slots: null, truncated: true },
  });
  const schedule = await fetchLiveSchedule({
    libraryID: "tv",
    from: new Date("2026-11-30T19:30:00Z"),
    to: new Date("2026-11-30T23:30:00Z"),
    limit: 5000,
  });
  expect(schedule).toEqual({ from: "a", to: "b", slots: [], truncated: true });
  const [query, variables] = vi.mocked(graphql).mock.calls[0];
  expect(query).toContain("liveSchedule(");
  expect(variables).toEqual({
    libraryID: "tv",
    from: "2026-11-30T19:30:00Z",
    to: "2026-11-30T23:30:00Z",
    limit: 5000,
  });
});
