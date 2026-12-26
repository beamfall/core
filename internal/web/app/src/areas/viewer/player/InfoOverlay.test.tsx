import "@testing-library/jest-dom/vitest";
import { render, screen } from "@testing-library/react";
import type Hls from "hls.js";
import { describe, expect, it } from "vitest";
import type { MetadataAttribution } from "@/lib/graphql";
import { I18nProvider } from "@/lib/i18n";
import type { PlaybackInfo } from "../lib/playback";
import { InfoOverlay } from "./InfoOverlay";

function renderOverlay(metadataAttribution?: MetadataAttribution) {
  return render(
    <I18nProvider initialLocale="en">
      <InfoOverlay
        mediaTitle="Long Weekend"
        info={null}
        stream={null}
        manualRenditionID=""
        hlsActive={false}
        open
        onOpenChange={() => {}}
        metadataAttribution={metadataAttribution}
      />
    </I18nProvider>,
  );
}

describe("InfoOverlay metadata attribution (CORE-1126)", () => {
  it("renders an https attribution as a safe external link", async () => {
    renderOverlay({
      providerName: { en: "Fixture source" },
      text: { en: "Metadata provided by Fixture", fr: "Données fournies par Fixture" },
      url: "https://fixture.example.test/",
    });

    const link = await screen.findByRole("link", { name: "Metadata provided by Fixture" });
    expect(link).toHaveAttribute("href", "https://fixture.example.test/");
    expect(link).toHaveAttribute("target", "_blank");
    expect(link).toHaveAttribute("rel", "noopener noreferrer");
  });

  it("renders a non-https attribution as plain text without a link", async () => {
    renderOverlay({ text: { en: "Metadata provided by Fixture" }, url: "javascript:alert(1)" });

    expect(await screen.findByText("Metadata provided by Fixture")).toBeInTheDocument();
    expect(screen.queryByRole("link")).not.toBeInTheDocument();
  });

  it("renders nothing for an item without attribution", async () => {
    renderOverlay();
    // The dialog portals into a ref'd anchor, which mounts after the anchor attaches.
    expect(await screen.findByRole("heading", { name: "Long Weekend" })).toBeInTheDocument();

    expect(screen.queryByText(/Metadata provided by/)).not.toBeInTheDocument();
    expect(screen.queryByRole("link")).not.toBeInTheDocument();
  });
});

describe("InfoOverlay transcode reason labels (CORE-1853)", () => {
  function renderReason(reason: string) {
    return render(
      <I18nProvider initialLocale="en">
        <InfoOverlay
          mediaTitle="Long Weekend"
          info={{ decision: "transcode", reason } as PlaybackInfo}
          stream={null}
          manualRenditionID=""
          hlsActive={false}
          open
          onOpenChange={() => {}}
        />
      </I18nProvider>,
    );
  }

  it("labels the admin remote bitrate cap", async () => {
    renderReason("policy-bitrate-ceiling");
    expect(
      await screen.findByText(
        "The source is above the remote bitrate limit set for this server or profile.",
      ),
    ).toBeInTheDocument();
  });

  it("labels a Profile that disallows converting (CORE-2181)", async () => {
    renderReason("transcode-disallowed");
    expect(
      await screen.findByText("Converting is turned off for this profile."),
    ).toBeInTheDocument();
  });

  it("labels the viewer's own quality limit", async () => {
    renderReason("bitrate-ceiling");
    expect(
      await screen.findByText("The source is above the quality limit you chose."),
    ).toBeInTheDocument();
  });

  it("shows an unknown reason token verbatim", async () => {
    renderReason("something-new");
    expect(await screen.findByText("something-new")).toBeInTheDocument();
  });
});

describe("InfoOverlay codec detail (CORE-1686)", () => {
  it("reads codecs, bitrate and dropped frames from the playing HLS level and video", async () => {
    const video = {
      getVideoPlaybackQuality: () => ({ droppedVideoFrames: 12 }),
    } as unknown as HTMLVideoElement;
    const hls = {
      currentLevel: 0,
      levels: [{ videoCodec: "avc1.640028", audioCodec: "ac-3", bitrate: 6_000_000 }],
    } as unknown as Hls;
    const stream = { kind: "hls", url: "/h.m3u8", renditions: [{ id: "a", height: 1080 }] };
    render(
      <I18nProvider initialLocale="en">
        <InfoOverlay
          info={{ decision: "transcode", mediaClass: "video", streams: [stream] } as PlaybackInfo}
          stream={stream}
          manualRenditionID=""
          hlsActive
          videoRef={{ current: video }}
          hlsRef={{ current: hls }}
          open
          onOpenChange={() => {}}
        />
      </I18nProvider>,
    );

    await screen.findByText("Container");
    const value = (label: string) => screen.getByText(label).nextElementSibling?.textContent;
    expect(value("Container")).toBe("HLS");
    expect(value("Video codec")).toBe("H264");
    expect(value("Audio codec")).toBe("Dolby Digital");
    expect(value("Bitrate")).toBe("6.0 Mbps");
    expect(value("Dropped frames")).toBe("12");
  });
});
