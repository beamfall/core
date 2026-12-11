import "@testing-library/jest-dom/vitest";
import { act, fireEvent, render, screen } from "@testing-library/react";
import { createRef } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { I18nProvider } from "@/lib/i18n";
import { AirPlayControl } from "./AirPlayControl";

type AirPlayTestVideo = HTMLVideoElement & {
  webkitShowPlaybackTargetPicker?: ReturnType<typeof vi.fn>;
  webkitCurrentPlaybackTargetIsWireless?: boolean;
};

const win = window as unknown as Record<string, unknown>;

function installWebKitAirPlay() {
  win.WebKitPlaybackTargetAvailabilityEvent = class extends Event {};
}

function renderControl() {
  const videoRef = createRef<HTMLVideoElement>();
  const video = document.createElement("video") as AirPlayTestVideo;
  const showPicker = vi.fn();
  video.webkitShowPlaybackTargetPicker = showPicker;
  video.webkitCurrentPlaybackTargetIsWireless = false;
  (videoRef as { current: HTMLVideoElement | null }).current = video;
  const view = render(
    <I18nProvider>
      <AirPlayControl videoRef={videoRef} />
    </I18nProvider>,
  );
  return { video, showPicker, ...view };
}

function fireAvailability(video: HTMLVideoElement, availability: string) {
  act(() => {
    video.dispatchEvent(
      Object.assign(new Event("webkitplaybacktargetavailabilitychanged"), { availability }),
    );
  });
}

afterEach(() => {
  delete win.WebKitPlaybackTargetAvailabilityEvent;
});

describe("AirPlayControl", () => {
  it("stays hidden when WebKitPlaybackTargetAvailabilityEvent is missing", () => {
    const { video } = renderControl();
    expect(screen.queryByRole("button", { name: "AirPlay" })).not.toBeInTheDocument();

    fireAvailability(video, "available");
    expect(screen.queryByRole("button", { name: "AirPlay" })).not.toBeInTheDocument();
  });

  it("stays hidden until availability becomes available, and hides again on not-available", () => {
    installWebKitAirPlay();
    const { video } = renderControl();
    expect(screen.queryByRole("button", { name: "AirPlay" })).not.toBeInTheDocument();

    fireAvailability(video, "not-available");
    expect(screen.queryByRole("button", { name: "AirPlay" })).not.toBeInTheDocument();

    fireAvailability(video, "available");
    const button = screen.getByRole("button", { name: "AirPlay" });
    expect(button).toBeInTheDocument();
    expect(button).toHaveAttribute("type", "button");
    expect(button).toHaveAttribute("aria-pressed", "false");
    expect(button).toHaveClass("bf-control", "is-icon");
    expect(button).not.toHaveClass("is-active");

    fireAvailability(video, "not-available");
    expect(screen.queryByRole("button", { name: "AirPlay" })).not.toBeInTheDocument();
  });

  it("calls webkitShowPlaybackTargetPicker when clicked", () => {
    installWebKitAirPlay();
    const { video, showPicker } = renderControl();
    fireAvailability(video, "available");

    fireEvent.click(screen.getByRole("button", { name: "AirPlay" }));
    expect(showPicker).toHaveBeenCalledTimes(1);
  });

  it("flips aria-pressed, active class and aria-label on wireless target changes", () => {
    installWebKitAirPlay();
    const { video } = renderControl();
    fireAvailability(video, "available");

    video.webkitCurrentPlaybackTargetIsWireless = true;
    act(() => {
      video.dispatchEvent(new Event("webkitcurrentplaybacktargetiswireless"));
    });

    const routedButton = screen.getByRole("button", {
      name: "Playing over AirPlay. Choose another device",
    });
    expect(routedButton).toHaveAttribute("aria-pressed", "true");
    expect(routedButton).toHaveClass("bf-control", "is-icon", "is-active");

    video.webkitCurrentPlaybackTargetIsWireless = false;
    act(() => {
      video.dispatchEvent(new Event("webkitcurrentplaybacktargetiswirelesschanged"));
    });

    const idleButton = screen.getByRole("button", { name: "AirPlay" });
    expect(idleButton).toHaveAttribute("aria-pressed", "false");
    expect(idleButton).not.toHaveClass("is-active");
  });

  it("removes video listeners on unmount", () => {
    installWebKitAirPlay();
    const { video, unmount } = renderControl();
    const removeSpy = vi.spyOn(video, "removeEventListener");

    unmount();

    const removedEvents = removeSpy.mock.calls.map(([type]) => type);
    expect(removedEvents).toContain("webkitplaybacktargetavailabilitychanged");
    expect(removedEvents).toContain("webkitcurrentplaybacktargetiswireless");
  });
});
