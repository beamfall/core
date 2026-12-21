import { describe, expect, it } from "vitest";
import type { SourceItem } from "@/lib/graphql/types";
import { channelItems } from "./LibraryChannelsPage";

describe("Library Channels", () => {
  it("keeps only authorized timed audio and video from the chosen library in feed order", () => {
    const item: SourceItem = {
      id: "one",
      kind: "media",
      libraryID: "library",
      title: "One",
      mediaClass: "video",
      durationSeconds: 30,
    };
    expect(
      channelItems(
        [
          item,
          { ...item, locked: true },
          { ...item, libraryID: "other" },
          { ...item, kind: "entity" },
          { ...item, durationSeconds: 0 },
          { ...item, durationSeconds: undefined },
          { ...item, mediaClass: "image" },
          { ...item, mediaClass: "audio", id: "two", title: "Two" },
        ],
        "library",
      ),
    ).toEqual([
      { id: "one", title: "One", duration: 30 },
      { id: "two", title: "Two", duration: 30 },
    ]);
  });
});
