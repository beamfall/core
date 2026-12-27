import "@testing-library/jest-dom/vitest";
import { act, fireEvent, render, renderHook, screen } from "@testing-library/react";
import { createRef } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { I18nProvider } from "@/lib/i18n";
import { PlayingNextCard } from "./PlayingNextCard";
import { UpNextDrawer } from "./UpNextDrawer";
import {
  AMBIENT_IDLE_MS,
  AMBIENT_TRACK_WAKE_MS,
  useAmbientChoice,
  useAmbientIdle,
} from "./useAmbient";
import {
  activeGaplessMediaID,
  heardDuration,
  heardTime,
  isGaplessPlaying,
} from "./useGaplessAudio";
import { usePlayingNext } from "./usePlayingNext";

vi.mock("./useGaplessAudio", async (importOriginal) => {
  const actual = await importOriginal<typeof import("./useGaplessAudio")>();
  return {
    ...actual,
    activeGaplessMediaID: vi.fn(actual.activeGaplessMediaID),
    heardDuration: vi.fn(actual.heardDuration),
    heardTime: vi.fn(actual.heardTime),
    isGaplessPlaying: vi.fn(actual.isGaplessPlaying),
  };
});

const actualGapless =
  await vi.importActual<typeof import("./useGaplessAudio")>("./useGaplessAudio");

// Now Playing neighbours, Playing next and Ambient mode (CORE-3216).

class FakeVideo {
  currentTime = 0;
  duration = 200;
  ended = false;
  private listeners = new Map<string, Set<() => void>>();
  addEventListener(type: string, cb: () => void) {
    if (!this.listeners.has(type)) this.listeners.set(type, new Set());
    this.listeners.get(type)?.add(cb);
  }
  removeEventListener(type: string, cb: () => void) {
    this.listeners.get(type)?.delete(cb);
  }
  emit(type: string) {
    for (const cb of this.listeners.get(type) ?? []) cb();
  }
  at(currentTime: number) {
    this.currentTime = currentTime;
    this.emit("timeupdate");
  }
}

function playingNext(enabled = true, itemKey = "a") {
  const video = new FakeVideo();
  const ref = createRef<HTMLVideoElement>();
  (ref as { current: unknown }).current = video;
  const view = renderHook(
    ({ key, on }) => usePlayingNext({ videoRef: ref, itemKey: key, enabled: on }),
    { initialProps: { key: itemKey, on: enabled } },
  );
  return { video, view };
}

describe("usePlayingNext", () => {
  it("shows over the final 12 seconds and reports what is left", () => {
    const { video, view } = playingNext();
    act(() => video.at(150));
    expect(view.result.current.visible).toBe(false);
    act(() => video.at(190));
    expect(view.result.current.visible).toBe(true);
    expect(view.result.current.remaining).toBe(10);
  });

  it("hides on a seek back out of the window and once the item ended", () => {
    const { video, view } = playingNext();
    act(() => video.at(195));
    act(() => video.at(20));
    expect(view.result.current.visible).toBe(false);
    act(() => video.at(199));
    video.ended = true;
    act(() => video.emit("ended"));
    expect(view.result.current.visible).toBe(false);
  });

  it("stays hidden for items shorter than the window and when disabled", () => {
    const short = playingNext();
    short.video.duration = 8;
    act(() => short.video.at(4));
    expect(short.view.result.current.visible).toBe(false);
    const off = playingNext(false);
    act(() => off.video.at(195));
    expect(off.view.result.current.visible).toBe(false);
  });

  it("dismisses for the rest of the item and re-arms on the next one", () => {
    const { video, view } = playingNext();
    act(() => video.at(195));
    act(() => view.result.current.dismiss());
    act(() => video.at(196));
    expect(view.result.current.visible).toBe(false);
    view.rerender({ key: "b", on: true });
    act(() => video.at(196));
    expect(view.result.current.visible).toBe(true);
  });

  it("tracks heardTime and heardDuration on a 500ms tick during gapless playback", () => {
    vi.useFakeTimers();
    let webAudioTime = 170;
    let gaplessActive = true;
    vi.mocked(activeGaplessMediaID).mockImplementation(() => (gaplessActive ? "m2" : ""));
    vi.mocked(isGaplessPlaying).mockImplementation((_v, id) => gaplessActive && id === "m2");
    vi.mocked(heardTime).mockImplementation(() => webAudioTime);
    vi.mocked(heardDuration).mockImplementation(() => 200);
    try {
      const { video, view } = playingNext();
      video.duration = Number.NaN;
      video.ended = true;
      act(() => {
        vi.advanceTimersByTime(500);
      });
      expect(view.result.current.visible).toBe(false);

      webAudioTime = 191;
      act(() => {
        vi.advanceTimersByTime(500);
      });
      expect(view.result.current.visible).toBe(true);
      expect(view.result.current.remaining).toBe(9);

      gaplessActive = false;
      act(() => {
        vi.advanceTimersByTime(500);
      });
      expect(view.result.current.visible).toBe(false);
    } finally {
      vi.useRealTimers();
      vi.mocked(activeGaplessMediaID).mockImplementation(actualGapless.activeGaplessMediaID);
      vi.mocked(isGaplessPlaying).mockImplementation(actualGapless.isGaplessPlaying);
      vi.mocked(heardTime).mockImplementation(actualGapless.heardTime);
      vi.mocked(heardDuration).mockImplementation(actualGapless.heardDuration);
    }
  });
});

describe("PlayingNextCard", () => {
  it("names the region once and keeps the ticking seconds visual only", () => {
    const onPlay = vi.fn();
    const onDismiss = vi.fn();
    render(
      <I18nProvider initialLocale="en">
        <PlayingNextCard
          title="Closing Track"
          remaining={6.2}
          onPlay={onPlay}
          onDismiss={onDismiss}
        />
      </I18nProvider>,
    );
    const region = screen.getByRole("region", { name: "Playing next: Closing Track" });
    expect(region.querySelector(".bf-playing-next-ring")).toHaveAttribute("aria-hidden", "true");
    expect(region).toHaveTextContent("7");
    fireEvent.click(screen.getByRole("button", { name: "Play now" }));
    expect(onPlay).toHaveBeenCalledOnce();
    fireEvent.click(screen.getByRole("button", { name: "Dismiss" }));
    expect(onDismiss).toHaveBeenCalledOnce();
  });
  it("shows the next item's picture and artist, and drops a picture that fails", () => {
    render(
      <I18nProvider initialLocale="en">
        <PlayingNextCard
          title="Closing Track"
          artist="Ann"
          artworkURL="/art/closing.jpg"
          remaining={4}
          onDismiss={() => {}}
        />
      </I18nProvider>,
    );
    const region = screen.getByRole("region", { name: "Playing next: Closing Track by Ann" });
    expect(region).toHaveTextContent("Ann");
    const art = region.querySelector(".bf-playing-next-art");
    expect(art).toHaveAttribute("src", "/art/closing.jpg");
    expect(art).toHaveAttribute("alt", "");
    if (art) fireEvent.error(art);
    expect(region.querySelector(".bf-playing-next-art")).toBeNull();
  });
});

describe("UpNextDrawer", () => {
  const items = [
    { id: "1", title: "One" },
    { id: "2", title: "Two" },
    { id: "3", title: "Three" },
    { id: "4", title: "Four" },
  ];

  it("renders one fixed ordered playlist with before/now/next rows, track numbers, and replayable played rows", () => {
    const onPick = vi.fn();
    const onClose = vi.fn();
    const scrollTo = vi.fn();
    Element.prototype.scrollTo = scrollTo;
    const clientHeightDesc = Object.getOwnPropertyDescriptor(HTMLElement.prototype, "clientHeight");
    const offsetTopDesc = Object.getOwnPropertyDescriptor(HTMLElement.prototype, "offsetTop");
    const offsetHeightDesc = Object.getOwnPropertyDescriptor(HTMLElement.prototype, "offsetHeight");
    Object.defineProperty(HTMLElement.prototype, "clientHeight", {
      configurable: true,
      get: () => 80,
    });
    Object.defineProperty(HTMLElement.prototype, "offsetTop", {
      configurable: true,
      get(this: HTMLElement) {
        if (this.dataset?.state === "now") return this.textContent?.includes("Four") ? 120 : 90;
        return 0;
      },
    });
    Object.defineProperty(HTMLElement.prototype, "offsetHeight", {
      configurable: true,
      get: () => 32,
    });
    try {
      const { rerender } = render(
        <I18nProvider initialLocale="en">
          <UpNextDrawer items={items} currentID="3" onPick={onPick} onClose={onClose} />
        </I18nProvider>,
      );
      const drawer = screen.getByRole("complementary", { name: "Playlist" });
      expect(screen.getByRole("heading", { name: "Playlist" })).toBeInTheDocument();
      expect(drawer).not.toHaveTextContent("Played before");
      expect(drawer).not.toHaveTextContent("Playing now");
      expect(drawer.querySelector(".bf-queue-drawer-active-pill")).not.toBeNull();

      const rowButtons = [...drawer.querySelectorAll<HTMLButtonElement>(".bf-queue-drawer-row")];
      expect(rowButtons.map((b) => b.dataset.state)).toEqual(["before", "before", "now", "next"]);
      expect(
        [...drawer.querySelectorAll(".bf-queue-drawer-num")].map((n) => n.textContent),
      ).toEqual(["1", "2", "3", "4"]);

      const nowBtn = screen.getByRole("button", { name: "Three" });
      expect(nowBtn).toHaveAttribute("aria-current", "true");
      expect(nowBtn).toBeDisabled();

      // Played tracks remain clickable to replay.
      fireEvent.click(screen.getByRole("button", { name: "One" }));
      expect(onPick).toHaveBeenCalledWith(items[0]);

      fireEvent.click(screen.getByRole("button", { name: "Four" }));
      expect(onPick).toHaveBeenCalledWith(items[3]);

      expect(screen.getByRole("button", { name: "Dismiss" })).toHaveFocus();
      expect(scrollTo).toHaveBeenCalledWith({ top: 42, behavior: "smooth" });

      rerender(
        <I18nProvider initialLocale="en">
          <UpNextDrawer items={items} currentID="4" onPick={onPick} onClose={onClose} />
        </I18nProvider>,
      );
      expect(screen.getByRole("button", { name: "Four" })).toHaveAttribute("aria-current", "true");
      expect(scrollTo).toHaveBeenCalledTimes(2);
      expect(scrollTo).toHaveBeenLastCalledWith({ top: 72, behavior: "smooth" });

      fireEvent.keyDown(drawer, { key: "Escape" });
      expect(onClose).toHaveBeenCalledOnce();
    } finally {
      Reflect.deleteProperty(Element.prototype, "scrollTo");
      if (clientHeightDesc) {
        Object.defineProperty(HTMLElement.prototype, "clientHeight", clientHeightDesc);
      } else {
        Reflect.deleteProperty(HTMLElement.prototype, "clientHeight");
      }
      if (offsetTopDesc) {
        Object.defineProperty(HTMLElement.prototype, "offsetTop", offsetTopDesc);
      } else {
        Reflect.deleteProperty(HTMLElement.prototype, "offsetTop");
      }
      if (offsetHeightDesc) {
        Object.defineProperty(HTMLElement.prototype, "offsetHeight", offsetHeightDesc);
      } else {
        Reflect.deleteProperty(HTMLElement.prototype, "offsetHeight");
      }
    }
  });

  it("shows each playlist length on its track, including after reordering, and omits missing times", () => {
    const tracks = [
      { id: "1", title: "One", durationSeconds: 203 },
      { id: "2", title: "Two", durationSeconds: 0 },
      { id: "3", title: "Three", durationSeconds: 3723 },
      { id: "4", title: "Four" },
    ];
    const pick = vi.fn();
    render(
      <I18nProvider initialLocale="en">
        <UpNextDrawer
          items={tracks}
          upcoming={[tracks[2]!, tracks[3]!, tracks[1]!]}
          currentID="1"
          onPick={pick}
          onClose={vi.fn()}
        />
      </I18nProvider>,
    );
    const current = screen.getByRole("button", { name: "One" });
    expect(current).toHaveAccessibleDescription("3:23");
    expect(current).toHaveAttribute("aria-current", "true");
    expect(screen.getByRole("button", { name: "Three" })).toHaveAccessibleDescription("1:02:03");
    expect(screen.getByRole("button", { name: "Two" })).not.toHaveAccessibleDescription();
    expect(screen.getByRole("button", { name: "Four" })).not.toHaveAccessibleDescription();
    expect(screen.queryByText("0:00")).toBeNull();
    fireEvent.click(screen.getByText("1:02:03"));
    expect(pick).toHaveBeenCalledWith(tracks[2]);
  });

  it("renders a pin toggle with aria-pressed and invokes onPinToggle", () => {
    const onPinToggle = vi.fn();
    const { rerender } = render(
      <I18nProvider initialLocale="en">
        <UpNextDrawer
          items={items}
          currentID="2"
          pinned={false}
          onPinToggle={onPinToggle}
          onPick={vi.fn()}
          onClose={vi.fn()}
        />
      </I18nProvider>,
    );
    const pinBtn = screen.getByRole("button", { name: "Pin playlist" });
    expect(pinBtn).toHaveAttribute("aria-pressed", "false");
    expect(pinBtn).toHaveAttribute("title", "Pin playlist");
    fireEvent.click(pinBtn);
    expect(onPinToggle).toHaveBeenCalledOnce();

    rerender(
      <I18nProvider initialLocale="en">
        <UpNextDrawer
          items={items}
          currentID="2"
          pinned
          onPinToggle={onPinToggle}
          onPick={vi.fn()}
          onClose={vi.fn()}
        />
      </I18nProvider>,
    );
    const unpinBtn = screen.getByRole("button", { name: "Unpin playlist" });
    expect(unpinBtn).toHaveAttribute("aria-pressed", "true");
    expect(unpinBtn).toHaveAttribute("title", "Unpin playlist");
  });

  it("renders per-row always-skip toggles, marks skipped rows, and lets skipped rows be clicked", () => {
    const onPick = vi.fn();
    const onToggleSkip = vi.fn();
    render(
      <I18nProvider initialLocale="en">
        <UpNextDrawer
          items={items}
          currentID="1"
          skippedIDs={new Set(["2"])}
          onToggleSkip={onToggleSkip}
          onPick={onPick}
          onClose={vi.fn()}
        />
      </I18nProvider>,
    );

    const skippedBtn = screen.getByRole("button", { name: "Stop skipping Two" });
    expect(skippedBtn).toHaveAttribute("aria-pressed", "true");
    expect(skippedBtn).toHaveAttribute("title", "Stop skipping");
    expect(skippedBtn.closest("li")).toHaveAttribute("data-skipped", "true");

    const unskippedBtn = screen.getByRole("button", { name: "Always skip Three" });
    expect(unskippedBtn).toHaveAttribute("aria-pressed", "false");
    expect(unskippedBtn).toHaveAttribute("title", "Always skip");
    expect(unskippedBtn.closest("li")).not.toHaveAttribute("data-skipped");

    fireEvent.click(unskippedBtn);
    expect(onToggleSkip).toHaveBeenCalledWith(items[2]);

    // Clicking a skipped track row still plays it on demand.
    fireEvent.click(screen.getByRole("button", { name: "Two" }));
    expect(onPick).toHaveBeenCalledWith(items[1]);
  });

  it("measures active pill and scroll position relative to the tracklist when row.offsetTop is 0 inside a positioned li", () => {
    const scrollTo = vi.fn();
    Element.prototype.scrollTo = scrollTo;
    const clientHeightDesc = Object.getOwnPropertyDescriptor(HTMLElement.prototype, "clientHeight");
    const offsetTopDesc = Object.getOwnPropertyDescriptor(HTMLElement.prototype, "offsetTop");
    const offsetHeightDesc = Object.getOwnPropertyDescriptor(HTMLElement.prototype, "offsetHeight");
    const offsetParentDesc = Object.getOwnPropertyDescriptor(HTMLElement.prototype, "offsetParent");
    const getBcrSpy = vi
      .spyOn(HTMLElement.prototype, "getBoundingClientRect")
      .mockImplementation(function (this: HTMLElement) {
        if (this.classList.contains("bf-queue-drawer-tracklist")) {
          return new DOMRect(0, 50, 240, 80);
        }
        if (this.classList.contains("bf-queue-drawer-row")) {
          const list = this.closest<HTMLElement>(".bf-queue-drawer-tracklist");
          const scrollTop = list?.scrollTop ?? 0;
          const numText = this.querySelector(".bf-queue-drawer-num")?.textContent ?? "1";
          const idx = Number.parseInt(numText, 10) - 1;
          return new DOMRect(0, 50 + idx * 40 - scrollTop, 240, 36);
        }
        return new DOMRect(0, 0, 0, 0);
      });
    Object.defineProperty(HTMLElement.prototype, "clientHeight", {
      configurable: true,
      get: () => 80,
    });
    // Row buttons sit inside `position: relative` <li> items, so row.offsetTop is 0.
    Object.defineProperty(HTMLElement.prototype, "offsetTop", {
      configurable: true,
      get: () => 0,
    });
    Object.defineProperty(HTMLElement.prototype, "offsetHeight", {
      configurable: true,
      get: () => 36,
    });
    Object.defineProperty(HTMLElement.prototype, "offsetParent", {
      configurable: true,
      get(this: HTMLElement) {
        if (this.classList.contains("bf-queue-drawer-row")) {
          return this.parentElement;
        }
        return null;
      },
    });
    try {
      const { container, rerender } = render(
        <I18nProvider initialLocale="en">
          <UpNextDrawer items={items} currentID="1" onPick={vi.fn()} onClose={vi.fn()} />
        </I18nProvider>,
      );

      const pill = container.querySelector<HTMLElement>(".bf-queue-drawer-active-pill");
      expect(pill).not.toBeNull();
      expect(pill?.style.transform).toBe("translateY(0px)");
      expect(pill?.style.height).toBe("36px");

      rerender(
        <I18nProvider initialLocale="en">
          <UpNextDrawer items={items} currentID="4" onPick={vi.fn()} onClose={vi.fn()} />
        </I18nProvider>,
      );

      const movedPill = container.querySelector<HTMLElement>(".bf-queue-drawer-active-pill");
      expect(movedPill?.style.transform).toBe("translateY(120px)");
      expect(movedPill?.style.height).toBe("36px");
      expect(scrollTo).toHaveBeenLastCalledWith({ top: 76, behavior: "smooth" });
    } finally {
      getBcrSpy.mockRestore();
      Reflect.deleteProperty(Element.prototype, "scrollTo");
      if (clientHeightDesc) {
        Object.defineProperty(HTMLElement.prototype, "clientHeight", clientHeightDesc);
      } else {
        Reflect.deleteProperty(HTMLElement.prototype, "clientHeight");
      }
      if (offsetTopDesc) {
        Object.defineProperty(HTMLElement.prototype, "offsetTop", offsetTopDesc);
      } else {
        Reflect.deleteProperty(HTMLElement.prototype, "offsetTop");
      }
      if (offsetHeightDesc) {
        Object.defineProperty(HTMLElement.prototype, "offsetHeight", offsetHeightDesc);
      } else {
        Reflect.deleteProperty(HTMLElement.prototype, "offsetHeight");
      }
      if (offsetParentDesc) {
        Object.defineProperty(HTMLElement.prototype, "offsetParent", offsetParentDesc);
      } else {
        Reflect.deleteProperty(HTMLElement.prototype, "offsetParent");
      }
    }
  });
});

describe("UpNextDrawer play order", () => {
  const items = [
    { id: "1", title: "One" },
    { id: "2", title: "Two" },
    { id: "3", title: "Three" },
  ];

  it("lists the given play order, including items wrapped under repeat all", () => {
    render(
      <I18nProvider initialLocale="en">
        <UpNextDrawer
          items={items}
          upcoming={[items[0]!, items[1]!]}
          currentID="3"
          onPick={vi.fn()}
          onClose={vi.fn()}
        />
      </I18nProvider>,
    );
    const rows = screen.getAllByRole("button").map((b) => b.textContent);
    expect(rows.join("|")).toContain("One");
    expect(rows.join("|")).toContain("Two");
    expect(screen.getByRole("button", { name: "One" })).not.toHaveAttribute("aria-current");
  });
});

describe("Ambient mode", () => {
  beforeEach(() => {
    vi.useFakeTimers();
    window.localStorage.clear();
  });
  afterEach(() => {
    vi.useRealTimers();
  });

  it("remembers the choice in this browser", () => {
    const first = renderHook(() => useAmbientChoice());
    expect(first.result.current[0]).toBe(false);
    act(() => first.result.current[1](true));
    expect(renderHook(() => useAmbientChoice()).result.current[0]).toBe(true);
    act(() => first.result.current[1](false));
    expect(renderHook(() => useAmbientChoice()).result.current[0]).toBe(false);
  });

  it("goes idle without input and wakes on any", () => {
    const view = renderHook(() => useAmbientIdle(true, "a"));
    act(() => vi.advanceTimersByTime(AMBIENT_IDLE_MS - 1));
    expect(view.result.current).toBe(false);
    act(() => vi.advanceTimersByTime(1));
    expect(view.result.current).toBe(true);
    act(() => {
      window.dispatchEvent(new Event("pointermove"));
    });
    expect(view.result.current).toBe(false);
  });

  it("wakes on a track change and settles again sooner", () => {
    const view = renderHook(({ key }) => useAmbientIdle(true, key), {
      initialProps: { key: "a" },
    });
    act(() => vi.advanceTimersByTime(AMBIENT_IDLE_MS));
    expect(view.result.current).toBe(true);
    view.rerender({ key: "b" });
    expect(view.result.current).toBe(false);
    act(() => vi.advanceTimersByTime(AMBIENT_TRACK_WAKE_MS));
    expect(view.result.current).toBe(true);
  });

  it("never reports idle while off", () => {
    const view = renderHook(() => useAmbientIdle(false, "a"));
    act(() => vi.advanceTimersByTime(AMBIENT_IDLE_MS * 2));
    expect(view.result.current).toBe(false);
  });
});
