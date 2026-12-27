import {
  createContext,
  type ReactNode,
  useContext,
  useEffect,
  useMemo,
  useState,
  useSyncExternalStore,
} from "react";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { getIdentityEpochSignal } from "@/lib/api";
import { useT } from "@/lib/i18n";
import { useSession } from "@/lib/session";
import { type Personal, personalKey, personalState } from "../lib/personalState";
import { type Copy, covered } from "../lib/sourceCatalog";
import { WatchControls } from "./ItemActions";

export { personalKey };

type Store = {
  get: (copy: Copy) => Personal;
  update: (copy: Copy, value: Personal) => Promise<void>;
  load: (copies: Copy[]) => Promise<void>;
  retry: (copy: Copy) => Promise<void>;
  pending: (copy: Copy) => boolean;
  failed: (copy: Copy) => boolean;
  lists: string[];
};
const Context = createContext<ReturnType<typeof personalState> | null>(null);
const empty = () => () => {};
const zero = () => 0;
function usePersonalDatabase() {
  const db = useContext(Context);
  useSyncExternalStore(db?.subscribe ?? empty, db?.version ?? zero, zero);
  return db;
}

// The page requests these records in an effect. From the very first render,
// distinguish a missing record from a loaded one with no personal activity.
// Retry only missing reads, never a failed edit to a record already on screen.
export function usePersonalReadiness(plugin: string | null | undefined, copies: Copy[]) {
  const db = usePersonalDatabase();
  if (!db || !plugin || !covered(plugin)) return { pending: false };
  let pending = false;
  const failed: string[] = [];
  for (const copy of copies) {
    const key = personalKey(plugin, copy);
    if (db.records.has(key)) continue;
    if (db.failed.has(key)) failed.push(key);
    else pending = true;
  }
  return {
    pending,
    retry: failed.length ? () => void db.load(failed).catch(() => {}) : undefined,
  };
}

export function usePersonal(plugin?: string | null, copies?: Copy[]): Store | undefined {
  const db = usePersonalDatabase();
  const store = useMemo(() => {
    if (!plugin || !covered(plugin) || !db) return;
    const key = (copy: Copy) => personalKey(plugin, copy);
    return {
      get: (copy: Copy) => db.records.get(key(copy)) ?? {},
      update: (copy: Copy, value: Personal) => db.save(key(copy), value),
      load: (items: Copy[]) => db.load(items.map(key)),
      retry: (copy: Copy) => db.retry(key(copy)),
      pending: (copy: Copy) => db.pending.has(key(copy)),
      failed: (copy: Copy) => db.failed.has(key(copy)),
      get lists() {
        return db.lists;
      },
    };
  }, [db, plugin]);
  const scope =
    copies && plugin ? JSON.stringify(copies.map((copy) => personalKey(plugin, copy))) : "";
  useEffect(() => {
    if (copies && store) void store.load(copies).catch(() => {});
  }, [scope, store]);
  return store;
}
export function SourceActions({ children }: { children: ReactNode }) {
  const { session } = useSession();
  const epoch = getIdentityEpochSignal();
  const id = session?.profileID;
  const revealed = !!session?.revealed;
  const db = useMemo(
    () => (id && !epoch?.aborted ? personalState(id, revealed, epoch) : null),
    [id, revealed, epoch],
  );
  return <Context.Provider value={db}>{children}</Context.Provider>;
}
export function PersonalControls({ store, copy }: { store: Store; copy: Copy }) {
  const t = useT();
  const [name, setName] = useState("");
  const info = store.get(copy);
  const { id, mediaClass, engagement } = copy.item;
  const update = (value: Personal) => store.update(copy, value).catch(() => {});
  const lists = info.lists ?? [];
  function toggle(list: string) {
    update({ lists: lists.includes(list) ? lists.filter((n) => n !== list) : [...lists, list] });
  }
  const ready = { pending: store.pending(copy), failed: store.failed(copy) };
  return (
    <div className="flex flex-col items-start gap-2">
      {ready.failed && (
        <Button variant="outline" onClick={() => void store.retry(copy).catch(() => {})}>
          {t("tryAgain")}
        </Button>
      )}
      <WatchControls
        target={{ mediaID: id }}
        isAudio={mediaClass === "audio"}
        actions={{
          ...ready,
          retry: () => void store.retry(copy).catch(() => {}),
          state: {
            id,
            kind: "media",
            watched: info.watched ?? !!engagement?.completed,
            watchlisted: !!info.watchlisted,
            rating: info.rating ?? 0,
          },
          setWatched: async (watched) => update({ watched }),
          setWatchlisted: async (watchlisted) => update({ watchlisted }),
          setRating: async (rating) => update({ rating }),
        }}
        sessionFavorite={{
          ...ready,
          favorited: !!info.favorite,
          toggle: () => update({ favorite: !info.favorite }),
        }}
        sessionHide={{
          ...ready,
          hidden: !!info.hidden,
          toggle: () => update({ hidden: !info.hidden }),
        }}
      />
      <div className="flex flex-wrap gap-2">
        {store.lists.map((list) => (
          <Button
            key={list}
            disabled={ready.pending}
            variant={lists.includes(list) ? "default" : "outline"}
            aria-pressed={lists.includes(list)}
            onClick={() => toggle(list)}
          >
            {list}
          </Button>
        ))}
        <Input
          maxLength={64}
          value={name}
          onChange={(e) => setName(e.target.value)}
          placeholder={t("playlistNameLabel")}
          aria-label={t("playlistNameLabel")}
        />
        <Button
          variant="outline"
          disabled={ready.pending || !name.trim() || lists.includes(name.trim())}
          onClick={() => {
            toggle(name.trim());
            setName("");
          }}
        >
          {t("addToPlaylist")}
        </Button>
      </div>
    </div>
  );
}
