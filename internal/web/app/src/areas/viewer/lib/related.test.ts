import { afterEach, describe, expect, it, vi } from "vitest";
import type { MediaCredit, SourceItem } from "@/lib/graphql/types";
import {
  fetchRelatedAudioForItem,
  filterEligibleRelatedAudio,
  isEligibleRelatedAudio,
  moreWithLead,
} from "./related";

const credit = (entityID: string, archetype: string, role?: string): MediaCredit => ({
  entityID,
  title: entityID,
  kind: archetype,
  archetype,
  relation: "r",
  ...(role ? { attributes: { role } } : {}),
});

const item = (id: string, overrides: Partial<SourceItem> = {}): SourceItem => ({
  id,
  kind: "media",
  title: `Track ${id}`,
  mediaClass: "audio",
  ...overrides,
});

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("moreWithLead (CORE-2444)", () => {
  it("takes the first person credit in server order, across departments", () => {
    const credits = [
      credit("g1", "category"),
      credit("b", "person", "Directing"),
      credit("a", "person", "Acting"),
    ];
    expect(moreWithLead(credits)?.entityID).toBe("b");
  });

  it("is null without a person credit", () => {
    expect(moreWithLead([credit("g1", "category")])).toBeNull();
    expect(moreWithLead(undefined)).toBeNull();
  });
});

describe("related audio discovery (CORE-4702)", () => {
  it("accepts only unlocked non-playsAlone audio media other than currentID", () => {
    expect(isEligibleRelatedAudio(item("a1"), "now")).toBe(true);
    expect(isEligibleRelatedAudio(item("now"), "now")).toBe(false);
    expect(isEligibleRelatedAudio(item("v1", { mediaClass: "video" }), "now")).toBe(false);
    expect(isEligibleRelatedAudio(item("u1", { mediaClass: undefined }), "now")).toBe(false);
    expect(isEligibleRelatedAudio(item("l1", { locked: true }), "now")).toBe(false);
    expect(isEligibleRelatedAudio(item("p1", { playsAlone: true }), "now")).toBe(false);
    expect(isEligibleRelatedAudio(item("e1", { kind: "entity" }), "now")).toBe(false);
  });

  it("deduplicates across groups in priority order and respects limit", () => {
    const result = filterEligibleRelatedAudio(
      [
        [item("now"), item("a1"), item("v1", { mediaClass: "video" }), item("a2")],
        [item("a2"), item("a3"), item("a4")],
      ],
      "now",
      3,
    );
    expect(result.map((entry) => entry.id)).toEqual(["a1", "a2", "a3"]);
  });

  it("queries relatedMedia and lead person entity-media without mutations", async () => {
    const fetchMock = vi.fn(async (_path: string, init?: RequestInit) => {
      const body = JSON.parse(String(init?.body ?? "{}"));
      if (body.query.includes("relatedMedia(")) {
        return new Response(
          JSON.stringify({
            data: {
              relatedMedia: [item("now"), item("vid", { mediaClass: "video" }), item("rel-1")],
            },
          }),
        );
      }
      if (body.query.includes("sourceItems(")) {
        return new Response(
          JSON.stringify({
            data: {
              sourceItems: [
                item("rel-1"),
                item("locked-1", { locked: true }),
                item("lead-1", { byline: ["Lead Artist"] }),
              ],
            },
          }),
        );
      }
      throw new Error(`unexpected query: ${body.query}`);
    });
    vi.stubGlobal("fetch", fetchMock);

    const results = await fetchRelatedAudioForItem("now", [credit("artist-1", "person")]);
    expect(results.map((entry) => entry.id)).toEqual(["rel-1", "lead-1"]);
    expect(fetchMock).toHaveBeenCalledTimes(2);
    for (const [, init] of fetchMock.mock.calls) {
      const body = JSON.parse(String(init?.body ?? "{}"));
      expect(body.query).not.toMatch(/^\s*mutation\b/);
    }
  });

  it("keeps lead-credit results if relatedMedia fails, and throws when all reads fail", async () => {
    const partialFetch = vi.fn(async (_path: string, init?: RequestInit) => {
      const body = JSON.parse(String(init?.body ?? "{}"));
      if (body.query.includes("relatedMedia(")) {
        return new Response("boom", { status: 500 });
      }
      return new Response(JSON.stringify({ data: { sourceItems: [item("lead-1")] } }));
    });
    vi.stubGlobal("fetch", partialFetch);
    const partial = await fetchRelatedAudioForItem("now", [credit("artist-1", "person")]);
    expect(partial.map((entry) => entry.id)).toEqual(["lead-1"]);

    const failingFetch = vi.fn(async () => new Response("boom", { status: 500 }));
    vi.stubGlobal("fetch", failingFetch);
    await expect(fetchRelatedAudioForItem("now", undefined)).rejects.toThrow();
  });
});
