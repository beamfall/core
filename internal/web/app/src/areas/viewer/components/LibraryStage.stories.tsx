import type { Meta, StoryObj } from "@storybook/react-vite";
import { expect, userEvent, within } from "storybook/test";
import { useSession } from "@/lib/session";
import { SessionContext } from "@/lib/sessionContext";
import {
  createBackdropSvgDataUri,
  createPosterSvgDataUri,
  createSquareArtSvgDataUri,
} from "@/storybook/fixtures";
import { KaraokeLibraryView } from "./KaraokeLibraryView";
import { LibraryHeader } from "./LibraryPivots";
import type { LibraryKind } from "./LibraryStage";
import { SectionView } from "./SectionView";

export default {
  title: "Viewer/Library experiences",
  parameters: { register: "cinema" },
} satisfies Meta;
type Story = StoryObj;
function library(
  kind: LibraryKind,
  name: string,
  label: string,
  titles: string[],
  byline: string,
): Story {
  const audio = ["music", "audiobook", "podcasts"].includes(kind);
  const photo = kind === "photos";
  const art =
    kind === "audiobook"
      ? createPosterSvgDataUri
      : audio
        ? createSquareArtSvgDataUri
        : createBackdropSvgDataUri;
  const items = titles.map((title, i) => ({
    title,
    id: kind + "-" + i,
    libraryID: "lib-" + kind,
    kind: "media",
    mediaClass: photo ? "image" : audio ? "audio" : "video",
    byline: [byline],
    durationSeconds: photo ? undefined : kind === "music" ? 226 : 3580,
    engagement:
      !photo && i === 0
        ? {
            positionSeconds: kind === "music" ? 76 : 1420,
            durationSeconds: kind === "music" ? 226 : 3580,
          }
        : undefined,
    artworkSlots: {
      poster: kind === "filmtv" ? createPosterSvgDataUri(title, byline) : art(title, byline),
      thumb: art(title, byline),
      backdrop: art(title, byline),
    },
  }));
  return {
    render: function Example() {
      const state = useSession();
      const id = "lib-" + kind;
      const manifest = state.manifest
        ? {
            ...state.manifest,
            libraries: [{ id, title: name, pluginID: kind, previewClips: false, icon: "film" }],
          }
        : null;
      return (
        <SessionContext.Provider value={{ ...state, manifest }}>
          <div className="grid grid-cols-1 min-w-0 gap-6 sm:p-7">
            <LibraryHeader heading={name} libraryID={"lib-" + kind} nodeID={"node-" + kind} />
            {kind === "karaoke" ? (
              <KaraokeLibraryView libraryID="lib-karaoke" />
            ) : (
              <SectionView
                libraryStyle={kind}
                spotlight
                section={{
                  id: "featured-" + kind,
                  title: { en: label },
                  kind: "shelf",
                  source: { kind: "recent" },
                  artworkSlot: "poster",
                }}
                items={items}
              />
            )}
          </div>
        </SessionContext.Provider>
      );
    },
    ...(kind === "karaoke"
      ? {}
      : {
          play: async ({ canvasElement }: { canvasElement: HTMLElement }) => {
            const el = canvasElement.querySelector(".bf-library-stage");
            if (!el) throw new Error("Missing library spotlight");
            const canvas = within(el as HTMLElement);
            const buttons = Array.from(el.querySelectorAll(".bf-stage-paging button"));
            await userEvent.click(buttons[1]);
            expect(canvas.getByRole("heading")).toHaveTextContent(titles[1]);
            await userEvent.click(buttons[0]);
            expect(canvas.getByRole("heading")).toHaveTextContent(titles[0]);
          },
        }),
  };
}
export const FilmsAndTV = library(
  "filmtv",
  "Films & TV",
  "Continue watching",
  ["Northern Array", "The Final Orbit", "The Coast Road", "Headwaters", "First Light"],
  "Elena Rostova",
);
export const Music = library(
  "music",
  "Music",
  "Recently played",
  ["After Midnight", "Oceans Apart", "Signal Fires", "Half Light", "Red Line"],
  "Harbour Band",
);
export const Podcasts = library(
  "podcasts",
  "Podcasts",
  "Latest episodes",
  ["The hidden ocean", "A different kind of city", "Why we sleep", "The red planet"],
  "Field Notes",
);
export const Audiobooks = library(
  "audiobook",
  "Audiobooks",
  "Continue listening",
  ["The Last Lighthouse", "Golden Hour", "An Open Sky", "One More Day"],
  "Rae Morgan",
);
export const Photos = library(
  "photos",
  "Photos",
  "Recently added",
  ["Lake Superior", "The ferry", "Pine Ridge", "Last summer"],
  "2026",
);
export const Archive = library(
  "archive",
  "Home videos",
  "Recently added",
  ["Cabin weekend", "Birthday candles", "Winter break", "Road trip"],
  "2025",
);
export const Karaoke = library("karaoke", "Karaoke", "Songbook", [], "");
