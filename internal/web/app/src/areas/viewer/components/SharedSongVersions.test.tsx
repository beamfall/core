import { cleanup, fireEvent, render, screen, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { I18nProvider } from "@/lib/i18n";
import { groupSharedRecordings, SharedSongVersions } from "./SharedSongVersions";

afterEach(cleanup);

it("keeps recordings from separate artists apart and plays the selected owner copy", () => {
  const production = { id: "same", kind: "media", title: "Demo", durationSeconds: 60 };
  const alternate = { ...production, durationSeconds: 90 };
  const otherArtist = { ...production };
  const recordings = groupSharedRecordings([production, alternate, otherArtist], (item) =>
    item === otherArtist ? "Other artist" : "Artist",
  );
  expect(recordings.get(production)).toEqual([production, alternate]);
  expect(recordings.get(otherArtist)).toEqual([otherArtist]);
  const play = vi.fn();
  render(
    <I18nProvider initialLocale="en">
      <SharedSongVersions
        catalog={{
          copy: (item) => ({
            item,
            member: {
              id: "karaoke",
              mode: "fallback",
              source: item === alternate ? "Peer two" : "Production",
              title: "Karaoke",
              pluginID: "karaoke",
            },
          }),
          play,
        }}
        recordings={[production, alternate]}
      />
    </I18nProvider>,
  );
  fireEvent.click(screen.getByRole("button", { name: "Versions (2)" }));
  fireEvent.click(
    within(screen.getByRole("dialog")).getByRole("button", { name: /Play Demo from Peer two/ }),
  );
  expect(play).toHaveBeenCalledOnce();
  expect(play.mock.calls[0][0]).toBe(alternate);
});
