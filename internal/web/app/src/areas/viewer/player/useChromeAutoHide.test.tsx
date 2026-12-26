import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import { act, fireEvent, render } from "@testing-library/react";
import { useRef } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { idleChromeClass, useChromeAutoHide } from "./useChromeAutoHide";
import { isAnyGaplessPlaying } from "./useGaplessAudio";

vi.mock("./useGaplessAudio", async (importOriginal) => {
  const actual = await importOriginal<typeof import("./useGaplessAudio")>();
  return {
    ...actual,
    isAnyGaplessPlaying: vi.fn(actual.isAnyGaplessPlaying),
  };
});

const actualGapless =
  await vi.importActual<typeof import("./useGaplessAudio")>("./useGaplessAudio");

function Harness({ sharesPage }: { sharesPage?: boolean }) {
  const stageRef = useRef<HTMLDivElement>(null);
  const videoRef = useRef<HTMLVideoElement>(null);
  const { chromeHidden } = useChromeAutoHide({
    stageRef,
    videoRef,
    menuOpen: false,
    sharesPage,
  });
  return (
    <div ref={stageRef} data-testid="stage" data-hidden={String(chromeHidden)}>
      <video ref={videoRef} />
      <button type="button">Settings</button>
    </div>
  );
}

function playingVideo(container: HTMLElement): HTMLVideoElement {
  const video = container.querySelector("video") as HTMLVideoElement;
  Object.defineProperty(video, "paused", { configurable: true, get: () => false });
  return video;
}

describe("useChromeAutoHide (CORE-2322)", () => {
  beforeEach(() => {
    vi.useFakeTimers();
    vi.mocked(isAnyGaplessPlaying).mockImplementation(actualGapless.isAnyGaplessPlaying);
  });
  afterEach(() => {
    vi.useRealTimers();
  });

  it("reveals the hidden chrome on a press with no pointer move before it", () => {
    const { container, getByTestId, getByRole } = render(<Harness />);
    const video = playingVideo(container);
    act(() => {
      video.dispatchEvent(new Event("play"));
    });
    act(() => {
      vi.advanceTimersByTime(3500);
    });
    expect(getByTestId("stage").dataset.hidden).toBe("true");
    fireEvent.pointerDown(getByRole("button", { name: "Settings" }));
    expect(getByTestId("stage").dataset.hidden).toBe("false");
  });

  it("leaves hidden controls clickable for a mouse and blocks only touch", () => {
    for (const [file, selector] of [
      [
        "src/areas/viewer/player/player-deferred.css",
        ".bf-player-stage.is-chrome-hidden .bf-transport *",
      ],
      [
        "src/components/chrome/chrome.css",
        "main:has(> .bf-player-stage.is-chrome-hidden) > .bf-player-bar > *",
      ],
    ]) {
      const css = readFileSync(resolve(process.cwd(), file), "utf8");
      const rule = css.indexOf(`${selector} {\n    pointer-events: none;`);
      expect(rule, file).toBeGreaterThan(-1);
      const guard = css.lastIndexOf("@media not all and (pointer: fine) {", rule);
      expect(guard, file).toBeGreaterThan(-1);
      expect(css.slice(guard, rule).includes("}"), file).toBe(false);
    }
  });

  it("rebinds to the new stage and video after an error screen and a retry", () => {
    function Remount({ mounted }: { mounted: boolean }) {
      const stageRef = useRef<HTMLDivElement>(null);
      const videoRef = useRef<HTMLVideoElement>(null);
      const { chromeHidden } = useChromeAutoHide({
        stageRef,
        videoRef,
        menuOpen: false,
        mounted,
      });
      return mounted ? (
        <div ref={stageRef} data-testid="stage" data-hidden={String(chromeHidden)}>
          <video ref={videoRef} />
        </div>
      ) : (
        <p>Playback failed</p>
      );
    }
    const { container, getByTestId, rerender } = render(<Remount mounted />);
    rerender(<Remount mounted={false} />);
    rerender(<Remount mounted />);
    const video = playingVideo(container);
    act(() => {
      video.dispatchEvent(new Event("play"));
    });
    act(() => {
      vi.advanceTimersByTime(3500);
    });
    expect(getByTestId("stage").dataset.hidden).toBe("true");
    fireEvent.pointerMove(getByTestId("stage"));
    expect(getByTestId("stage").dataset.hidden).toBe("false");
  });

  it("reveals hidden chrome when focus or pointer interaction hits the sibling player bar", () => {
    function PlayerLayout() {
      const stageRef = useRef<HTMLDivElement>(null);
      const videoRef = useRef<HTMLVideoElement>(null);
      const { chromeHidden } = useChromeAutoHide({ stageRef, videoRef, menuOpen: false });
      return (
        <main>
          <div className="bf-player-bar">
            <button type="button">Back</button>
          </div>
          <div ref={stageRef} data-testid="stage" data-hidden={String(chromeHidden)}>
            <video ref={videoRef} />
          </div>
        </main>
      );
    }
    const { container, getByRole, getByTestId } = render(<PlayerLayout />);
    const video = playingVideo(container);
    act(() => {
      video.dispatchEvent(new Event("play"));
    });
    act(() => {
      vi.advanceTimersByTime(3500);
    });
    expect(getByTestId("stage").dataset.hidden).toBe("true");
    fireEvent.focusIn(getByRole("button", { name: "Back" }));
    expect(getByTestId("stage").dataset.hidden).toBe("false");
  });

  it("hides chrome after 3s and ignores shadow pause events during gapless playback", () => {
    let gaplessActive = true;
    vi.mocked(isAnyGaplessPlaying).mockImplementation(() => gaplessActive);

    const { container, getByTestId } = render(<Harness />);
    const video = container.querySelector("video") as HTMLVideoElement;
    // Shadow <video> is paused while Web Audio plays gaplessly.
    expect(video.paused).toBe(true);

    act(() => {
      vi.advanceTimersByTime(3500);
    });
    expect(getByTestId("stage").dataset.hidden).toBe("true");

    // Shadow <video> pause event does not wake chrome while gapless continues.
    act(() => {
      video.dispatchEvent(new Event("pause"));
    });
    expect(getByTestId("stage").dataset.hidden).toBe("true");

    // When gapless ends, a real pause reveals chrome again.
    gaplessActive = false;
    act(() => {
      video.dispatchEvent(new Event("pause"));
    });
    expect(getByTestId("stage").dataset.hidden).toBe("false");
  });
});

// CORE-3351: the music stage dims instead of hiding when idle.
function AudioHarness({ ambient = false }: { ambient?: boolean }) {
  const stageRef = useRef<HTMLDivElement>(null);
  const videoRef = useRef<HTMLVideoElement>(null);
  const { chromeHidden } = useChromeAutoHide({
    stageRef,
    videoRef,
    menuOpen: false,
  });
  return (
    <div
      ref={stageRef}
      data-testid="stage"
      className={
        "bf-player-stage" +
        idleChromeClass({
          playing: true,
          chromeHidden,
          audioStage: true,
          ambient,
        })
      }
    >
      <video ref={videoRef} />
      <button type="button">Play</button>
    </div>
  );
}

describe("music stage idle dim (CORE-3351)", () => {
  beforeEach(() => {
    vi.useFakeTimers();
    vi.mocked(isAnyGaplessPlaying).mockImplementation(actualGapless.isAnyGaplessPlaying);
  });
  afterEach(() => {
    vi.useRealTimers();
  });

  function startPlaying(container: HTMLElement) {
    const video = playingVideo(container);
    act(() => {
      video.dispatchEvent(new Event("play"));
    });
    return video;
  }

  it("dims after the idle delay and wakes on activity", () => {
    const { container, getByTestId } = render(<AudioHarness />);
    startPlaying(container);
    const stage = getByTestId("stage");
    act(() => {
      vi.advanceTimersByTime(2500);
    });
    expect(stage.className).not.toContain("is-chrome-dim");
    act(() => {
      vi.advanceTimersByTime(1000);
    });
    expect(stage.className).toContain("is-chrome-dim");
    expect(stage.className).not.toContain("is-chrome-hidden");

    fireEvent.pointerMove(stage);
    expect(stage.className).not.toContain("is-chrome-dim");

    act(() => {
      vi.advanceTimersByTime(3500);
    });
    expect(stage.className).toContain("is-chrome-dim");
    fireEvent.keyDown(window, { key: "a" });
    expect(stage.className).not.toContain("is-chrome-dim");
  });

  it("never dims while paused", () => {
    const { container, getByTestId } = render(<AudioHarness />);
    const video = startPlaying(container);
    Object.defineProperty(video, "paused", {
      configurable: true,
      get: () => true,
    });
    act(() => {
      video.dispatchEvent(new Event("pause"));
    });
    act(() => {
      vi.advanceTimersByTime(10_000);
    });
    expect(getByTestId("stage").className).not.toContain("is-chrome-dim");
  });

  it("leaves Ambient mode to its own idle and video to hiding", () => {
    expect(
      idleChromeClass({
        playing: true,
        chromeHidden: true,
        audioStage: true,
        ambient: true,
      }),
    ).toBe("");
    expect(
      idleChromeClass({
        playing: true,
        chromeHidden: true,
        audioStage: false,
        ambient: false,
      }),
    ).toBe(" is-chrome-hidden");
    expect(
      idleChromeClass({
        playing: false,
        chromeHidden: true,
        audioStage: true,
        ambient: false,
      }),
    ).toBe("");
    expect(
      idleChromeClass({
        playing: true,
        chromeHidden: true,
        audioStage: true,
        ambient: false,
        alwaysVisible: true,
      }),
    ).toBe("");
  });

  it("suppresses idle auto-hide when alwaysVisible is true", () => {
    function AlwaysVisibleHarness() {
      const stageRef = useRef<HTMLDivElement>(null);
      const videoRef = useRef<HTMLVideoElement>(null);
      const { chromeHidden } = useChromeAutoHide({
        stageRef,
        videoRef,
        menuOpen: false,
        alwaysVisible: true,
      });
      return (
        <div ref={stageRef} data-testid="stage" data-hidden={String(chromeHidden)}>
          <video ref={videoRef} />
        </div>
      );
    }
    const { container, getByTestId } = render(<AlwaysVisibleHarness />);
    startPlaying(container);
    act(() => {
      vi.advanceTimersByTime(10_000);
    });
    expect(getByTestId("stage").dataset.hidden).toBe("false");
  });

  it("dims to translucent, stays up under the pointer, focus or an open menu, and skips the fade for reduced motion", () => {
    const css = readFileSync(
      resolve(process.cwd(), "src/areas/viewer/player/player-deferred.css"),
      "utf8",
    );
    const start = css.indexOf("main:has(> .bf-player-stage.is-chrome-dim):not(");
    expect(start).toBeGreaterThan(-1);
    const block = css.slice(start, css.indexOf("}", css.indexOf(") {", start)) + 1);
    for (const awake of [
      ".bf-player-bar :focus-visible",
      ".bf-player-stage :focus-visible",
      ".bf-queue-drawer",
      '[aria-expanded="true"]',
    ]) {
      expect(block).toContain(awake);
    }
    // Hover wakes only on hover-capable input: a tap leaves a sticky :hover.
    expect(block).not.toContain(":hover");
    const hover = css.indexOf("@media (hover: hover) {", start);
    expect(hover).toBeGreaterThan(-1);
    const hoverBlock = css.slice(hover, css.indexOf("}", hover) + 1);
    expect(hoverBlock).toContain(".bf-transport:hover");
    expect(hoverBlock).toContain(".bf-player-bar:hover");
    expect(hoverBlock).toContain("--bf-idle-chrome: initial;");
    // Touch hit-testing follows the same awake conditions as the opacity.
    const touch = css.indexOf("@media not all and (pointer: fine) {", start);
    const touchBlock = css.slice(touch, css.indexOf("pointer-events: none;", touch));
    expect(touchBlock.split(".bf-player-stage :focus-visible").length - 1).toBe(3);
    expect(touchBlock).toContain(".bf-audio-info");
    expect(touchBlock.split('[aria-expanded="true"]').length - 1).toBe(3);
    const chrome = Number(/--bf-idle-chrome:\s*([\d.]+)/.exec(block)?.[1]);
    const card = Number(/--bf-idle-card:\s*([\d.]+)/.exec(block)?.[1]);
    const timeline = Number(/--bf-idle-timeline:\s*([\d.]+)/.exec(block)?.[1]);
    const secondary = Number(/--bf-idle-secondary:\s*([\d.]+)/.exec(block)?.[1]);
    expect(chrome).toBeGreaterThan(0);
    expect(chrome).toBeLessThanOrEqual(0.3);
    expect(card).toBeGreaterThan(chrome);
    expect(card).toBeLessThan(1);
    expect(timeline).toBeGreaterThan(chrome);
    expect(timeline).toBeLessThan(1);
    expect(secondary).toBe(0);
    expect(hoverBlock).toContain("--bf-idle-timeline: initial;");
    expect(hoverBlock).toContain("--bf-idle-secondary: initial;");

    for (const selector of [
      ".bf-player-stage.is-chrome-dim .bf-transport .bf-scrub-row",
      ".bf-player-stage.is-chrome-dim .bf-transport .bf-controls",
      ".bf-player-stage.is-chrome-dim .bf-transport .bf-player-meta",
      ".bf-player-stage.is-chrome-dim .bf-audio-position-row",
      ".bf-player-stage.is-chrome-dim .bf-audio-collections",
      ".bf-player-stage.is-chrome-dim .bf-audio-others",
      ".bf-player-stage.is-chrome-dim .bf-audio-details",
    ]) {
      expect(css).toContain(selector);
    }
    const timelineRuleStart = css.indexOf(
      ".bf-player-stage.is-chrome-dim .bf-transport .bf-scrub-row",
    );
    const timelineRule = css.slice(timelineRuleStart, css.indexOf("}", timelineRuleStart) + 1);
    expect(timelineRule).toContain("opacity: var(--bf-idle-timeline, 1);");
    const controlsRuleStart = css.indexOf(
      ".bf-player-stage.is-chrome-dim .bf-transport .bf-controls",
    );
    const controlsRule = css.slice(controlsRuleStart, css.indexOf("}", controlsRuleStart) + 1);
    expect(controlsRule).toContain("opacity: var(--bf-idle-secondary, 1);");
    const secondaryRuleStart = css.indexOf(".bf-player-stage.is-chrome-dim .bf-audio-position-row");
    const secondaryRule = css.slice(secondaryRuleStart, css.indexOf("}", secondaryRuleStart) + 1);
    expect(secondaryRule).toContain("opacity: var(--bf-idle-secondary, 1);");
    expect(css).toContain(
      ".bf-player-stage.is-chrome-dim .bf-audio-stage:has(.bf-audio-visualizer-canvas) .bf-audio-info",
    );

    const reduced = css.indexOf("@media (prefers-reduced-motion: reduce) {", start);
    const reducedBlock = css.slice(reduced, css.indexOf("}", reduced) + 1);
    expect(reducedBlock).toContain(".bf-player-stage.is-chrome-dim .bf-transport");
    expect(reducedBlock).toContain(".bf-player-stage.is-chrome-dim .bf-transport .bf-scrub-row");
    expect(reducedBlock).toContain(".bf-player-stage.is-chrome-dim .bf-transport .bf-controls");
    expect(reducedBlock).toContain(".bf-player-stage.is-chrome-dim .bf-transport .bf-player-meta");
    expect(reducedBlock).toContain(".bf-player-stage.is-chrome-dim .bf-audio-artwork");
    expect(reducedBlock).toContain(".bf-player-stage.is-chrome-dim .bf-audio-position-row");
    expect(reducedBlock).toContain(".bf-player-stage.is-chrome-dim .bf-audio-collections");
    expect(reducedBlock).toContain(".bf-player-stage.is-chrome-dim .bf-audio-others");
    expect(reducedBlock).toContain(".bf-player-stage.is-chrome-dim .bf-audio-details");
    expect(reducedBlock).toContain("transition: none;");
  });
});

describe("a player that shares its page (CORE-4977)", () => {
  it("shows its controls for keys pressed inside it only", () => {
    vi.useFakeTimers();
    try {
      const { container, getByTestId } = render(<Harness sharesPage />);
      fireEvent(playingVideo(container), new Event("play"));
      act(() => vi.advanceTimersByTime(60_000));
      const stage = getByTestId("stage");
      expect(stage.dataset.hidden).toBe("true");
      fireEvent.keyDown(document.body, { key: "ArrowDown" });
      expect(stage.dataset.hidden).toBe("true");
      fireEvent.keyDown(stage, { key: "ArrowDown" });
      expect(stage.dataset.hidden).toBe("false");
    } finally {
      vi.useRealTimers();
    }
  });
});
