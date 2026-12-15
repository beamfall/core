import "@testing-library/jest-dom/vitest";
import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import { act, cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { MemoryRouter, useLocation, useNavigate } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { fetchEntity, fetchItemState, setWatched } from "@/lib/graphql";
import type { SourceItem } from "@/lib/graphql/types";
import { I18nProvider } from "@/lib/i18n";
import { clearViewerCache, readViewerCache } from "@/lib/viewerCache";
import { STRINGS } from "@/strings";
import * as artworkCache from "../lib/artworkCache";
import { groupByContainer } from "../lib/containerGroups";
import { readEntityPreview } from "../lib/entityPreview";
import { fetchMedia, mediaDetailCacheKey } from "../lib/mediaDetail";
import { fetchPreviewInfo } from "../lib/playback";
import { resetSpoilerGuardForTest } from "../lib/spoilerGuard";
import { readPlayerNavState } from "../lib/watchQueue";
import { preloadPlayer } from "../player/preload";
import { DETAIL_PREFETCH_DELAY_MS, MediaItemCard, PREVIEW_DWELL_MS } from "./MediaItemCard";

vi.mock("@/lib/graphql", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/graphql")>()),
  fetchEntity: vi.fn(),
  fetchMutes: vi.fn(async () => []),
  setMute: vi.fn(async () => undefined),
  clearMute: vi.fn(async () => undefined),
  clearAllMutes: vi.fn(async () => 0),
  fetchItemState: vi.fn(),
  fetchClientPrefs: vi.fn(async () => []),
  setWatched: vi.fn(),
}));

vi.mock("../lib/mediaDetail", async (importOriginal) => ({
  ...(await importOriginal<typeof import("../lib/mediaDetail")>()),
  fetchMedia: vi.fn(async () => ({ favorited: false })),
}));

vi.mock("../lib/playback", () => ({
  fetchPreviewInfo: vi.fn(),
}));

vi.mock("@/lib/session", () => ({
  useViewerIdentity: () => "viewer-1",
}));

vi.mock("@/lib/sessionContext", () => ({
  useManifest: () => ({
    libraries: [
      { id: "lib-clips", pluginID: "homevideo" },
      { id: "lib-films", pluginID: "filmtv" },
    ],
  }),
}));

vi.mock("../player/preload", () => ({
  preloadPlayer: vi.fn(),
}));

let playSpy: ReturnType<typeof vi.spyOn>;
let pauseSpy: ReturnType<typeof vi.spyOn>;
let loadSpy: ReturnType<typeof vi.spyOn>;

beforeEach(() => {
  vi.useFakeTimers();
  installMatchMedia();
  vi.mocked(fetchPreviewInfo).mockReset();
  vi.mocked(fetchMedia)
    .mockReset()
    .mockResolvedValue({ id: "media-alpha", title: "Alpha", favorited: false } as never);
  vi.mocked(fetchEntity).mockReset().mockResolvedValue(null);
  vi.mocked(fetchItemState).mockReset();
  vi.mocked(setWatched).mockReset();
  vi.mocked(fetchItemState).mockResolvedValue({
    id: "media-alpha",
    kind: "media",
    watched: false,
    watchlisted: false,
    rating: 0,
  });
  vi.mocked(preloadPlayer).mockReset();
  vi.mocked(fetchPreviewInfo).mockResolvedValue({
    assets: { previewClip: "/api/media/assets/token/preview.mp4" },
  });
  playSpy = vi
    .spyOn(HTMLMediaElement.prototype, "play")
    .mockImplementation(() => Promise.resolve());
  pauseSpy = vi.spyOn(HTMLMediaElement.prototype, "pause").mockImplementation(() => {});
  loadSpy = vi.spyOn(HTMLMediaElement.prototype, "load").mockImplementation(() => {});
});

afterEach(() => {
  cleanup();
  clearViewerCache();
  resetSpoilerGuardForTest();
  vi.useRealTimers();
  vi.restoreAllMocks();
});

describe("MediaItemCard spoiler guard (CORE-3057)", () => {
  const show = { id: "show-1", title: "Show", artwork: { poster: "/art/show.jpg" } };

  it("draws an unplayed child with its container's poster and never previews it", async () => {
    const { container } = renderCard({
      mediaClass: "video",
      container: show,
      artworkSlots: { thumb: "/art/still.jpg" },
    });
    const image = container.querySelector("img");
    expect(image?.getAttribute("src")).toContain("show.jpg");
    expect(container.innerHTML).not.toContain("still.jpg");
    fireEvent.pointerEnter(screen.getByRole("link", { name: /Alpha/ }), {
      pointerType: "mouse",
    });
    await advancePreviewTimers(PREVIEW_DWELL_MS + 50);
    expect(fetchPreviewInfo).not.toHaveBeenCalled();
    expect(previewVideo(container)).toBeNull();
  });

  it("draws a played child with its own art", () => {
    const { container } = renderCard({
      mediaClass: "video",
      container: show,
      artworkSlots: { thumb: "/art/still.jpg" },
      engagement: { positionSeconds: 60 },
    });
    expect(container.innerHTML).not.toContain("show.jpg");
  });

  it("hides an unplayed child's summary and keeps its title", () => {
    renderCard({ mediaClass: "video", container: show, summary: "Everyone was a ghost." });
    expect(screen.queryByText(/Everyone was a ghost/)).toBeNull();
    expect(screen.getAllByText("Alpha").length).toBeGreaterThan(0);
  });

  it("reveals a child from its art only once the Profile's prefs load", async () => {
    vi.useRealTimers();
    const { container } = render(
      <I18nProvider initialLocale="en">
        <MemoryRouter>
          <MediaItemCard item={baseItem({ mediaClass: "video", container: show })} showPlayButton />
        </MemoryRouter>
      </I18nProvider>,
    );
    const reveal = screen.getByRole("button", { name: "Show details for Alpha" });
    expect(reveal).toBeDisabled();
    await waitFor(() => expect(reveal).toBeEnabled());
    const art = container.querySelector("img")?.parentElement;
    if (!art) throw new Error("card art missing");
    fireEvent.click(art);
    await waitFor(() => expect(container.innerHTML).toContain("poster-alpha.jpg"));
    expect(container.innerHTML).not.toContain("show.jpg");
    expect(screen.getByText(/First item/)).toBeInTheDocument();
    expect(reveal).toHaveAttribute("aria-pressed", "true");
  });
});

describe("MediaItemCard preview clip behavior", () => {
  it("starts preview playback only after the hover dwell delay", async () => {
    const { container } = renderCard();
    const card = screen.getByRole("link", { name: /^Alpha/ });

    fireEvent.pointerEnter(card, { pointerType: "mouse" });
    await advancePreviewTimers(PREVIEW_DWELL_MS - 1);

    expect(previewVideo(container)).toBeNull();
    expect(fetchPreviewInfo).not.toHaveBeenCalled();
    expect(playSpy).not.toHaveBeenCalled();

    await advancePreviewTimers(1);

    expect(fetchPreviewInfo).toHaveBeenCalledWith("media-alpha");
    expect(previewVideo(container)).toHaveAttribute("src", "/api/media/assets/token/preview.mp4");
    const video = previewVideo(container);
    expect(video).toHaveProperty("muted", true);
    expect(video).toHaveProperty("loop", true);
    expect(playSpy).toHaveBeenCalledTimes(1);
  });

  it("cancels the preview when hover leaves before dwell completes", async () => {
    const { container } = renderCard();
    const card = screen.getByRole("link", { name: /^Alpha/ });

    fireEvent.pointerEnter(card, { pointerType: "mouse" });
    await advancePreviewTimers(PREVIEW_DWELL_MS - 1);
    fireEvent.pointerLeave(card);
    await advancePreviewTimers(PREVIEW_DWELL_MS);

    expect(previewVideo(container)).toBeNull();
    expect(fetchPreviewInfo).not.toHaveBeenCalled();
    expect(playSpy).not.toHaveBeenCalled();
  });

  it("stops playback and removes the preview on pointer leave after playback starts", async () => {
    const { container } = renderCard();
    const card = screen.getByRole("link", { name: /^Alpha/ });

    fireEvent.pointerEnter(card, { pointerType: "mouse" });
    await advancePreviewTimers(PREVIEW_DWELL_MS);
    expect(previewVideo(container)).not.toBeNull();

    fireEvent.pointerLeave(card);

    expect(previewVideo(container)).toBeNull();
    expect(pauseSpy).toHaveBeenCalled();
    expect(loadSpy).toHaveBeenCalled();
  });

  it("starts preview playback on keyboard focus after the dwell delay", async () => {
    const { container } = renderCard();
    const card = screen.getByRole("link", { name: /^Alpha/ });

    fireEvent.focus(card);
    await advancePreviewTimers(PREVIEW_DWELL_MS - 1);

    expect(previewVideo(container)).toBeNull();
    expect(fetchPreviewInfo).not.toHaveBeenCalled();

    await advancePreviewTimers(1);

    expect(fetchPreviewInfo).toHaveBeenCalledWith("media-alpha");
    expect(previewVideo(container)).toHaveAttribute("src", "/api/media/assets/token/preview.mp4");
    expect(playSpy).toHaveBeenCalledTimes(1);

    fireEvent.blur(card);
    expect(previewVideo(container)).toBeNull();
  });

  it("does not start a keyboard-focus preview under reduced motion", async () => {
    installMatchMedia({ reducedMotion: true });
    const { container } = renderCard();

    fireEvent.focus(screen.getByRole("link", { name: /^Alpha/ }));
    await advancePreviewTimers(PREVIEW_DWELL_MS);

    expect(previewVideo(container)).toBeNull();
    expect(fetchPreviewInfo).not.toHaveBeenCalled();
  });

  it("stops playback on card blur and browser focus loss", async () => {
    const { container } = renderCard();
    const card = screen.getByRole("link", { name: /^Alpha/ });

    fireEvent.pointerEnter(card, { pointerType: "mouse" });
    await advancePreviewTimers(PREVIEW_DWELL_MS);
    expect(previewVideo(container)).not.toBeNull();

    fireEvent.blur(card);
    expect(previewVideo(container)).toBeNull();

    fireEvent.pointerEnter(card, { pointerType: "mouse" });
    await advancePreviewTimers(PREVIEW_DWELL_MS);
    expect(previewVideo(container)).not.toBeNull();

    fireEvent.blur(window);
    expect(previewVideo(container)).toBeNull();
  });

  it("stops playback on route changes", async () => {
    const { container } = render(
      <I18nProvider initialLocale="en">
        <MemoryRouter>
          <RouteChangeHarness />
        </MemoryRouter>
      </I18nProvider>,
    );
    const card = screen.getByRole("link", { name: /^Alpha/ });

    fireEvent.pointerEnter(card, { pointerType: "mouse" });
    await advancePreviewTimers(PREVIEW_DWELL_MS);
    expect(previewVideo(container)).not.toBeNull();

    fireEvent.click(screen.getByRole("button", { name: "Change route" }));

    expect(previewVideo(container)).toBeNull();
    expect(pauseSpy).toHaveBeenCalled();
    expect(loadSpy).toHaveBeenCalled();
  });

  it("never previews a film or TV card (CORE-0391)", async () => {
    const { container } = renderCard({ libraryID: "lib-films" });
    const card = screen.getByRole("link", { name: /^Alpha/ });

    fireEvent.pointerEnter(card, { pointerType: "mouse" });
    await advancePreviewTimers(PREVIEW_DWELL_MS + 50);
    fireEvent.pointerLeave(card);
    fireEvent.focus(card);
    await advancePreviewTimers(PREVIEW_DWELL_MS + 50);

    expect(fetchPreviewInfo).not.toHaveBeenCalled();
    expect(previewVideo(container)).toBeNull();
    expect(container.querySelector("img")).toHaveAttribute(
      "src",
      expect.stringContaining("/art/poster-alpha.jpg"),
    );
  });

  it("never previews a card whose Library cannot be told (CORE-0391)", async () => {
    const { container } = renderCard({ libraryID: "lib-unknown" });
    const card = screen.getByRole("link", { name: /^Alpha/ });

    fireEvent.pointerEnter(card, { pointerType: "mouse" });
    await advancePreviewTimers(PREVIEW_DWELL_MS + 50);

    expect(fetchPreviewInfo).not.toHaveBeenCalled();
    expect(previewVideo(container)).toBeNull();
  });

  it("falls back to thumbnail artwork when the preview asset is missing", async () => {
    vi.mocked(fetchPreviewInfo).mockResolvedValue({ assets: {} });
    const { container } = renderCard({
      artwork: undefined,
      artworkSlots: { thumb: "/art/thumb-alpha.jpg" },
    });
    const card = screen.getByRole("link", { name: /^Alpha/ });

    expect(container.querySelector("img")).toHaveAttribute(
      "src",
      "/art/thumb-alpha.jpg?bucket=w320",
    );

    fireEvent.pointerEnter(card, { pointerType: "mouse" });
    await advancePreviewTimers(PREVIEW_DWELL_MS);

    expect(fetchPreviewInfo).toHaveBeenCalledWith("media-alpha");
    expect(previewVideo(container)).toBeNull();
    expect(playSpy).not.toHaveBeenCalled();
  });

  it("keeps thumbnail-only behavior when reduced motion is preferred", async () => {
    installMatchMedia({ reducedMotion: true });
    const { container } = renderCard();

    fireEvent.pointerEnter(screen.getByRole("link", { name: /Alpha/ }), {
      pointerType: "mouse",
    });
    await advancePreviewTimers(PREVIEW_DWELL_MS);

    const img = container.querySelector("img");
    expect(img).toHaveAttribute("src", "/art/poster-alpha.jpg?bucket=w320");
    expect(img).toHaveAttribute(
      "srcset",
      "/art/poster-alpha.jpg?bucket=w320 320w, /art/poster-alpha.jpg?bucket=w640 640w",
    );
    expect(img).toHaveAttribute("sizes", "300px");
    expect(img).toHaveAttribute("decoding", "async");
    expect(img).toHaveAttribute("loading", "lazy");
    expect(previewVideo(container)).toBeNull();
    expect(fetchPreviewInfo).not.toHaveBeenCalled();
    expect(playSpy).not.toHaveBeenCalled();
  });

  it("keeps touch-only mobile behavior thumbnail-only", async () => {
    installMatchMedia({ finePointer: false });
    const { container } = renderCard();

    fireEvent.pointerEnter(screen.getByRole("link", { name: /Alpha/ }), {
      pointerType: "touch",
    });
    await advancePreviewTimers(PREVIEW_DWELL_MS);

    expect(previewVideo(container)).toBeNull();
    expect(fetchPreviewInfo).not.toHaveBeenCalled();
    expect(playSpy).not.toHaveBeenCalled();
  });

  it("cleans up timers and media state on unmount", async () => {
    const pending = renderCard();

    fireEvent.pointerEnter(screen.getByRole("link", { name: /Alpha/ }), {
      pointerType: "mouse",
    });
    pending.unmount();
    await advancePreviewTimers(PREVIEW_DWELL_MS);

    expect(playSpy).not.toHaveBeenCalled();

    const active = renderCard();
    fireEvent.pointerEnter(screen.getByRole("link", { name: /Alpha/ }), {
      pointerType: "mouse",
    });
    await advancePreviewTimers(PREVIEW_DWELL_MS);
    expect(playSpy).toHaveBeenCalledTimes(1);

    active.unmount();

    expect(pauseSpy).toHaveBeenCalledTimes(1);
  });
});

describe("MediaItemCard entity navigation", () => {
  it("carries the identity-bound entity preview into the entity page", () => {
    render(
      <I18nProvider initialLocale="en">
        <MemoryRouter>
          <MediaItemCard item={baseItem({ id: "e1", kind: "series", title: "Show" })} />
          <LocationState />
        </MemoryRouter>
      </I18nProvider>,
    );

    fireEvent.click(screen.getByRole("link", { name: /^Show/ }));

    expect(screen.getByTestId("path")).toHaveTextContent("/entity/e1");
    const state = JSON.parse(screen.getByTestId("state").textContent || "null");
    expect(readEntityPreview(state, "viewer-1", "e1")).toEqual({ title: "Show", kind: "series" });
    expect(readEntityPreview(state, "other", "e1")).toBeNull();
  });

  it("renders each navigating card as an anchor with an href, its menu button apart (CORE-2511)", () => {
    const { unmount } = renderCard({ id: "e1", kind: "entity", title: "Show" });
    const entity = screen.getByRole("link", { name: /^Show/ });
    expect(entity.tagName).toBe("A");
    expect(entity).toHaveAttribute("href", "/entity/e1");
    const menu = screen.getByRole("button", { name: "More actions for Show" });
    expect(entity.contains(menu)).toBe(false);
    unmount();

    renderCard();
    expect(screen.getByRole("link", { name: /^Alpha/ })).toHaveAttribute(
      "href",
      "/media/media-alpha",
    );
  });
});

describe("MediaItemCard play queue", () => {
  it("binds the queue it hands the player to the viewer identity (CORE-1143)", () => {
    const queue = [
      { id: "media-alpha", title: "Alpha" },
      { id: "media-beta", title: "Beta" },
    ];
    render(
      <I18nProvider initialLocale="en">
        <MemoryRouter>
          <MediaItemCard item={baseItem()} queue={queue} playOnActivate />
          <LocationState />
        </MemoryRouter>
      </I18nProvider>,
    );

    fireEvent.click(screen.getByRole("link", { name: /^Alpha/ }));

    expect(screen.getByTestId("path")).toHaveTextContent("/watch/media-alpha");
    const state = JSON.parse(screen.getByTestId("state").textContent || "null");
    expect(readPlayerNavState(state, "viewer-1").queue).toEqual(queue);
    expect(readPlayerNavState(state, "other").queue).toBeUndefined();
  });
});

describe("MediaItemCard player prefetch", () => {
  it("prefetches the player chunk on pointer enter, for any pointer type, without waiting for dwell", () => {
    renderCard();
    const card = screen.getByRole("link", { name: /^Alpha/ });

    fireEvent.pointerEnter(card, { pointerType: "touch" });

    expect(preloadPlayer).toHaveBeenCalledTimes(1);
  });

  it("prefetches the player chunk on keyboard focus", () => {
    renderCard();

    fireEvent.focus(screen.getByRole("link", { name: /^Alpha/ }));

    expect(preloadPlayer).toHaveBeenCalledTimes(1);
  });

  it("does not prefetch the player for a non-media card", () => {
    renderCard({ kind: "collection" });
    const card = screen.getByRole("link", { name: /^Alpha/ });

    fireEvent.pointerEnter(card, { pointerType: "mouse" });
    fireEvent.focus(card);

    expect(preloadPlayer).not.toHaveBeenCalled();
  });
});

describe("MediaItemCard detail intent prefetch", () => {
  it("prefetches media detail after the 90ms hover/focus intent delay and seeds viewerCache", async () => {
    renderCard({ libraryID: "lib-films" });
    const card = screen.getByRole("link", { name: /^Alpha/ });

    fireEvent.pointerEnter(card, { pointerType: "mouse" });
    await advancePreviewTimers(DETAIL_PREFETCH_DELAY_MS - 1);
    expect(fetchMedia).not.toHaveBeenCalled();

    await advancePreviewTimers(1);
    expect(fetchMedia).toHaveBeenCalledTimes(1);
    expect(fetchMedia).toHaveBeenCalledWith("media-alpha");
    expect(readViewerCache("viewer-1", mediaDetailCacheKey("media-alpha"))).toMatchObject({
      media: { id: "media-alpha", title: "Alpha" },
      fields: [],
    });

    // Already fresh in viewerCache: subsequent focus does not re-fetch.
    fireEvent.focus(card);
    await advancePreviewTimers(DETAIL_PREFETCH_DELAY_MS);
    expect(fetchMedia).toHaveBeenCalledTimes(1);
  });

  it("cancels media detail prefetch on pointer leave, blur, or unmount before 90ms", async () => {
    const view = renderCard({ libraryID: "lib-films" });
    const card = screen.getByRole("link", { name: /^Alpha/ });

    fireEvent.pointerEnter(card, { pointerType: "mouse" });
    await advancePreviewTimers(DETAIL_PREFETCH_DELAY_MS - 10);
    fireEvent.pointerLeave(card);
    await advancePreviewTimers(50);
    expect(fetchMedia).not.toHaveBeenCalled();

    fireEvent.focus(card);
    await advancePreviewTimers(DETAIL_PREFETCH_DELAY_MS - 10);
    fireEvent.blur(card);
    await advancePreviewTimers(50);
    expect(fetchMedia).not.toHaveBeenCalled();

    fireEvent.focus(card);
    view.unmount();
    await advancePreviewTimers(DETAIL_PREFETCH_DELAY_MS);
    expect(fetchMedia).not.toHaveBeenCalled();
  });

  it("prefetches entity detail after the 90ms intent delay for entity cards", async () => {
    vi.mocked(fetchEntity).mockResolvedValue({ id: "e1", kind: "Series", title: "Show" } as never);
    renderCard({ id: "e1", kind: "series", title: "Show" });
    const card = screen.getByRole("link", { name: /^Show/ });

    fireEvent.focus(card);
    await advancePreviewTimers(DETAIL_PREFETCH_DELAY_MS - 1);
    expect(fetchEntity).not.toHaveBeenCalled();

    await advancePreviewTimers(1);
    expect(fetchEntity).toHaveBeenCalledTimes(1);
    expect(fetchEntity).toHaveBeenCalledWith("e1");
    expect(readViewerCache("viewer-1", "entity:e1")).toEqual({
      id: "e1",
      kind: "Series",
      title: "Show",
    });
  });
});

describe("MediaItemCard placeholder glyph (CORE-1492)", () => {
  it("draws the plugin-declared icon for an artwork-less item (CORE-3336)", () => {
    const { container } = renderCard({
      artwork: undefined,
      mediaClass: "audio",
      placeholderIcon: "mic",
    });
    expect(container.querySelector('.bf-poster-glyph[data-glyph="mic"]')).not.toBeNull();
    expect(container.querySelector('.bf-poster-glyph[data-glyph="audio"]')).toBeNull();
  });

  it("falls back to the class glyph for an icon this build does not know (CORE-3336)", () => {
    const { container } = renderCard({
      artwork: undefined,
      mediaClass: "audio",
      placeholderIcon: "microphone",
    });
    expect(container.querySelector('.bf-poster-glyph[data-glyph="audio"]')).not.toBeNull();
  });

  it("draws the audio glyph for an artwork-less audio item", () => {
    const { container } = renderCard({ artwork: undefined, mediaClass: "audio" });
    expect(container.querySelector(".bf-poster img")).toBeNull();
    expect(container.querySelector('.bf-poster-glyph[data-glyph="audio"]')).not.toBeNull();
    expect(container.querySelector('.bf-poster-glyph[data-glyph="film"]')).toBeNull();
  });

  it("keeps the film glyph for an artwork-less video item", () => {
    const { container } = renderCard({ artwork: undefined, mediaClass: "video" });
    expect(container.querySelector('.bf-poster-glyph[data-glyph="film"]')).not.toBeNull();
    expect(container.querySelector('.bf-poster-glyph[data-glyph="audio"]')).toBeNull();
  });

  it("keeps the film glyph when the class is unknown", () => {
    const { container } = renderCard({ artwork: undefined });
    expect(container.querySelector('.bf-poster-glyph[data-glyph="film"]')).not.toBeNull();
  });

  it("shows artwork, not a glyph, when an audio item has artwork", () => {
    const { container } = renderCard({ mediaClass: "audio" });
    expect(container.querySelector(".bf-poster img")).not.toBeNull();
    expect(container.querySelector(".bf-poster-glyph")).toBeNull();
  });
});

describe("MediaItemCard grouped container card (CORE-2553)", () => {
  it("says the new count in the card's accessible name", () => {
    const show = { id: "show-1", title: "Fresh Meat" };
    const [card] = groupByContainer(
      [baseItem({ id: "e1", container: show }), baseItem({ id: "e2", container: show })],
      (count) => `${count} new`,
    );
    renderCard(card);
    expect(screen.getByRole("link", { name: /^Fresh Meat, 2 new/ })).toBeInTheDocument();
  });
});

describe("MediaItemCard art frame (CORE-2362)", () => {
  it("uses banner-only artwork in an intrinsic Home card frame", () => {
    const { container } = render(
      <I18nProvider initialLocale="en">
        <MemoryRouter>
          <MediaItemCard
            item={baseItem({ artwork: undefined, artworkSlots: { banner: "/art/banner.jpg" } })}
            intrinsicArtwork
          />
        </MemoryRouter>
      </I18nProvider>,
    );
    expect(container.querySelector(".bf-poster-intrinsic img")).toHaveAttribute(
      "src",
      "/art/banner.jpg?bucket=w320",
    );
  });

  it("frames an audio item's art square and names its byline", () => {
    const { container } = renderCard({ mediaClass: "audio", byline: ["Queen"], summary: "" });
    expect(container.querySelector(".bf-poster.bf-poster-square")).not.toBeNull();
    expect(container.querySelector(".bf-card-sub")).toHaveTextContent("Queen");
  });

  it("frames an Entity whose Media are all audio square", () => {
    const { container } = renderCard({ kind: "entity", mediaClass: "audio" });
    expect(container.querySelector(".bf-poster.bf-poster-square")).not.toBeNull();
  });

  it("shows an audio container's credited artist and release year without a detail lookup", () => {
    renderCard({
      id: "record-21",
      kind: "entity",
      title: "21",
      mediaClass: "audio",
      byline: ["Adele"],
      year: 2011,
      summary: "12 items",
    });
    expect(screen.getByText("Adele · 2011")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "21, Adele · 2011" })).toBeInTheDocument();
    expect(fetchEntity).not.toHaveBeenCalled();
  });

  it("keeps a video entity card's existing subtitle without a detail lookup", () => {
    renderCard({ kind: "entity", mediaClass: "video", summary: "Video collection" });
    expect(screen.getByText("Video collection")).toBeInTheDocument();
    expect(fetchEntity).not.toHaveBeenCalled();
  });

  it("keeps the 2:3 frame for video and for an unknown class", () => {
    for (const mediaClass of ["video", undefined]) {
      const { container, unmount } = renderCard({ mediaClass });
      expect(container.querySelector(".bf-poster")).not.toBeNull();
      expect(container.querySelector(".bf-poster-square")).toBeNull();
      unmount();
    }
  });

  it("styles the square frame 1:1 over the 2:3 poster rule", () => {
    const css = readFileSync(resolve(process.cwd(), "src/components/chrome/chrome.css"), "utf8");
    const poster = css.search(/\.bf-poster \{[^}]*aspect-ratio: 2 \/ 3;/);
    const square = css.search(/\.bf-poster\.bf-poster-square \{\s*aspect-ratio: 1 \/ 1;/);
    expect(poster).toBeGreaterThan(-1);
    expect(square).toBeGreaterThan(poster);
  });
});

function renderCard(overrides: Partial<SourceItem> = {}) {
  return render(
    <I18nProvider initialLocale="en">
      <MemoryRouter>
        <MediaItemCard item={baseItem(overrides)} />
      </MemoryRouter>
    </I18nProvider>,
  );
}

function LocationState() {
  const location = useLocation();
  return (
    <>
      <span data-testid="path">{location.pathname}</span>
      <span data-testid="state">{JSON.stringify(location.state)}</span>
    </>
  );
}

function RouteChangeHarness() {
  const navigate = useNavigate();
  return (
    <>
      <MediaItemCard item={baseItem()} />
      <button type="button" onClick={() => navigate("/next")}>
        Change route
      </button>
    </>
  );
}

function baseItem(overrides: Partial<SourceItem> = {}): SourceItem {
  return {
    id: "media-alpha",
    kind: "media",
    libraryID: "lib-clips",
    title: "Alpha",
    summary: "First item",
    artwork: { poster: "/art/poster-alpha.jpg" },
    ...overrides,
  };
}

function previewVideo(container: HTMLElement): HTMLVideoElement | null {
  return container.querySelector("video.bf-preview-clip");
}

async function advancePreviewTimers(ms: number) {
  await act(async () => {
    await vi.advanceTimersByTimeAsync(ms);
  });
  await act(async () => {
    await Promise.resolve();
  });
}

function installMatchMedia({
  finePointer = true,
  reducedMotion = false,
}: {
  finePointer?: boolean;
  reducedMotion?: boolean;
} = {}) {
  Object.defineProperty(window, "matchMedia", {
    configurable: true,
    writable: true,
    value: vi.fn((query: string) => {
      const matches = query.includes("prefers-reduced-motion")
        ? reducedMotion
        : query.includes("hover: hover") || query.includes("pointer: fine")
          ? finePointer
          : false;
      return {
        matches,
        media: query,
        onchange: null,
        addEventListener: vi.fn(),
        removeEventListener: vi.fn(),
        addListener: vi.fn(),
        removeListener: vi.fn(),
        dispatchEvent: vi.fn(),
      } as MediaQueryList;
    }),
  });
}

// CORE-1193: every card names itself to assistive technology. These fail if
// the card button loses its accessible name or stops announcing state.
describe("MediaItemCard display options (CORE-2386)", () => {
  function renderDisplay(display: "poster" | "thumbnail" | "list", overrides: Partial<SourceItem>) {
    return render(
      <I18nProvider initialLocale="en">
        <MemoryRouter>
          <MediaItemCard item={baseItem(overrides)} display={display} />
        </MemoryRouter>
      </I18nProvider>,
    );
  }

  const episode: Partial<SourceItem> = {
    summary: "",
    subtitle: { en: "S5 · E3 · Reunion" },
    index: 3,
    durationSeconds: 1830,
    artworkSlots: { poster: "/art/poster.jpg", thumb: "/art/thumb.jpg" },
  };

  it("shows the plugin subtitle and names the card by it", () => {
    const { container } = renderDisplay("poster", episode);
    expect(container.querySelector(".bf-card-sub")).toHaveTextContent("S5 · E3 · Reunion");
    expect(screen.getByRole("link", { name: "Alpha, S5 · E3 · Reunion" })).toBeInTheDocument();
    expect(container.querySelector("img")?.getAttribute("src")).toContain("/art/poster.jpg");
    expect(container.querySelector(".bf-card-ordinal")).toBeNull();
  });

  it("draws a thumbnail card from the thumb slot in a wide frame", () => {
    const { container } = renderDisplay("thumbnail", episode);
    expect(container.querySelector(".bf-poster.bf-poster-wide")).not.toBeNull();
    expect(container.querySelector("img")?.getAttribute("src")).toContain("/art/thumb.jpg");
  });

  it("falls back to the poster when a thumbnail card has no thumb", () => {
    const { container } = renderDisplay("thumbnail", { ...episode, artworkSlots: undefined });
    expect(container.querySelector("img")?.getAttribute("src")).toContain("/art/poster-alpha.jpg");
  });

  it.each(["poster", "thumbnail"] as const)(
    "shows known runtime on a %s shelf card (CORE-2320)",
    (display) => {
      const { container } = renderDisplay(display, episode);
      expect(container.querySelector(".bf-card-runtime")).toHaveTextContent("30:30");
      expect(container.querySelector(".bf-card-sub")).toHaveTextContent("S5 · E3 · Reunion");
    },
  );

  it("draws a list row with the ordinal and runtime", () => {
    const { container } = renderDisplay("list", episode);
    expect(container.querySelector(".bf-card-ordinal")).toHaveTextContent("3");
    expect(container.querySelector(".bf-card-runtime")).toHaveTextContent("30:30");
    expect(container.querySelector(".bf-card-sub")).toHaveTextContent("S5 · E3 · Reunion");
  });

  it("leaves the ordinal and runtime out of a row that has neither", () => {
    const { container } = renderDisplay("list", { summary: "" });
    expect(container.querySelector(".bf-card-ordinal")).toBeNull();
    expect(container.querySelector(".bf-card-runtime")?.textContent ?? "").toBe("");
  });

  it("styles the wide frame 16:9", () => {
    const css = readFileSync(resolve(process.cwd(), "src/components/chrome/chrome.css"), "utf8");
    expect(css).toMatch(/\.bf-poster\.bf-poster-wide \{\s*aspect-ratio: 16 \/ 9;/);
  });
});

describe("MediaItemCard accessible name", () => {
  it("names a card with no playback state by its title", () => {
    renderCard();
    expect(screen.getByRole("link", { name: "Alpha" })).toHaveClass("bf-card");
  });

  it("adds the time left to a partly played item and draws the progress bar", () => {
    const { container } = renderCard({
      engagement: { positionSeconds: 240, durationSeconds: 888 },
    });
    expect(screen.getByRole("link", { name: "Alpha, 11 minutes left" })).toBeInTheDocument();
    const bar = container.querySelector<HTMLElement>(".bf-card-progress > span");
    expect(bar?.style.width).toBe("27%");
  });

  it("announces a finished item and marks the artwork", () => {
    const { container } = renderCard({ engagement: { completed: true } });
    expect(screen.getByRole("link", { name: "Alpha, Finished" })).toBeInTheDocument();
    expect(container.querySelector(".bf-card-badge-finished")).not.toBeNull();
    expect(container.querySelector(".bf-card-progress")).toBeNull();
  });

  it("announces a container's remaining count and shows it on the artwork", () => {
    const { container } = renderCard({
      kind: "entity",
      engagement: { totalCount: 8, remainingCount: 3 },
    });
    expect(screen.getByRole("link", { name: "Alpha, 3 unplayed" })).toBeInTheDocument();
    expect(container.querySelector(".bf-card-badge")).toHaveTextContent(/^3 unplayed$/);
  });

  it("leaves the remaining count off an audio container (CORE-2835)", () => {
    const { container } = renderCard({
      kind: "entity",
      mediaClass: "audio",
      engagement: { totalCount: 8, remainingCount: 3 },
    });
    expect(screen.getByRole("link", { name: "Alpha" })).toBeInTheDocument();
    expect(container.querySelector(".bf-card-badge")).toBeNull();
  });

  it("never leaves a card button without an accessible name", () => {
    renderCard({ engagement: { completed: true } });
    for (const button of screen.getAllByRole("button")) {
      expect(button).toHaveAccessibleName();
    }
  });
});

describe("MediaItemCard actions", () => {
  it("offers Resume from the keyboard-operable More menu and plays the item", async () => {
    vi.useRealTimers();
    render(
      <I18nProvider initialLocale="en">
        <MemoryRouter initialEntries={["/"]}>
          <MediaItemCard
            item={baseItem({ engagement: { positionSeconds: 240, durationSeconds: 888 } })}
          />
          <LocationState />
        </MemoryRouter>
      </I18nProvider>,
    );
    const trigger = screen.getByRole("button", { name: "More actions for Alpha" });
    trigger.focus();
    fireEvent.keyDown(trigger, { key: "Enter" });
    fireEvent.click(trigger);

    const resume = await screen.findByRole("menuitem", { name: "Resume" });
    expect(screen.getByRole("menuitem", { name: "Copy link" })).toBeInTheDocument();
    fireEvent.click(resume);

    expect(screen.getByTestId("path")).toHaveTextContent("/watch/media-alpha");
  });

  it("marks the item watched from the More menu, loading its state only once opened", async () => {
    vi.useRealTimers();
    const state = {
      id: "media-alpha",
      kind: "media",
      watched: false,
      watchlisted: false,
      rating: 0,
    };
    vi.mocked(fetchItemState).mockResolvedValue(state);
    vi.mocked(setWatched).mockResolvedValue({ ...state, watched: true });
    renderCard();
    expect(fetchItemState).not.toHaveBeenCalled();

    fireEvent.click(screen.getByRole("button", { name: "More actions for Alpha" }));
    const mark = await screen.findByRole("menuitem", { name: "Mark watched" });
    await waitFor(() => expect(mark).not.toHaveAttribute("aria-disabled", "true"));
    fireEvent.click(mark);

    await waitFor(() => expect(setWatched).toHaveBeenCalledWith({ mediaID: "media-alpha" }, true));
  });

  it("reports a failed mark-watched on the card after the menu closes", async () => {
    vi.useRealTimers();
    const state = {
      id: "media-alpha",
      kind: "media",
      watched: false,
      watchlisted: false,
      rating: 0,
    };
    vi.mocked(fetchItemState).mockResolvedValue(state);
    vi.mocked(setWatched).mockRejectedValue(new Error("offline"));
    renderCard();
    expect(screen.queryByRole("status")).toBeNull();

    fireEvent.click(screen.getByRole("button", { name: "More actions for Alpha" }));
    const mark = await screen.findByRole("menuitem", { name: "Mark watched" });
    await waitFor(() => expect(mark).not.toHaveAttribute("aria-disabled", "true"));
    fireEvent.click(mark);

    const status = await screen.findByRole("status");
    expect(status).toHaveTextContent(STRINGS.en.itemActionFailed);
    await waitFor(() => expect(screen.queryByRole("menu")).toBeNull());
    expect(status).toBeInTheDocument();
  });

  it("retries a failed state load when the More menu opens again", async () => {
    vi.useRealTimers();
    vi.mocked(fetchItemState).mockRejectedValueOnce(new Error("offline"));
    renderCard();
    const more = screen.getByRole("button", { name: "More actions for Alpha" });

    fireEvent.click(more);
    const mark = await screen.findByRole("menuitem", { name: "Mark watched" });
    await screen.findByRole("status");
    expect(mark).toHaveAttribute("aria-disabled", "true");
    fireEvent.keyDown(mark, { key: "Escape" });
    await waitFor(() => expect(screen.queryByRole("menu")).toBeNull());

    fireEvent.click(more);
    const again = await screen.findByRole("menuitem", { name: "Mark watched" });
    await waitFor(() => expect(again).not.toHaveAttribute("aria-disabled", "true"));
    expect(fetchItemState).toHaveBeenCalledTimes(2);
    expect(screen.queryByRole("status")).toBeNull();
  });

  it("keeps the touch menu target at 44px, declared after the base row height", () => {
    const css = readFileSync(resolve(process.cwd(), "src/components/chrome/chrome.css"), "utf8");
    const base = css.indexOf(".bf-card-menu-item {\n  display: flex;");
    const touch = css.search(
      /@media \(hover: none\) \{\s*\.bf-card-menu-item \{\s*min-height: 44px;/,
    );
    expect(base).toBeGreaterThan(-1);
    expect(touch).toBeGreaterThan(base);
  });

  it("offers Open, not Play, for an item that is not playable itself", async () => {
    vi.useRealTimers();
    renderCard({ kind: "entity" });
    fireEvent.click(screen.getByRole("button", { name: "More actions for Alpha" }));
    expect(await screen.findByRole("menuitem", { name: "Open" })).toBeInTheDocument();
    expect(screen.queryByRole("menuitem", { name: "Play" })).toBeNull();
  });
});

describe("MediaItemCard artwork cache", () => {
  it("never swaps an active network img mid-render when prefetch populates cache, and falls back to network on cached error", async () => {
    vi.useRealTimers();
    const shouldPrefetchSpy = vi.spyOn(artworkCache, "shouldPrefetchArtwork").mockReturnValue(true);
    let cachedValue: string | undefined;
    const getSpy = vi
      .spyOn(artworkCache, "getCachedArtworkURL")
      .mockImplementation(() => cachedValue);
    const loadSpy = vi.spyOn(artworkCache, "loadArtworkBlobURL").mockImplementation(async () => {
      cachedValue = "blob:https://beamfall.test/fake-poster";
      return cachedValue;
    });
    const deleteSpy = vi.spyOn(artworkCache, "deleteCachedArtworkURL").mockImplementation(() => {
      cachedValue = undefined;
    });

    try {
      const { container, rerender } = render(
        <I18nProvider initialLocale="en">
          <MemoryRouter initialEntries={["/"]}>
            <MediaItemCard item={baseItem()} />
          </MemoryRouter>
        </I18nProvider>,
      );

      await waitFor(() => expect(loadSpy).toHaveBeenCalledTimes(1));
      // Re-render the same card: the network img src must NOT swap to blob: mid-render.
      rerender(
        <I18nProvider initialLocale="en">
          <MemoryRouter initialEntries={["/"]}>
            <MediaItemCard item={baseItem({ title: "Alpha Updated" })} />
          </MemoryRouter>
        </I18nProvider>,
      );
      const firstImg = container.querySelector(".bf-poster img");
      expect(firstImg).toHaveAttribute("src", "/art/poster-alpha.jpg?bucket=w320");
      expect(getSpy).toHaveBeenCalledTimes(1);

      // Next mount picks up the cached blob: URL immediately.
      cleanup();
      const { container: remounted } = render(
        <I18nProvider initialLocale="en">
          <MemoryRouter initialEntries={["/"]}>
            <MediaItemCard item={baseItem()} />
          </MemoryRouter>
        </I18nProvider>,
      );
      const cachedImg = remounted.querySelector(".bf-poster img") as HTMLImageElement;
      expect(cachedImg).toHaveAttribute("src", "blob:https://beamfall.test/fake-poster");

      // If the cached blob: URL errors, fall back to the network URL instead of hiding the poster.
      fireEvent.error(cachedImg);
      expect(deleteSpy).toHaveBeenCalledWith("/art/poster-alpha.jpg?bucket=w320");
      const fallbackImg = remounted.querySelector(".bf-poster img") as HTMLImageElement;
      expect(fallbackImg).toHaveAttribute("src", "/art/poster-alpha.jpg?bucket=w320");
      expect(remounted.querySelector(".bf-poster-glyph")).toBeNull();

      // Only if the network URL itself errors does it fall back to PosterGlyph.
      fireEvent.error(fallbackImg);
      expect(remounted.querySelector(".bf-poster img")).toBeNull();
      expect(remounted.querySelector(".bf-poster-glyph")).not.toBeNull();
    } finally {
      shouldPrefetchSpy.mockRestore();
      getSpy.mockRestore();
      loadSpy.mockRestore();
      deleteSpy.mockRestore();
    }
  });
});

describe("MediaItemCard image priority and view transitions", () => {
  it("sets fetchPriority='high', loading='eager', and decoding='async' when priority is true, and lazy otherwise", () => {
    const { container: priorityContainer } = render(
      <I18nProvider initialLocale="en">
        <MemoryRouter initialEntries={["/"]}>
          <MediaItemCard item={baseItem()} priority />
        </MemoryRouter>
      </I18nProvider>,
    );
    const priorityImg = priorityContainer.querySelector(".bf-poster img");
    expect(priorityImg).toHaveAttribute("loading", "eager");
    expect(priorityImg).toHaveAttribute("fetchpriority", "high");
    expect(priorityImg).toHaveAttribute("decoding", "async");

    cleanup();
    const { container: lazyContainer } = render(
      <I18nProvider initialLocale="en">
        <MemoryRouter initialEntries={["/"]}>
          <MediaItemCard item={baseItem()} />
        </MemoryRouter>
      </I18nProvider>,
    );
    const lazyImg = lazyContainer.querySelector(".bf-poster img");
    expect(lazyImg).toHaveAttribute("loading", "lazy");
    expect(lazyImg).not.toHaveAttribute("fetchpriority");
    expect(lazyImg).toHaveAttribute("decoding", "async");
  });

  it("wraps card navigation in forward startViewTransition and morphs bf-hero-poster cleanly", async () => {
    const original = document.startViewTransition;
    let resolveFinished!: () => void;
    const finished = new Promise<void>((resolve) => {
      resolveFinished = resolve;
    });
    let posterNameAtStart = "";
    const startViewTransition = vi.fn(
      (arg: (() => void) | { update: () => void; types?: string[] }) => {
        const poster = document.querySelector<HTMLElement>(".bf-poster");
        posterNameAtStart = poster?.style.viewTransitionName ?? "";
        const cb = typeof arg === "function" ? arg : arg.update;
        cb();
        return { finished } as unknown as ViewTransition;
      },
    );
    Object.defineProperty(document, "startViewTransition", {
      configurable: true,
      writable: true,
      value: startViewTransition,
    });
    installMatchMedia({ reducedMotion: false });
    try {
      const { container } = render(
        <I18nProvider initialLocale="en">
          <MemoryRouter initialEntries={["/"]}>
            <MediaItemCard item={baseItem()} />
          </MemoryRouter>
        </I18nProvider>,
      );
      fireEvent.click(screen.getByRole("link", { name: /Alpha/ }));
      expect(startViewTransition).toHaveBeenCalledTimes(1);
      expect(startViewTransition).toHaveBeenCalledWith(
        expect.objectContaining({ types: ["forward"] }),
      );
      expect(posterNameAtStart).toBe("bf-hero-poster");
      expect(document.documentElement.dataset.bfHeroPoster).toBe("1");

      await act(async () => {
        resolveFinished();
        await finished;
      });
      const poster = container.querySelector<HTMLElement>(".bf-poster");
      expect(poster?.style.viewTransitionName).toBe("");
      expect(document.documentElement.dataset.bfHeroPoster).toBeUndefined();
    } finally {
      delete document.documentElement.dataset.bfHeroPoster;
      Object.defineProperty(document, "startViewTransition", {
        configurable: true,
        writable: true,
        value: original,
      });
    }
  });
});

describe("MediaItemCard dominantColor backing & fade-in", () => {
  it("seeds poster frame with dominantColor tint when present", () => {
    const { container } = renderCard({
      artwork: { poster: "/art/poster-alpha.jpg", dominantColor: "#1a2b3c" },
    });
    const poster = container.querySelector<HTMLElement>(".bf-poster");
    expect(poster).toHaveAttribute("data-dominant-color", "");
    expect(poster?.style.getPropertyValue("--bf-poster-tint")).toBe("#1a2b3c");
  });

  it("omits dominantColor tint when absent or artwork is missing", () => {
    const { container, unmount } = renderCard({
      artwork: { poster: "/art/poster-alpha.jpg" },
    });
    expect(container.querySelector(".bf-poster")).not.toHaveAttribute("data-dominant-color");
    unmount();

    const noArt = renderCard({
      artwork: { poster: "", dominantColor: "#1a2b3c" },
    });
    expect(noArt.container.querySelector(".bf-poster")).not.toHaveAttribute("data-dominant-color");
  });

  it("sets data-loaded on image load and immediately skips fade for cached images", () => {
    const { container, unmount } = renderCard();
    const img = container.querySelector("img");
    expect(img).not.toBeNull();
    expect(img).toHaveAttribute("data-loaded", "false");

    fireEvent.load(img!);
    expect(img).toHaveAttribute("data-loaded", "true");
    unmount();

    const completeDesc = Object.getOwnPropertyDescriptor(HTMLImageElement.prototype, "complete");
    const widthDesc = Object.getOwnPropertyDescriptor(HTMLImageElement.prototype, "naturalWidth");
    Object.defineProperty(HTMLImageElement.prototype, "complete", {
      configurable: true,
      get: () => true,
    });
    Object.defineProperty(HTMLImageElement.prototype, "naturalWidth", {
      configurable: true,
      get: () => 320,
    });
    try {
      const cached = renderCard();
      expect(cached.container.querySelector("img")).toHaveAttribute("data-loaded", "true");
    } finally {
      if (completeDesc) Object.defineProperty(HTMLImageElement.prototype, "complete", completeDesc);
      else delete (HTMLImageElement.prototype as { complete?: unknown }).complete;
      if (widthDesc) Object.defineProperty(HTMLImageElement.prototype, "naturalWidth", widthDesc);
      else delete (HTMLImageElement.prototype as { naturalWidth?: unknown }).naturalWidth;
    }
  });
});

describe("MediaItemCard Watch by badge", () => {
  it("renders a quiet-tonal Watch by badge only for media with an active deadline and avoids duplicate synthetic subtitle", async () => {
    vi.useRealTimers();
    const future = new Date(Date.now() + 7 * 86_400_000).toISOString();
    vi.spyOn(globalThis, "fetch").mockResolvedValue(
      new Response(
        JSON.stringify({
          enabled: true,
          deadlines: { "media-alpha": future },
        }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      ),
    );

    const { unmount } = renderCard({
      id: "media-alpha",
      title: "Alpha",
      subtitle: { en: "Watch by Dec 22, 2026" },
    });

    const badge = await screen.findByTestId("watch-by-badge");
    expect(badge).toHaveTextContent(/^Watch by /);
    expect(screen.queryByText("Watch by Dec 22, 2026")).toBeNull();
    unmount();

    renderCard({
      id: "media-beta",
      title: "Beta",
    });
    expect(screen.queryByTestId("watch-by-badge")).toBeNull();
  });
});

describe("MediaItemCard household ProfileAvatar stack", () => {
  it("renders overlapping ProfileAvatar chips for byMedia and byEntity viewers with +N overflow", async () => {
    vi.useRealTimers();
    clearViewerCache();
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const url =
        typeof input === "string" ? input : input instanceof URL ? input.toString() : input.url;
      if (url.includes("/api/household-activity/summary")) {
        return new Response(
          JSON.stringify({
            enabled: true,
            byMedia: {
              "media-hh": [
                {
                  profileID: "p-alex",
                  displayName: "Alex",
                  avatar: "fox.0",
                  pictureURL: "/api/profiles/picture/p-alex?v=2-1",
                  watched: true,
                  favorited: false,
                  rating: 0,
                  lastActivityAt: "2026-12-15T18:00:00Z",
                },
                {
                  profileID: "p-sam",
                  displayName: "Sam",
                  avatar: "owl.2",
                  watched: true,
                  favorited: true,
                  rating: 9,
                  lastActivityAt: "2026-12-14T18:00:00Z",
                },
                {
                  profileID: "p-mia",
                  displayName: "Mia",
                  watched: true,
                  favorited: false,
                  rating: 0,
                  lastActivityAt: "2026-12-13T18:00:00Z",
                },
                {
                  profileID: "p-elena",
                  displayName: "Elena",
                  watched: true,
                  favorited: false,
                  rating: 0,
                  lastActivityAt: "2026-12-12T18:00:00Z",
                },
              ],
            },
            byEntity: {
              "entity-hh": [
                {
                  profileID: "p-sam",
                  displayName: "Sam",
                  watched: true,
                  favorited: false,
                  rating: 0,
                  lastActivityAt: "2026-12-14T18:00:00Z",
                },
              ],
            },
          }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        );
      }
      return new Response(JSON.stringify({ enabled: false, deadlines: {} }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    });

    const first = renderCard({ id: "media-hh", title: "Shared Film" });
    const stack = await screen.findByTestId("card-watched-stack");
    expect(stack).toHaveAttribute("title", "Watched by Alex, Sam +2");
    expect(stack.querySelectorAll('[data-slot="profile-avatar"]')).toHaveLength(3);
    expect(stack.querySelector("img.bf-avatar-picture")).toHaveAttribute(
      "src",
      "/api/profiles/picture/p-alex?v=2-1",
    );
    expect(stack).toHaveTextContent("+1");
    first.unmount();

    const second = renderCard({ id: "entity-hh", kind: "entity", title: "Shared Show" });
    const entityStack = await screen.findByTestId("card-watched-stack");
    expect(entityStack).toHaveAttribute("title", "Watched by Sam");
    expect(entityStack.querySelectorAll('[data-slot="profile-avatar"]')).toHaveLength(1);
    second.unmount();

    renderCard({ id: "media-none", title: "Private Film" });
    expect(screen.queryByTestId("card-watched-stack")).toBeNull();
  });
});
