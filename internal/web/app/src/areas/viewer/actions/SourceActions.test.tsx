import "@testing-library/jest-dom/vitest";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { local, type Member } from "@/lib/circleDirectory";
import { I18nProvider } from "@/lib/i18n";
import { type Copy, copyAllowed, coveredPlugins } from "../lib/sourceCatalog";
import { ItemActions } from "./ItemActions";
import { PersonalControls, SourceActions, usePersonal } from "./SourceActions";

const viewer = vi.hoisted(() => ({ profileID: "viewer", revealed: false }));
vi.mock("@/lib/session", () => ({ useSession: () => ({ session: viewer }) }));
const native = vi.hoisted(() => ({
  id: "sample",
  kind: "media",
  watched: false,
  watchlisted: false,
  rating: 0,
}));
vi.mock("@/lib/graphql", () => ({
  fetchItemState: vi.fn(async () => ({ ...native })),
  setWatched: vi.fn(async (_target, watched) => ({ ...Object.assign(native, { watched }) })),
  setRating: vi.fn(async (_target, rating) => ({ ...Object.assign(native, { rating }) })),
  setWatchlisted: vi.fn(async (_target, watchlisted) => ({
    ...Object.assign(native, { watchlisted }),
  })),
  fetchMutes: vi.fn(async () => []),
}));
afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  Object.assign(native, { watched: false, rating: 0, watchlisted: false });
  viewer.profileID = "viewer";
});
function Controls({ copy, plugin }: { copy: Copy; plugin: string }) {
  const store = usePersonal(plugin, copy.source === local ? [] : [copy]);
  if (copy.source === local)
    return (
      <ItemActions target={{ mediaID: copy.item.id }} isAudio={copy.item.mediaClass === "audio"} />
    );
  return store ? <PersonalControls store={store} copy={copy} /> : null;
}
async function click(name: string) {
  const button = await screen.findByRole("button", { name });
  await waitFor(() => expect(button).toBeEnabled());
  fireEvent.click(button);
}
for (const plugin of coveredPlugins)
  it.each(["local", "linked", "merged"])(
    plugin + " %s persists actions on reopen without crossing library IDs",
    async (mode) => {
      const audio = plugin !== "filmtv";
      const members: Member[] = (
        mode === "merged" ? [local, "Production"] : [mode === "linked" ? "Production" : local]
      ).map((source) => ({ source, id: "lib", title: "Test", pluginID: plugin, mode: "direct" }));
      const files: Copy[] = members.map(({ source }) => ({
        source,
        libraryTitle: "Test",
        mode: "direct",
        item: {
          id: "sample",
          mediaClass: audio ? "audio" : "video",
          title: "Test",
          libraryID: "lib",
        },
      }));
      const data = new Map();
      vi.stubGlobal(
        "fetch",
        vi.fn(async (url, init) => {
          expect(url).toBe("/circles/personal");
          const { profile, keys, key, patch } = JSON.parse(init.body);
          expect(profile).toEqual(viewer.profileID);
          if (keys) return Response.json(keys.map((k: string) => data.get(profile + k) ?? {}));
          data.set(profile + key, { ...data.get(profile + key), ...patch });
          return Response.json(data.get(profile + key));
        }),
      );
      function open(copy: Copy) {
        cleanup();
        expect(copyAllowed(copy, members)).toBe(true);
        render(
          <I18nProvider initialLocale="en">
            <SourceActions>
              <Controls copy={copy} plugin={plugin} />
            </SourceActions>
          </I18nProvider>,
        );
      }
      const copy = files.at(-1)!;
      open(copy);
      await click(audio ? "Mark played" : "Mark watched");
      await click("Rate 4 out of 5");
      if (!audio) await click("Add to watchlist");
      if (copy.source !== local) {
        await click("Add to favorites");
        fireEvent.change(screen.getByRole("textbox", { name: "Playlist name" }), {
          target: { value: "Fixture" },
        });
        await click("Add to playlist");
        await screen.findByRole("button", { name: "Fixture", pressed: true });
      }
      await waitFor(() =>
        expect(screen.getByRole("button", { name: "Clear your rating" })).toBeEnabled(),
      );
      open(copy);
      await screen.findByRole("button", {
        name: audio ? "Mark unplayed" : "Mark unwatched",
        pressed: true,
      });
      await screen.findByRole("button", { name: "Clear your rating" });
      if (!audio) await screen.findByRole("button", { name: "Remove from watchlist" });
      if (copy.source !== local) {
        await screen.findByRole("button", { name: "Remove from favorites" });
        await screen.findByRole("button", { name: "Fixture", pressed: true });
        viewer.profileID = "other";
        open(copy);
        await waitFor(() =>
          expect(screen.getByRole("button", { name: "Add to favorites" })).toBeEnabled(),
        );
        expect(screen.queryByRole("button", { name: "Fixture" })).toBeNull();
        expect(native.rating).toBe(0);
      } else expect(data.size).toBe(0);
      if (mode === "merged") {
        open(files[0]);
        await waitFor(() =>
          expect(
            screen.getByRole("button", { name: "Rate 4 out of 5", pressed: false }),
          ).toBeEnabled(),
        );
      }
    },
    15000,
  );
