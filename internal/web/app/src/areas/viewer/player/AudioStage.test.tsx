import { readFileSync } from "node:fs";
import { join } from "node:path";
import { act, fireEvent, render, screen } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { MediaCredit } from "@/lib/graphql/types";
import { I18nProvider } from "@/lib/i18n";
import { AudioStage } from "./AudioStage";
import { NowPlayingDetails } from "./NowPlayingDetails";
import { resetTrackChangeMotionForTest, setTrackChangeMotion } from "./trackChangeMotion";

const credit = (title: string, archetype: string): MediaCredit => ({
  entityID: title,
  title,
  kind: "k",
  archetype,
  relation: "r",
});

// Most tests pin whole-line words so their text reads as one node; the
// per-letter styles have their own tests below.
beforeEach(() => {
  window.localStorage.clear();
  resetTrackChangeMotionForTest();
  setTrackChangeMotion({ words: "wipe", art: "zoom" });
});

describe("AudioStage (CORE-1143)", () => {
  it("shows the title, queue position and credits grouped by archetype", () => {
    render(
      <AudioStage
        title="Song"
        artworkURL="/art.jpg"
        queuePosition="2 of 9"
        credits={[credit("Ann", "person"), credit("Bo", "person"), credit("Album", "container")]}
      />,
    );
    expect(screen.getByText("Song")).toBeTruthy();
    expect(screen.getByText("2 of 9")).toBeTruthy();
    expect(screen.getByText("Ann, Bo")).toBeTruthy();
    expect(screen.getByText("Album")).toBeTruthy();
  });

  it("links the title to its Media only while the title is not empty (CORE-3144)", () => {
    const { rerender } = render(
      <MemoryRouter>
        <AudioStage title="Song" artworkURL="" credits={[]} mediaID="m1" />
      </MemoryRouter>,
    );
    expect(screen.getByRole("link", { name: "Song" }).getAttribute("href")).toBe("/media/m1");
    rerender(
      <MemoryRouter>
        <AudioStage title="" artworkURL="" credits={[]} mediaID="m2" />
      </MemoryRouter>,
    );
    expect(screen.queryByRole("link")).toBeNull();
  });

  it("falls back quietly when the artwork fails to load", () => {
    const { container } = render(<AudioStage title="Song" artworkURL="/bad.jpg" credits={[]} />);
    const img = container.querySelector(".bf-audio-artwork img");
    expect(img).toBeTruthy();
    fireEvent.error(img!);
    expect(container.querySelector(".bf-audio-artwork img")).toBeNull();
    expect(container.querySelector(".bf-audio-artwork")).toBeTruthy();
  });

  it("reserves the visualizer slot and leaves it empty without a player (CORE-1309)", () => {
    const { container } = render(<AudioStage title="Song" artworkURL="" credits={[]} />);
    const slot = container.querySelector("[data-visualizer-slot]");
    expect(slot).toBeTruthy();
    expect(slot?.getAttribute("aria-hidden")).toBe("true");
    expect(slot?.childElementCount).toBe(0);
    expect(container.querySelector("canvas")).toBeNull();
  });

  it("sets data-playlist-pinned when playlistPinned is true", () => {
    const { container, rerender } = render(
      <AudioStage title="Song" artworkURL="" credits={[]} playlistPinned />,
    );
    expect(container.querySelector(".bf-audio-stage")?.getAttribute("data-playlist-pinned")).toBe(
      "true",
    );
    rerender(<AudioStage title="Song" artworkURL="" credits={[]} />);
    expect(
      container.querySelector(".bf-audio-stage")?.getAttribute("data-playlist-pinned"),
    ).toBeNull();
  });

  it("tracks mouse pointer tilt and glint CSS vars on artwork hover and resets on leave", () => {
    const { container } = render(<AudioStage title="Song" artworkURL="/art.jpg" credits={[]} />);
    const artwork = container.querySelector<HTMLElement>(".bf-audio-artwork")!;
    expect(artwork.querySelector(".bf-audio-art-sheen")).toBeTruthy();
    vi.spyOn(artwork, "getBoundingClientRect").mockReturnValue({
      left: 100,
      top: 50,
      width: 200,
      height: 200,
      right: 300,
      bottom: 250,
      x: 100,
      y: 50,
      toJSON: () => ({}),
    });

    fireEvent(
      artwork,
      Object.assign(new MouseEvent("pointermove", { bubbles: true, clientX: 300, clientY: 50 }), {
        pointerType: "touch",
      }),
    );
    expect(artwork.getAttribute("data-hovering")).toBeNull();

    fireEvent(
      artwork,
      Object.assign(new MouseEvent("pointermove", { bubbles: true, clientX: 300, clientY: 50 }), {
        pointerType: "mouse",
      }),
    );
    expect(artwork.getAttribute("data-hovering")).toBe("true");
    expect(artwork.style.getPropertyValue("--bf-tilt-x")).toBe("7.00deg");
    expect(artwork.style.getPropertyValue("--bf-tilt-y")).toBe("7.00deg");
    expect(artwork.style.getPropertyValue("--bf-tilt-x-n")).toBe("3.50");
    expect(artwork.style.getPropertyValue("--bf-tilt-y-n")).toBe("3.50");
    expect(artwork.style.getPropertyValue("--bf-glint-x")).toBe("100.0%");
    expect(artwork.style.getPropertyValue("--bf-glint-y")).toBe("0.0%");

    fireEvent.pointerLeave(artwork);
    expect(artwork.getAttribute("data-hovering")).toBeNull();
    expect(artwork.style.getPropertyValue("--bf-tilt-x")).toBe("");
    expect(artwork.style.getPropertyValue("--bf-glint-x")).toBe("");
  });
});

describe("AudioStage visualizer layout", () => {
  let style: HTMLStyleElement;

  beforeEach(() => {
    // jsdom cannot parse the full sheet. Use the shipped slot and canvas rules.
    const css = readFileSync(join(__dirname, "player-deferred.css"), "utf8");
    const rules = css.match(/^\.bf-audio-visualizer[^\n]*\{[^}]*\}/gm) ?? [];
    style = document.createElement("style");
    style.textContent = rules.join("\n");
    document.head.append(style);
  });

  afterEach(() => style.remove());

  function stage() {
    const { container } = render(<AudioStage title="Song" artworkURL="/art.jpg" credits={[]} />);
    const slot = container.querySelector<HTMLElement>("[data-visualizer-slot]")!;
    const canvas = document.createElement("canvas");
    canvas.className = "bf-audio-visualizer-canvas";
    return { container, slot, canvas };
  }

  it("anchors the canvas at the slot's top-left as the letterbox changes", () => {
    const { slot, canvas } = stage();
    slot.append(canvas);
    canvas.style.width = "1920px";
    for (const width of ["1920px", "1922px"]) {
      slot.style.width = width;
      const origin = getComputedStyle(canvas);
      expect(getComputedStyle(slot).position).toBe("absolute");
      expect(origin.position).toBe("absolute");
      expect(origin.top).toBe("0px");
      expect(origin.left).toBe("0px");
    }
  });

  // The sheet gives the slot no background, least of all a themed one: the visualizer paints it
  // the flash limiter's black behind its canvas (Visualizer.test.tsx, Codex round 25).
  it("leaves the artwork backdrop visible through the slot", () => {
    const { container, slot, canvas } = stage();
    const background = () => getComputedStyle(slot).backgroundColor;
    expect(container.querySelector(".bf-audio-backdrop img")?.getAttribute("src")).toBe("/art.jpg");
    expect(background()).toBe("rgba(0, 0, 0, 0)");
    slot.append(canvas);
    expect(background()).toBe("rgba(0, 0, 0, 0)");
  });
});

describe("AudioStage track change (CORE-2218)", () => {
  afterEach(() => vi.useRealTimers());

  const art = (c: HTMLElement) =>
    [...c.querySelectorAll<HTMLImageElement>(".bf-audio-artwork img")].map((i) => [
      i.getAttribute("src"),
      i.dataset.state,
    ]);
  // The reveal waits two frames so the hidden start state is painted first.
  const load = (img: Element) => {
    fireEvent.load(img);
    act(() => vi.advanceTimersByTime(40));
  };

  it("keeps the old artwork under the new one until it loads, then drops it", () => {
    vi.useFakeTimers();
    const { container, rerender } = render(
      <AudioStage title="A" trackKey="a" artworkURL="/a.jpg" credits={[]} />,
    );
    expect(art(container)).toEqual([["/a.jpg", "pending"]]);
    load(container.querySelector(".bf-audio-artwork img")!);
    expect(art(container)).toEqual([["/a.jpg", "in"]]);

    rerender(<AudioStage title="B" trackKey="b" artworkURL="/b.jpg" credits={[]} />);
    expect(art(container)).toEqual([
      ["/a.jpg", "under"],
      ["/b.jpg", "pending"],
    ]);
    act(() => vi.advanceTimersByTime(5000));
    expect(art(container)).toHaveLength(2);

    load(container.querySelectorAll(".bf-audio-artwork img")[1]!);
    expect(art(container)).toEqual([
      ["/a.jpg", "out"],
      ["/b.jpg", "in"],
    ]);
    act(() => vi.advanceTimersByTime(700));
    expect(art(container)).toEqual([["/b.jpg", "in"]]);
  });

  it("changes to the placeholder the same way when the next item has none (CORE-2332)", () => {
    vi.useFakeTimers();
    const { container, rerender } = render(
      <AudioStage title="A" trackKey="a" artworkURL="/a.jpg" credits={[]} />,
    );
    load(container.querySelector(".bf-audio-artwork img")!);
    rerender(<AudioStage title="B" trackKey="b" artworkURL="" credits={[]} />);
    const placeholder = () =>
      container.querySelector<HTMLElement>(".bf-audio-artwork .bf-audio-art-placeholder");
    expect(art(container)).toEqual([["/a.jpg", "under"]]);
    expect(placeholder()?.dataset.state).toBe("pending");
    act(() => vi.advanceTimersByTime(40));
    expect(art(container)).toEqual([["/a.jpg", "out"]]);
    expect(placeholder()?.dataset.state).toBe("in");
    act(() => vi.advanceTimersByTime(700));
    expect(art(container)).toEqual([]);
    expect(placeholder()?.dataset.state).toBe("in");
    // The backdrop has no placeholder: it just lets the old picture go.
    expect(container.querySelector(".bf-audio-backdrop .bf-audio-art-placeholder")).toBeNull();
  });

  it("keeps the same picture in place when the next track shares it", () => {
    vi.useFakeTimers();
    const { container, rerender } = render(
      <AudioStage
        title="A"
        trackKey="a"
        artworkURL="/api/media/artwork/m-a/poster?v=h1"
        credits={[]}
      />,
    );
    load(container.querySelector(".bf-audio-artwork img")!);
    rerender(
      <AudioStage
        title="B"
        trackKey="b"
        artworkURL="/api/media/artwork/m-b/poster?v=h1"
        credits={[]}
      />,
    );
    expect(art(container)).toEqual([["/api/media/artwork/m-a/poster?v=h1", "in"]]);
    rerender(
      <AudioStage
        title="C"
        trackKey="c"
        artworkURL="/api/media/artwork/m-c/poster?v=h2"
        credits={[]}
      />,
    );
    expect(art(container)).toEqual([
      ["/api/media/artwork/m-a/poster?v=h1", "under"],
      ["/api/media/artwork/m-c/poster?v=h2", "pending"],
    ]);
  });

  it("lifts the old words away while the new ones come in", () => {
    vi.useFakeTimers();
    const { container, rerender } = render(
      <AudioStage title="Old song" trackKey="a" artworkURL="" credits={[]} />,
    );
    rerender(
      <AudioStage
        title="New song"
        trackKey="b"
        artworkURL=""
        credits={[credit("Ann", "person")]}
      />,
    );
    const layers = [...container.querySelectorAll<HTMLElement>(".bf-audio-meta-layer")];
    expect(
      layers.map((l) => [l.textContent, l.dataset.state, l.getAttribute("aria-hidden")]),
    ).toEqual([
      ["Old song", "out", "true"],
      ["New song", "in", null],
    ]);
    expect(screen.getByText("Ann")).toBeTruthy();
    act(() => vi.advanceTimersByTime(320));
    expect(container.querySelectorAll(".bf-audio-meta-layer")).toHaveLength(1);
    expect(screen.getByText("New song")).toBeTruthy();
  });

  it("keeps unchanged Artist and Album DOM nodes steady across track changes", () => {
    vi.useFakeTimers();
    const credits = [credit("Adele", "person"), credit("25", "container"), credit("Pop", "genre")];
    const { container, rerender } = render(
      <AudioStage
        title="Hello"
        trackKey="t1"
        queuePosition="1 of 11"
        artworkURL="/25.jpg"
        credits={credits}
      />,
    );
    const artistNode = container.querySelector(".bf-audio-people");
    const albumNode = container.querySelector(".bf-audio-collections");
    const genreNode = container.querySelector(".bf-audio-others");
    const positionNode = container.querySelector(".bf-audio-position");

    rerender(
      <AudioStage
        title="Send My Love (To Your New Lover)"
        trackKey="t2"
        queuePosition="2 of 11"
        artworkURL="/25.jpg"
        credits={credits}
      />,
    );

    expect(container.querySelector(".bf-audio-people")).toBe(artistNode);
    expect(container.querySelector(".bf-audio-collections")).toBe(albumNode);
    expect(container.querySelector(".bf-audio-others")).toBe(genreNode);
    expect(container.querySelectorAll(".bf-audio-meta-layer")).toHaveLength(2);
    expect(container.querySelectorAll(".bf-audio-position")).toHaveLength(1);
    expect(container.querySelector(".bf-audio-position")).toBe(positionNode);
    expect(positionNode?.textContent).toBe("2 of 11");

    act(() => vi.advanceTimersByTime(320));
    expect(container.querySelector(".bf-audio-people")).toBe(artistNode);
    expect(container.querySelector(".bf-audio-collections")).toBe(albumNode);
    expect(container.querySelectorAll(".bf-audio-meta-layer")).toHaveLength(1);
  });

  it("re-animates Artist and Album slots when their text changes", () => {
    vi.useFakeTimers();
    const { container, rerender } = render(
      <AudioStage
        title="Hello"
        trackKey="t1"
        artworkURL=""
        credits={[credit("Adele", "person"), credit("25", "container")]}
      />,
    );
    const firstArtist = container.querySelector(".bf-audio-people");
    const firstAlbum = container.querySelector(".bf-audio-collections");

    rerender(
      <AudioStage
        title="Lotus Flower"
        trackKey="t2"
        artworkURL=""
        credits={[credit("Radiohead", "person"), credit("The King of Limbs", "container")]}
      />,
    );
    const artistNodes = [...container.querySelectorAll(".bf-audio-people")];
    const albumNodes = [...container.querySelectorAll(".bf-audio-collections")];
    expect(artistNodes).toHaveLength(2);
    expect(albumNodes).toHaveLength(2);
    expect(artistNodes[1]).not.toBe(firstArtist);
    expect(albumNodes[1]).not.toBe(firstAlbum);
    expect(screen.getByText("Adele")).toBeTruthy();
    expect(screen.getByText("Radiohead")).toBeTruthy();
    expect(screen.getByText("25")).toBeTruthy();
    expect(screen.getByText("The King of Limbs")).toBeTruthy();

    act(() => vi.advanceTimersByTime(320));
    expect(screen.queryByText("Adele")).toBeNull();
    expect(screen.queryByText("25")).toBeNull();
  });

  it("renders segmented progress for queues up to 60 tracks and continuous bar above 60", () => {
    const { container, rerender } = render(
      <AudioStage
        title="Track 2"
        trackKey="t2"
        queuePosition="2 of 11"
        artworkURL=""
        credits={[]}
      />,
    );
    const segmentsWrap = container.querySelector<HTMLElement>(".bf-audio-queue-segments");
    expect(segmentsWrap).toBeTruthy();
    expect(segmentsWrap?.dataset.dense).toBeUndefined();
    expect(segmentsWrap?.getAttribute("aria-hidden")).toBe("true");
    const segments = [...container.querySelectorAll<HTMLElement>(".bf-audio-queue-segment")];
    expect(segments).toHaveLength(11);
    expect(segments.map((el) => el.dataset.state)).toEqual([
      "before",
      "now",
      "next",
      "next",
      "next",
      "next",
      "next",
      "next",
      "next",
      "next",
      "next",
    ]);
    expect(container.querySelector(".bf-audio-queue-bar")).toBeNull();

    rerender(
      <AudioStage
        title="Track 5"
        trackKey="t5"
        queuePosition="5 of 30"
        artworkURL=""
        credits={[]}
      />,
    );
    const denseSegmentsWrap = container.querySelector<HTMLElement>(".bf-audio-queue-segments");
    expect(denseSegmentsWrap).toBeTruthy();
    expect(denseSegmentsWrap?.dataset.dense).toBe("true");
    expect(denseSegmentsWrap?.getAttribute("aria-hidden")).toBe("true");
    expect(container.querySelectorAll(".bf-audio-queue-segment")).toHaveLength(30);
    expect(container.querySelector(".bf-audio-queue-bar")).toBeNull();

    rerender(
      <AudioStage
        title="Track 5"
        trackKey="t5"
        queuePosition="5 of 72"
        artworkURL=""
        credits={[]}
      />,
    );
    expect(container.querySelector(".bf-audio-queue-segments")).toBeNull();
    const bar = container.querySelector<HTMLElement>(".bf-audio-queue-bar");
    expect(bar).toBeTruthy();
    expect(bar?.getAttribute("aria-hidden")).toBe("true");
    const fill = container.querySelector<HTMLElement>(".bf-audio-queue-bar-fill");
    expect(fill?.style.width).toBe(`${(5 / 72) * 100}%`);
  });

  it("sizes segments by length, using the known mean for missing tracks without changing picks", () => {
    const queueItems = [100, 200, 1, undefined, 0, Number.NaN].map((durationSeconds, i) => ({
      id: String(i),
      title: `Track ${i + 1}`,
      durationSeconds,
    }));
    const onPick = vi.fn();
    const { getAllByRole } = render(
      <AudioStage
        title="Track 1"
        trackKey="0"
        queueIndex={0}
        queueTotal={queueItems.length}
        queueItems={queueItems}
        onPickQueueItem={onPick}
        artworkURL=""
        credits={[]}
      />,
    );
    const buttons = getAllByRole("button", { name: /· Track/ });
    const weights = buttons.map((button) => Number(button.style.flexGrow || 1));
    expect(weights[1] / weights[0]).toBeCloseTo(2);
    expect(weights[2] / weights[0]).toBeCloseTo(0.01);
    for (const weight of weights.slice(3)) expect(weight / weights[0]).toBeCloseTo(301 / 300);
    fireEvent.click(buttons[2]!);
    expect(onPick).toHaveBeenCalledWith(queueItems[2]);
  });

  it("renders interactive segment buttons with song tooltips and picks a track on click", () => {
    const queueItems = [
      { id: "m1", title: "First Song", mediaClass: "audio" },
      { id: "m2", title: "Second Song", mediaClass: "audio" },
      { id: "m3", title: "I Miss You", mediaClass: "audio" },
    ];
    const onPickQueueItem = vi.fn();
    const { container, rerender } = render(
      <AudioStage
        title="Second Song"
        trackKey="m2"
        queuePosition="2 of 3"
        queueIndex={1}
        queueTotal={3}
        queueItems={queueItems}
        onPickQueueItem={onPickQueueItem}
        artworkURL=""
        credits={[]}
      />,
    );

    const group = container.querySelector<HTMLElement>(".bf-audio-queue-segments");
    expect(group?.getAttribute("role")).toBe("group");
    expect(group?.getAttribute("aria-label")).toBe("2 of 3");
    expect(group?.getAttribute("aria-hidden")).toBeNull();
    const hiddenPos = container.querySelector<HTMLElement>(".bf-audio-position");
    expect(hiddenPos?.textContent).toBe("2 of 3");
    expect(hiddenPos?.classList.contains("sr-only")).toBe(true);
    expect(hiddenPos?.closest(".bf-audio-line")?.classList.contains("sr-only")).toBe(true);

    const buttons = [
      ...container.querySelectorAll<HTMLButtonElement>(".bf-audio-queue-segment-btn"),
    ];
    expect(buttons).toHaveLength(3);
    expect(new Set(buttons.map((button) => button.style.flexGrow)).size).toBe(1);
    expect(buttons.map((b) => b.dataset.state)).toEqual(["before", "now", "next"]);
    expect(buttons.map((b) => b.getAttribute("aria-label"))).toEqual([
      "1 · First Song",
      "2 · Second Song",
      "3 · I Miss You",
    ]);
    expect(
      [...container.querySelectorAll<HTMLElement>(".bf-audio-queue-tip")].map(
        (tip) => tip.textContent,
      ),
    ).toEqual(["1 · First Song", "2 · Second Song", "3 · I Miss You"]);

    expect(buttons[1]?.getAttribute("aria-current")).toBe("true");
    expect(buttons[1]?.disabled).toBe(true);
    fireEvent.click(buttons[1]!);
    expect(onPickQueueItem).not.toHaveBeenCalled();

    fireEvent.click(buttons[2]!);
    expect(onPickQueueItem).toHaveBeenCalledTimes(1);
    expect(onPickQueueItem).toHaveBeenCalledWith(queueItems[2]);

    // Falls back seamlessly when onPickQueueItem is omitted (e.g. Watch Party).
    rerender(
      <AudioStage
        title="Second Song"
        trackKey="m2"
        queuePosition="2 of 3"
        queueIndex={1}
        queueTotal={3}
        queueItems={queueItems}
        artworkURL=""
        credits={[]}
      />,
    );
    expect(container.querySelector(".bf-audio-queue-segment-btn")).toBeNull();
    expect(container.querySelector(".bf-audio-queue-tip")).toBeNull();
    expect(container.querySelector(".bf-audio-queue-segments")?.getAttribute("aria-hidden")).toBe(
      "true",
    );
    const visiblePos = container.querySelector<HTMLElement>(".bf-audio-position");
    expect(visiblePos?.textContent).toBe("2 of 3");
    expect(visiblePos?.classList.contains("sr-only")).toBe(false);

    // Keeps X of Y visible when total > 24 (dense segments up to 60, continuous bar above 60) even with queueItems and onPickQueueItem.
    const longQueue = Array.from({ length: 25 }, (_, i) => ({
      id: `m${i + 1}`,
      title: `Song ${i + 1}`,
      mediaClass: "audio",
    }));
    rerender(
      <AudioStage
        title="Song 5"
        trackKey="m5"
        queuePosition="5 of 25"
        queueIndex={4}
        queueTotal={25}
        queueItems={longQueue}
        onPickQueueItem={onPickQueueItem}
        artworkURL=""
        credits={[]}
      />,
    );
    const densePos = container.querySelector<HTMLElement>(".bf-audio-position");
    expect(densePos?.textContent).toBe("5 of 25");
    expect(densePos?.classList.contains("sr-only")).toBe(false);
    expect(container.querySelector<HTMLElement>(".bf-audio-queue-segments")?.dataset.dense).toBe(
      "true",
    );
    expect(container.querySelectorAll(".bf-audio-queue-segment-btn")).toHaveLength(25);
  });

  it.each([12, 25, 60])("uses one keyboard slider when %i buttons cannot fit", (total) => {
    let resize!: (width: number) => void;
    vi.stubGlobal(
      "ResizeObserver",
      class {
        constructor(callback: (entries: { contentRect: { width: number } }[]) => void) {
          resize = (width) => callback([{ contentRect: { width } }]);
        }
        observe() {}
        disconnect() {}
      },
    );
    try {
      const items = Array.from({ length: total }, (_, i) => ({ id: String(i), title: String(i) }));
      const pick = vi.fn();
      const { container } = render(
        <AudioStage
          title="0"
          trackKey="0"
          queueIndex={0}
          queueTotal={total}
          queueItems={items}
          onPickQueueItem={pick}
          artworkURL=""
          credits={[]}
        />,
      );
      container.querySelector<HTMLButtonElement>(".bf-audio-queue-segment-btn:enabled")?.focus();
      act(() => resize(250));
      const slider = screen.getByRole("slider");
      expect(document.activeElement).toBe(slider);
      fireEvent.keyDown(slider, { key: "ArrowRight" });
      expect(pick).toHaveBeenCalledWith(items[1]);
      act(() => resize(total * 24));
      expect(document.activeElement).toBe(
        container.querySelector(".bf-audio-queue-segment-btn:enabled"),
      );
      expect(container.querySelectorAll(".bf-audio-queue-segment-btn")).toHaveLength(total);
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it("renders 46 discrete interactive dense segment buttons with visible counter, tooltip, and click pick", () => {
    const tracks = Array.from({ length: 46 }, (_, i) => ({
      id: `t${i + 1}`,
      title: `Track ${i + 1}`,
      mediaClass: "audio",
    }));
    const onPickQueueItem = vi.fn();
    const { container, rerender } = render(
      <AudioStage
        title="Track 1"
        trackKey="t1"
        queuePosition="1 of 46"
        queueIndex={0}
        queueTotal={46}
        queueItems={tracks}
        onPickQueueItem={onPickQueueItem}
        artworkURL=""
        credits={[]}
      />,
    );

    const pos = container.querySelector<HTMLElement>(".bf-audio-position");
    expect(pos?.textContent).toBe("1 of 46");
    expect(pos?.classList.contains("sr-only")).toBe(false);

    const group = container.querySelector<HTMLElement>(".bf-audio-queue-segments");
    expect(group?.dataset.dense).toBe("true");
    expect(group?.getAttribute("role")).toBe("group");
    expect(group?.getAttribute("aria-label")).toBe("1 of 46");
    expect(container.querySelector(".bf-audio-queue-bar")).toBeNull();

    const buttons = [
      ...container.querySelectorAll<HTMLButtonElement>(".bf-audio-queue-segment-btn"),
    ];
    expect(buttons).toHaveLength(46);
    expect(buttons[0]?.dataset.state).toBe("now");
    expect(buttons[0]?.disabled).toBe(true);
    expect(buttons[0]?.getAttribute("aria-current")).toBe("true");
    expect(buttons[22]?.getAttribute("aria-label")).toBe("23 · Track 23");
    expect(buttons[22]?.querySelector(".bf-audio-queue-tip")?.textContent).toBe("23 · Track 23");

    fireEvent.click(buttons[22]!);
    expect(onPickQueueItem).toHaveBeenCalledTimes(1);
    expect(onPickQueueItem).toHaveBeenCalledWith(tracks[22]);

    // Non-interactive dense fallback when onPickQueueItem is omitted.
    rerender(
      <AudioStage
        title="Track 1"
        trackKey="t1"
        queuePosition="1 of 46"
        queueIndex={0}
        queueTotal={46}
        queueItems={tracks}
        artworkURL=""
        credits={[]}
      />,
    );
    expect(container.querySelector(".bf-audio-queue-segment-btn")).toBeNull();
    const staticSegments = container.querySelector<HTMLElement>(".bf-audio-queue-segments");
    expect(staticSegments?.dataset.dense).toBe("true");
    expect(staticSegments?.getAttribute("aria-hidden")).toBe("true");
    expect(container.querySelectorAll(".bf-audio-queue-segment")).toHaveLength(46);
  });

  it("renders interactive continuous queue bar for very large queues (72 tracks > 60) with hover tooltip, click pick, and keyboard navigation", () => {
    const tracks = Array.from({ length: 72 }, (_, i) => ({
      id: `t${i + 1}`,
      title: `Track ${i + 1}`,
      mediaClass: "audio",
    }));
    const onPickQueueItem = vi.fn();
    const { container, rerender } = render(
      <AudioStage
        title="Track 1"
        trackKey="t1"
        queuePosition="1 of 72"
        queueIndex={0}
        queueTotal={72}
        queueItems={tracks}
        onPickQueueItem={onPickQueueItem}
        artworkURL=""
        credits={[]}
      />,
    );

    const pos = container.querySelector<HTMLElement>(".bf-audio-position");
    expect(pos?.textContent).toBe("1 of 72");
    expect(pos?.classList.contains("sr-only")).toBe(false);
    expect(container.querySelector(".bf-audio-queue-segments")).toBeNull();

    const bar = container.querySelector<HTMLElement>(".bf-audio-queue-bar-interactive");
    expect(bar).toBeTruthy();
    expect(bar?.getAttribute("role")).toBe("slider");
    expect(bar?.getAttribute("tabindex")).toBe("0");
    expect(bar?.getAttribute("aria-label")).toBe("1 of 72");
    expect(bar?.getAttribute("aria-valuemin")).toBe("1");
    expect(bar?.getAttribute("aria-valuemax")).toBe("72");
    expect(bar?.getAttribute("aria-valuenow")).toBe("1");
    expect(bar?.getAttribute("aria-valuetext")).toBe("1 · Track 1");
    expect(container.querySelector(".bf-audio-queue-tip")).toBeNull();
    expect(container.querySelector(".bf-audio-queue-bar-hover")).toBeNull();

    vi.spyOn(bar!, "getBoundingClientRect").mockReturnValue({
      left: 0,
      top: 0,
      width: 220,
      height: 20,
      right: 220,
      bottom: 20,
      x: 0,
      y: 0,
      toJSON: () => ({}),
    });

    // Hover near index 22 (Track 23): (22.5 / 72) * 220
    const hoverX = (22.5 / 72) * 220;
    fireEvent(bar!, new MouseEvent("pointermove", { bubbles: true, clientX: hoverX }));
    const tip = container.querySelector<HTMLElement>(".bf-audio-queue-tip");
    expect(tip?.textContent).toBe("23 · Track 23");
    expect(tip?.style.left).toBe(`${((22 + 0.5) / 72) * 100}%`);
    const hoverMarker = container.querySelector<HTMLElement>(".bf-audio-queue-bar-hover");
    expect(hoverMarker?.style.left).toBe(`${((22 + 0.5) / 72) * 100}%`);

    // Clicking picks Track 23.
    fireEvent.click(bar!, { clientX: hoverX });
    expect(onPickQueueItem).toHaveBeenCalledTimes(1);
    expect(onPickQueueItem).toHaveBeenCalledWith(tracks[22]);

    // Clicking current index (0) does not re-trigger onPickQueueItem.
    fireEvent.click(bar!, { clientX: 1 });
    expect(onPickQueueItem).toHaveBeenCalledTimes(1);

    // Leaving clears hover state.
    fireEvent.pointerLeave(bar!);
    expect(container.querySelector(".bf-audio-queue-tip")).toBeNull();
    expect(container.querySelector(".bf-audio-queue-bar-hover")).toBeNull();

    // Keyboard navigation: ArrowLeft at index 0 is a no-op; ArrowRight picks Track 2.
    fireEvent.keyDown(bar!, { key: "ArrowLeft" });
    expect(onPickQueueItem).toHaveBeenCalledTimes(1);
    fireEvent.keyDown(bar!, { key: "ArrowRight" });
    expect(onPickQueueItem).toHaveBeenCalledTimes(2);
    expect(onPickQueueItem).toHaveBeenLastCalledWith(tracks[1]);

    // Non-interactive fallback when onPickQueueItem is omitted.
    rerender(
      <AudioStage
        title="Track 1"
        trackKey="t1"
        queuePosition="1 of 72"
        queueIndex={0}
        queueTotal={72}
        queueItems={tracks}
        artworkURL=""
        credits={[]}
      />,
    );
    expect(container.querySelector(".bf-audio-queue-bar-interactive")).toBeNull();
    const staticBar = container.querySelector<HTMLElement>(".bf-audio-queue-bar");
    expect(staticBar?.getAttribute("aria-hidden")).toBe("true");
  });

  it("updates the words in place when the same item's credits arrive", () => {
    const { container, rerender } = render(
      <AudioStage title="Song" trackKey="a" artworkURL="" credits={[]} />,
    );
    rerender(
      <AudioStage title="Song" trackKey="a" artworkURL="" credits={[credit("Ann", "person")]} />,
    );
    expect(container.querySelectorAll(".bf-audio-meta-layer")).toHaveLength(1);
    expect(screen.getByText("Ann")).toBeTruthy();
  });

  it("keeps details mounted across track changes and only re-keys quality when its label changes", () => {
    const flac16 = {
      codec: "flac",
      bitDepth: 16,
      sampleRate: 44100,
      lossless: true,
      delivery: "direct",
    };
    const mp3 = {
      codec: "mp3",
      sampleRate: 44100,
      lossless: false,
      delivery: "direct",
    };
    const upNext = [
      { id: "c", title: "C" },
      { id: "d", title: "D" },
    ];
    const { container, rerender } = render(
      <I18nProvider initialLocale="en">
        <AudioStage title="A" trackKey="a" artworkURL="" credits={[]}>
          <NowPlayingDetails quality={flac16} upNext={upNext} />
        </AudioStage>
      </I18nProvider>,
    );
    const firstDetails = container.querySelector(".bf-audio-details");
    const firstQuality = container.querySelector(".bf-audio-quality");
    expect(firstDetails).not.toBeNull();
    expect(firstQuality).not.toBeNull();

    rerender(
      <I18nProvider initialLocale="en">
        <AudioStage title="B" trackKey="b" artworkURL="" credits={[]}>
          <NowPlayingDetails quality={{ ...flac16 }} upNext={upNext} />
        </AudioStage>
      </I18nProvider>,
    );
    const secondDetails = container.querySelector(".bf-audio-details");
    const secondQuality = container.querySelector(".bf-audio-quality");
    expect(secondDetails).toBe(firstDetails);
    expect(secondQuality).toBe(firstQuality);

    rerender(
      <I18nProvider initialLocale="en">
        <AudioStage title="C" trackKey="c" artworkURL="" credits={[]}>
          <NowPlayingDetails quality={mp3} upNext={upNext.slice(1)} />
        </AudioStage>
      </I18nProvider>,
    );
    expect(container.querySelector(".bf-audio-details")).toBe(firstDetails);
    const thirdQuality = container.querySelector(".bf-audio-quality");
    expect(thirdQuality).not.toBeNull();
    expect(thirdQuality).not.toBe(firstQuality);
  });
});

describe("AudioStage track-change styles (CORE-2331, CORE-2332)", () => {
  afterEach(() => {
    vi.useRealTimers();
    vi.unstubAllGlobals();
    Reflect.deleteProperty(HTMLImageElement.prototype, "decode");
  });

  const meta = (c: HTMLElement) => c.querySelector<HTMLElement>(".bf-audio-meta")!;
  const frame = (c: HTMLElement) => c.querySelector<HTMLElement>(".bf-audio-artwork")!;

  it("plays the chosen word and artwork styles", () => {
    setTrackChangeMotion({ words: "flap", art: "flip" });
    const { container } = render(<AudioStage title="A" trackKey="a" artworkURL="" credits={[]} />);
    expect(meta(container).dataset.words).toBe("flap");
    expect(frame(container).dataset.art).toBe("flip");
    act(() => setTrackChangeMotion({ words: "wipe", art: "slide" }));
    expect(meta(container).dataset.words).toBe("wipe");
    expect(frame(container).dataset.art).toBe("slide");
  });

  it("draws a rising title letter by letter and announces it once as words", () => {
    setTrackChangeMotion({ words: "rise" });
    const { container, rerender } = render(
      <AudioStage title="Old" trackKey="a" artworkURL="" credits={[]} />,
    );
    rerender(<AudioStage title="Big Sky" trackKey="b" artworkURL="" credits={[]} />);
    expect(meta(container).getAttribute("aria-live")).toBe("polite");
    const [leaving, incoming] = container.querySelectorAll<HTMLElement>(".bf-audio-meta-layer");
    // The leaving words are plain and hidden from assistive technology.
    expect(leaving.getAttribute("aria-hidden")).toBe("true");
    expect(leaving.querySelector(".bf-audio-char")).toBeNull();
    // The incoming title: a visually hidden copy is read, the letters are not.
    expect(incoming.querySelector(".sr-only")?.textContent).toBe("Big Sky");
    const title = incoming.querySelector<HTMLElement>(".bf-audio-title")!;
    expect(title.getAttribute("aria-hidden")).toBe("true");
    expect(title.textContent).toBe("Big Sky");
    const chars = [...title.querySelectorAll<HTMLElement>(".bf-audio-char")];
    expect(chars.map((c) => c.textContent).join("")).toBe("BigSky");
    expect(chars.map((c) => c.style.getPropertyValue("--bf-char"))).toEqual([
      "0",
      "1",
      "2",
      "3",
      "4",
      "5",
    ]);
    expect(title.querySelectorAll(".bf-audio-word")).toHaveLength(2);
  });

  it("orders the lines: queue position, artist, album, then song title", () => {
    const { container } = render(
      <AudioStage
        title="Song"
        trackKey="a"
        artworkURL=""
        queuePosition="1 of 2"
        credits={[credit("Ann", "person"), credit("LP", "container")]}
      />,
    );
    const beats = [...container.querySelectorAll<HTMLElement>(".bf-audio-line")].map((l) => [
      l.textContent,
      l.style.getPropertyValue("--bf-line"),
    ]);
    expect(beats).toEqual([
      ["1 of 2", "0"],
      ["Ann", "1"],
      ["LP", "2"],
      ["Song", "3"],
    ]);
  });

  it("keeps a long title whole, and wipes never split letters", () => {
    setTrackChangeMotion({ words: "rise" });
    const long = "word ".repeat(20).trim();
    const { container, rerender } = render(
      <AudioStage title={long} trackKey="a" artworkURL="" credits={[]} />,
    );
    expect(container.querySelector(".bf-audio-char")).toBeNull();
    expect(container.querySelector(".bf-audio-meta .sr-only")).toBeNull();
    act(() => setTrackChangeMotion({ words: "wipe" }));
    rerender(<AudioStage title="Short" trackKey="b" artworkURL="" credits={[]} />);
    expect(container.querySelector(".bf-audio-char")).toBeNull();
  });

  it("only crossfades when the viewer prefers reduced motion", () => {
    vi.stubGlobal(
      "matchMedia",
      vi.fn((query: string) => ({
        matches: query.includes("prefers-reduced-motion"),
        media: query,
        addEventListener: vi.fn(),
        removeEventListener: vi.fn(),
      })),
    );
    setTrackChangeMotion({ words: "rise", art: "flip" });
    const { container } = render(
      <AudioStage title="Song" trackKey="a" artworkURL="/a.jpg" credits={[]} />,
    );
    expect(meta(container).dataset.words).toBe("fade");
    expect(frame(container).dataset.art).toBe("fade");
    expect(container.querySelector(".bf-audio-char")).toBeNull();
  });

  it("swaps the artwork only after the next picture has decoded", async () => {
    vi.useFakeTimers();
    let decoded: () => void = () => {};
    const decode = vi.fn(
      () =>
        new Promise<void>((resolve) => {
          decoded = resolve;
        }),
    );
    Object.defineProperty(HTMLImageElement.prototype, "decode", {
      configurable: true,
      value: decode,
    });
    const { container } = render(
      <AudioStage title="A" trackKey="a" artworkURL="/a.jpg" credits={[]} />,
    );
    const img = container.querySelector<HTMLImageElement>(".bf-audio-artwork img")!;
    fireEvent.load(img);
    act(() => vi.advanceTimersByTime(40));
    expect(decode).toHaveBeenCalled();
    expect(img.dataset.state).toBe("pending");
    await act(async () => decoded());
    act(() => vi.advanceTimersByTime(40));
    expect(img.dataset.state).toBe("in");
  });

  it("cancels an unfinished change cleanly on rapid skips", () => {
    vi.useFakeTimers();
    const { container, rerender } = render(
      <AudioStage title="A" trackKey="a" artworkURL="/a.jpg" credits={[]} />,
    );
    fireEvent.load(container.querySelector(".bf-audio-artwork img")!);
    fireEvent.load(container.querySelector(".bf-audio-backdrop img")!);
    act(() => vi.advanceTimersByTime(40));
    for (const key of ["b", "c", "d", "e"]) {
      rerender(<AudioStage title={key} trackKey={key} artworkURL={`/${key}.jpg`} credits={[]} />);
      act(() => vi.advanceTimersByTime(60));
      const layers = [...container.querySelectorAll<HTMLElement>(".bf-audio-meta-layer")];
      expect(layers.filter((l) => l.dataset.state === "out").length).toBeLessThanOrEqual(1);
      expect(layers.at(-1)?.textContent).toBe(key);
      // The loaded /a.jpg stays underneath until the final incoming image loads.
      expect(
        [...container.querySelectorAll<HTMLImageElement>(".bf-audio-artwork img")].map((i) => [
          i.getAttribute("src"),
          i.dataset.state,
        ]),
      ).toEqual([
        ["/a.jpg", "under"],
        [`/${key}.jpg`, "pending"],
      ]);
      expect(
        [...container.querySelectorAll<HTMLImageElement>(".bf-audio-backdrop img")].map((i) => [
          i.getAttribute("src"),
          i.dataset.state,
        ]),
      ).toEqual([
        ["/a.jpg", "under"],
        [`/${key}.jpg`, "pending"],
      ]);
    }
    const last = [...container.querySelectorAll(".bf-audio-artwork img")].at(-1)!;
    expect(last.getAttribute("src")).toBe("/e.jpg");
    fireEvent.load(last);
    fireEvent.load([...container.querySelectorAll(".bf-audio-backdrop img")].at(-1)!);
    act(() => vi.advanceTimersByTime(40));
    act(() => vi.advanceTimersByTime(900));
    expect(container.querySelectorAll(".bf-audio-meta-layer")).toHaveLength(1);
    expect(
      [...container.querySelectorAll<HTMLImageElement>(".bf-audio-artwork img")].map((i) => [
        i.getAttribute("src"),
        i.dataset.state,
      ]),
    ).toEqual([["/e.jpg", "in"]]);
    expect(
      [...container.querySelectorAll<HTMLImageElement>(".bf-audio-backdrop img")].map((i) => [
        i.getAttribute("src"),
        i.dataset.state,
      ]),
    ).toEqual([["/e.jpg", "in"]]);
  });
});

describe("AudioStage lyrics view layout", () => {
  it("uses a bounded left column without inline-size containment and collapses dimmed secondary slots", () => {
    const css = readFileSync(join(__dirname, "player-deferred.css"), "utf8");
    const cardStart = css.indexOf(".bf-audio-card.has-lyrics {");
    expect(cardStart).toBeGreaterThan(-1);
    const cardRule = css.slice(cardStart, css.indexOf("}", cardStart) + 1);
    expect(cardRule).toContain("grid-template-columns: clamp(220px, 26vw, 320px) minmax(0, 1fr);");
    expect(cardRule).toContain("grid-template-rows: auto auto;");
    expect(cardRule).toContain("align-content: center;");

    const artStart = css.indexOf(".bf-audio-card.has-lyrics .bf-audio-artwork {");
    const artRule = css.slice(artStart, css.indexOf("}", artStart) + 1);
    expect(artRule).toContain("align-self: start;");
    expect(artRule).toContain("max-width: min(300px, 36dvh);");

    const metaStart = css.indexOf(".bf-audio-card.has-lyrics .bf-audio-meta {");
    const metaRule = css.slice(metaStart, css.indexOf("}", metaStart) + 1);
    expect(metaRule).toContain("contain: none;");
    expect(css).not.toMatch(/\.bf-audio-card\.has-lyrics[^}]*contain:\s*inline-size/);

    const infoStart = css.indexOf(".bf-audio-card.has-lyrics .bf-audio-info {");
    const infoRule = css.slice(infoStart, css.indexOf("}", infoStart) + 1);
    expect(infoRule).toContain("grid-column: 1;");
    expect(infoRule).toContain("grid-row: 2;");

    expect(css).toContain(
      "@media (min-width: 641px) {\n  .bf-audio-card.has-lyrics:not(:has(.bf-audio-artwork)) .bf-audio-info {",
    );
    expect(css).toContain("--bf-idle-secondary-height: 0px;");
    expect(css).toContain(
      ".bf-player-stage.is-chrome-dim\n  .bf-audio-card.has-lyrics\n  .bf-audio-slot:has(.bf-audio-collections, .bf-audio-others)",
    );
  });
});
