import { cleanup, render, screen } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { I18nProvider } from "@/lib/i18n";
import { SourceQuality } from "./SourceQuality";

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});
const item = { id: "sample", title: "Example", libraryID: "source", hasSpecs: true };
it("compares distinct inventories without starting playback", async () => {
  const read = vi.fn().mockResolvedValue(
    Response.json({
      id: item.id,
      versions: [
        {
          resolution: "4K",
          videoCodec: "hevc",
          hdr: "hdr10",
          audioTracks: [{ codec: "eac3", channels: 6 }],
        },
      ],
    }),
  );
  vi.stubGlobal("fetch", read);
  render(
    <I18nProvider initialLocale="en">
      <SourceQuality
        id="one"
        item={item}
        source="Development"
        version={{
          id: "one",
          label: "",
          resolution: "1080p",
          videoCodec: "h264",
          audioTracks: [],
          captionTracks: [],
        }}
      />
      <SourceQuality id="two" item={item} source="Production" />
    </I18nProvider>,
  );
  expect(await screen.findByText("4K · HEVC · HDR10 · Dolby Digital Plus 5.1")).toBeTruthy();
  expect(screen.getByText("1080p · H.264")).toBeTruthy();
  expect(read.mock.calls.map(([path]) => path)).toEqual(["/circles/specs/sample"]);
});
it("rejects a different item's inventory", async () => {
  vi.stubGlobal(
    "fetch",
    vi.fn().mockResolvedValue(Response.json({ id: "wrong", versions: [{ resolution: "4K" }] })),
  );
  render(
    <I18nProvider initialLocale="en">
      <SourceQuality id="two" item={item} source="Production" />
    </I18nProvider>,
  );
  expect(await screen.findByText("Specs unavailable")).toBeTruthy();
});
