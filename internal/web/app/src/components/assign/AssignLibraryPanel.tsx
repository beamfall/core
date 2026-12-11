import { useState } from "react";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import {
  type EntitySearchMatch,
  entitySearch,
  fetchEntity,
  setMediaOrdinal,
  setMediaRelation,
} from "@/lib/graphql";
import { useT } from "@/lib/i18n";
import type { AssignItem } from "./AssignPanel";
import { maxOrdinalIndex, ordinalIndex } from "./assignOrdinals";

interface Slot {
  disc: string;
  track: string;
}

interface Album {
  id: string;
  title: string;
}

/**
 * The "From library" tab (CORE-3133): file tracks under an artist's album that
 * is already in the library, with no network lookup. The album link goes
 * through setMediaRelation and the disc and track through the operator
 * ordinal, which a rescan keeps.
 */
export function AssignLibraryPanel({
  items,
  onWriteChange,
  onFinished,
}: {
  items: readonly AssignItem[];
  onWriteChange?: (busy: boolean) => void;
  onFinished: () => void;
}) {
  const t = useT();
  const [query, setQuery] = useState("");
  const [artists, setArtists] = useState<EntitySearchMatch[]>();
  const [albums, setAlbums] = useState<Album[]>();
  const [album, setAlbum] = useState<Album>();
  const [slots, setSlots] = useState<Record<string, Slot>>(() =>
    Object.fromEntries(
      items.map((item, position) => [
        item.mediaID,
        { disc: item.sequence?.toString() || "1", track: String(item.index ?? position + 1) },
      ]),
    ),
  );
  const [busy, setBusy] = useState(false);
  const [message, setMessage] = useState("");

  const run = async (work: () => Promise<void>, failure: string) => {
    setBusy(true);
    onWriteChange?.(true);
    setMessage("");
    try {
      await work();
    } catch {
      setMessage(failure);
    } finally {
      setBusy(false);
      onWriteChange?.(false);
    }
  };

  const search = () =>
    run(async () => {
      setAlbums(undefined);
      setAlbum(undefined);
      setArtists(await entitySearch({ kind: "artist", query: query.trim(), limit: 20 }));
    }, t("assignLibraryFailed"));

  const openArtist = (artist: EntitySearchMatch) =>
    run(async () => {
      setAlbum(undefined);
      const entity = await fetchEntity(artist.id);
      const group = entity?.relatedEntities?.find((related) => related.kind === "album");
      setAlbums((group?.items ?? []).map(({ id, title }) => ({ id, title })));
    }, t("assignLibraryFailed"));

  const valid = items.every((item) => {
    const slot = slots[item.mediaID];
    return slot && ordinalIndex(slot.track) !== undefined && slot.disc.trim() !== "";
  });

  const move = () =>
    run(async () => {
      if (!album) return;
      let moved = 0;
      const failed: string[] = [];
      for (const item of items) {
        const slot = slots[item.mediaID];
        const index = ordinalIndex(slot.track);
        if (index === undefined) continue;
        try {
          await setMediaRelation({
            mediaID: item.mediaID,
            relation: "album-track",
            entityID: album.id,
            sortOrder: index,
          });
          await setMediaOrdinal({ mediaID: item.mediaID, sequence: slot.disc.trim(), index });
          moved++;
        } catch {
          failed.push(item.title);
        }
      }
      if (moved > 0) onFinished();
      setMessage(
        failed.length > 0
          ? failed.map((title) => t("assignLibraryMoveFailed", { title })).join(" ")
          : t("assignLibraryMoved", { count: moved, album: album.title }),
      );
    }, t("assignLibraryFailed"));

  return (
    <div className="grid gap-3">
      <form
        className="flex flex-wrap gap-2"
        onSubmit={(event) => {
          event.preventDefault();
          if (!busy && query.trim()) void search();
        }}
      >
        <Input
          className="min-w-0 flex-1 basis-48"
          aria-label={t("assignLibraryArtistSearch")}
          value={query}
          disabled={busy}
          onChange={(event) => setQuery(event.target.value)}
        />
        <Button type="submit" size="sm" variant="outline" disabled={busy || !query.trim()}>
          {t("assignLibrarySearch")}
        </Button>
      </form>
      {artists && artists.length === 0 && (
        <p className="text-sm text-muted-foreground">{t("assignLibraryNoArtists")}</p>
      )}
      {artists && artists.length > 0 && (
        <ul className="flex flex-wrap gap-2">
          {artists.map((artist) => (
            <li key={artist.id}>
              <Button
                type="button"
                size="sm"
                variant="outline"
                disabled={busy}
                onClick={() => void openArtist(artist)}
              >
                {artist.title}
              </Button>
            </li>
          ))}
        </ul>
      )}
      {albums && (
        <section className="grid gap-2" aria-label={t("assignLibraryAlbums")}>
          {albums.length === 0 && (
            <p className="text-sm text-muted-foreground">{t("assignLibraryNoAlbums")}</p>
          )}
          <ul className="flex flex-wrap gap-2">
            {albums.map((candidate) => (
              <li key={candidate.id}>
                <Button
                  type="button"
                  size="sm"
                  variant={album?.id === candidate.id ? "default" : "outline"}
                  aria-pressed={album?.id === candidate.id}
                  disabled={busy}
                  onClick={() => setAlbum(candidate)}
                >
                  {candidate.title}
                </Button>
              </li>
            ))}
          </ul>
        </section>
      )}
      {album && (
        <>
          <ul className="grid gap-2">
            {items.map((item) => (
              <li key={item.mediaID} className="flex flex-wrap items-end gap-2 text-sm">
                <span className="min-w-0 flex-1 basis-40 truncate">{item.title}</span>
                <label className="grid gap-1">
                  {t("assignLibraryDisc")}
                  <Input
                    className="w-20"
                    value={slots[item.mediaID].disc}
                    disabled={busy}
                    onChange={(event) =>
                      setSlots((current) => ({
                        ...current,
                        [item.mediaID]: { ...current[item.mediaID], disc: event.target.value },
                      }))
                    }
                  />
                </label>
                <label className="grid gap-1">
                  {t("assignLibraryTrack")}
                  <Input
                    className="w-20"
                    type="number"
                    min={0}
                    max={maxOrdinalIndex}
                    step={1}
                    value={slots[item.mediaID].track}
                    disabled={busy}
                    onChange={(event) =>
                      setSlots((current) => ({
                        ...current,
                        [item.mediaID]: { ...current[item.mediaID], track: event.target.value },
                      }))
                    }
                  />
                </label>
              </li>
            ))}
          </ul>
          <Button type="button" size="sm" disabled={busy || !valid} onClick={() => void move()}>
            {t("assignLibraryMove", { album: album.title })}
          </Button>
        </>
      )}
      {message && <p role="status">{message}</p>}
    </div>
  );
}
