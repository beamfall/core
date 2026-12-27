import "@testing-library/jest-dom/vitest";
import { act, cleanup, render, screen, waitFor } from "@testing-library/react";
import { useEffect, useState } from "react";
import { MemoryRouter } from "react-router";
import { afterEach, expect, it, vi } from "vitest";
import * as api from "@/lib/api";
import * as directory from "@/lib/circleDirectory";
import { local } from "@/lib/circleDirectory";
import type { MuteInfo, SourceItem } from "@/lib/graphql/types";
import * as viewer from "@/lib/graphql/viewer";
import { I18nProvider } from "@/lib/i18n";
import { notifyEngagementChanged } from "../actions/engagementSync";
import * as libraryBrowse from "../lib/libraryBrowse";
import type { SongCatalog } from "../lib/mergedSongbook";
import { RequestedSearchParamsProvider } from "../lib/useRequestedSearchParams";
import { MergedLibrary, useLibrarySelection } from "./MergedLibrary";

// The list itself is KaraokeSongbook's; this reads the catalog it is given.
vi.mock("../components/KaraokeLibraryView", () => ({
  KaraokeLibraryView: ({ catalog }: { catalog: SongCatalog }) => {
    const [titles, show] = useState<string>();
    useEffect(() => {
      const state = libraryBrowse.DEFAULT_BROWSE_STATE;
      void catalog
        .read({ libraryID: "a", limit: 100, offset: 0, state })
        .then((page) => show(page.items.map((i) => i.title).join(", ")));
    }, [catalog]);
    return titles === undefined ? null : <output>{titles}</output>;
  },
}));
vi.mock("@/lib/session", () => ({
  useViewerIdentity: () => null,
  useSession: () => ({ manifest: { navigation: [], layouts: [] } }),
}));
afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

const home = { source: local, id: "a", title: "Songs", pluginID: "karaoke" };
const remote = { ...home, source: "Production", id: "b", mode: "direct" };
const song = (n: number, title: string) =>
  ({
    id: "media-sha256-" + String(n).repeat(16),
    title,
    kind: "media",
    mediaClass: "audio",
    libraryID: "b",
  }) as SourceItem;
const members = [home, remote];
// The whole library page, so a library type without personal state is covered too.
function Songbook() {
  return (
    <MergedLibrary
      title="Songs"
      songbook
      members={members}
      selection={useLibrarySelection(members, "")}
      rows={[]}
      tab=""
      mode="poster"
      chooseMode={() => {}}
      busy={false}
      complete
      canPlay={() => false}
      play={() => {}}
      itemKey={(h) => h.item.id}
      footer={null}
    />
  );
}
const songs = [song(1, "Alpha"), song(2, "Beta"), song(3, "Gamma")];
const mute = { kind: "media", targetID: songs[1].id, includeDescendants: false, mutedAt: "now" };
const artist = { ...mute, kind: "entity", targetID: "artist", includeDescendants: true };
const tag = { ...artist, kind: "tag", targetID: "tag" };

it.each([
  ["shows every linked song when nothing is hidden", [], [], "Alpha, Beta, Gamma"],
  ["leaves out a song hidden here", [mute], [], "Alpha, Gamma"],
  ["leaves out a hidden artist's songs", [artist], [], "Gamma"],
  ["keeps a favorite of a hidden artist", [artist], [songs[0].id], "Alpha, Gamma"],
  ["leaves out a hidden tag's songs", [tag], [], "Gamma"],
  ["keeps a favorite with a hidden tag", [tag], [songs[0].id], "Alpha, Gamma"],
] as [string, MuteInfo[], string[], string][])("%s", async (_, mutes, favorites, shown) => {
  open(mutes, favorites);
  expect((await screen.findByRole("status")).textContent).toBe(shown);
});

it("starts over when a song is hidden while open, and only then", async () => {
  const { reads, fetchMutes } = open([], []);
  expect((await screen.findByRole("status")).textContent).toBe("Alpha, Beta, Gamma");
  const opened = reads.mock.calls.length;
  // Something else changed, such as a play on another client.
  const asked = fetchMutes.mock.calls.length;
  act(() => notifyEngagementChanged());
  await waitFor(() => expect(fetchMutes.mock.calls.length).toBeGreaterThan(asked));
  await act(async () => {});
  expect(reads).toHaveBeenCalledTimes(opened);
  fetchMutes.mockResolvedValue([mute]);
  act(() => notifyEngagementChanged());
  await waitFor(() => expect(screen.getByRole("status").textContent).toBe("Alpha, Gamma"));
});

function open(mutes: MuteInfo[], favorites: string[]) {
  // Alpha and Beta are also in this server's own library, by the hidden artist.
  const cards = songs.slice(0, 2).map((s) => ({ ...s, libraryID: "a", muted: mutes.length > 0 }));
  vi.stubGlobal(
    "fetch",
    vi.fn(async () =>
      Response.json({
        index: "browse",
        library: "b",
        plugin: "karaoke",
        total: 3,
        next: 3,
        letters: [],
        items: songs.map((item, position) => ({ ...item, position })),
      }),
    ),
  );
  const reads = vi.spyOn(libraryBrowse, "fetchLibraryItems").mockResolvedValue({
    total: 0,
    items: [],
    letters: [],
    dates: [],
    facets: { groupings: [], decades: [], qualities: [], fields: [] },
  });
  vi.spyOn(directory, "useDirectory").mockReturnValue({ members } as ReturnType<
    typeof directory.useDirectory
  >);
  const fetchMutes = vi.spyOn(viewer, "fetchMutes").mockResolvedValue(mutes);
  vi.spyOn(api, "graphql").mockImplementation(async (_query, vars) =>
    Object.fromEntries(
      Object.entries(vars ?? {}).map(([name, id]) => [
        name.replace("id", "m"),
        cards.find((c) => c.id === id) ?? null,
      ]),
    ),
  );
  vi.spyOn(viewer, "fetchSourceItems").mockImplementation(async ({ kind }) =>
    kind === "all-items"
      ? cards
      : kind === "favorites"
        ? cards.filter((c) => favorites.includes(c.id))
        : [],
  );
  render(
    <I18nProvider initialLocale="en">
      <MemoryRouter>
        <RequestedSearchParamsProvider>
          <Songbook />
        </RequestedSearchParamsProvider>
      </MemoryRouter>
    </I18nProvider>,
  );
  return { reads, fetchMutes };
}
