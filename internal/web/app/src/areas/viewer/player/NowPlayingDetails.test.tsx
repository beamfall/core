import { act, cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { I18nProvider } from "@/lib/i18n";
import { NowPlayingDetails } from "./NowPlayingDetails";

const queue = ["One", "Two", "Three", "Four", "Five"].map((title) => ({ id: title, title }));

afterEach(() => {
  vi.useRealTimers();
  cleanup();
});

describe("NowPlayingDetails Up next (CORE-3233)", () => {
  it("lists the whole queue when there is no drawer to open", () => {
    render(
      <I18nProvider initialLocale="en">
        <NowPlayingDetails upNext={queue} />
      </I18nProvider>,
    );
    expect(screen.getAllByRole("listitem")).toHaveLength(5);
    expect(screen.queryByRole("button", { name: "Up next" })).toBeNull();
  });

  it("shows a three-item glance whose heading opens the drawer", () => {
    const onSeeAll = vi.fn();
    render(
      <I18nProvider initialLocale="en">
        <NowPlayingDetails upNext={queue} onSeeAll={onSeeAll} />
      </I18nProvider>,
    );
    expect(screen.getAllByRole("listitem")).toHaveLength(3);
    fireEvent.click(screen.getByRole("button", { name: "Up next" }));
    expect(onSeeAll).toHaveBeenCalledTimes(1);
  });

  it("staggers row entrance, preserves Play button labels, and promotes on click", () => {
    vi.useFakeTimers();
    const onPlay = vi.fn();
    render(
      <I18nProvider initialLocale="en">
        <NowPlayingDetails upNext={queue.slice(0, 3)} onPlay={onPlay} />
      </I18nProvider>,
    );

    const items = screen.getAllByRole("listitem");
    expect(items.map((el) => el.style.getPropertyValue("--bf-upnext-index"))).toEqual([
      "0",
      "1",
      "2",
    ]);

    const second = screen.getByRole("button", { name: "Play Two" });
    expect(second.querySelector("svg[aria-hidden='true']")).not.toBeNull();
    expect(second.classList.contains("is-promoting")).toBe(false);

    fireEvent.click(second);
    expect(onPlay).toHaveBeenCalledWith({ id: "Two", title: "Two" });
    expect(second.classList.contains("is-promoting")).toBe(true);

    act(() => vi.advanceTimersByTime(320));
    expect(second.classList.contains("is-promoting")).toBe(false);
  });

  it("keys the quality badge by label so consecutive matching tracks stay mounted", () => {
    const flac16 = {
      codec: "flac",
      bitDepth: 16,
      sampleRate: 44100,
      lossless: true,
      delivery: "direct",
    };
    const flac24 = {
      codec: "flac",
      bitDepth: 24,
      sampleRate: 96000,
      lossless: true,
      delivery: "direct",
    };
    const { container, rerender } = render(
      <I18nProvider initialLocale="en">
        <NowPlayingDetails quality={flac16} upNext={queue} />
      </I18nProvider>,
    );
    const first = container.querySelector(".bf-audio-quality");
    expect(first?.textContent).toContain("FLAC");

    rerender(
      <I18nProvider initialLocale="en">
        <NowPlayingDetails quality={{ ...flac16 }} upNext={queue.slice(1)} />
      </I18nProvider>,
    );
    expect(container.querySelector(".bf-audio-quality")).toBe(first);

    rerender(
      <I18nProvider initialLocale="en">
        <NowPlayingDetails quality={flac24} upNext={queue.slice(2)} />
      </I18nProvider>,
    );
    const changed = container.querySelector(".bf-audio-quality");
    expect(changed).not.toBeNull();
    expect(changed).not.toBe(first);
  });
});
