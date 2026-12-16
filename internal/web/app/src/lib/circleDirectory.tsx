import { createContext, type ReactNode, useContext, useEffect, useMemo, useState } from "react";
import type { LibrarySummary, SourceItem } from "@/lib/graphql/types";
import { useSession } from "@/lib/session";
import { useProfileBindings } from "./circleBindings";

export const local = "Development";
export const enabled = Boolean(import.meta.env.DEV && import.meta.env.VITE_CIRCLE_CONSOLE);
type Peer = { serverID: string; name: string; prefix: string; console?: string; direct: string };
export const peers: Peer[] = JSON.parse(
  import.meta.env.VITE_CIRCLE_PEERS ??
    '[{"serverID":"production","name":"Production","prefix":"/circles","direct":"http://127.0.0.1:18800"}]',
);
const legacyIDs = new Map<string, string>([
  [local, "local"],
  ...peers.map((p) => [p.name, p.serverID] as [string, string]),
]);
export const sources = [...peers.map((p) => p.name), local];
export function peer(source: string) {
  const p = peers.find((p) => p.name === source);
  if (!p) throw Error("Unknown peer");
  return p;
}
export type Entry = Pick<
  SourceItem,
  "id" | "title" | "libraryID" | "mediaClass" | "byline" | "year"
>;
export type Library = Pick<LibrarySummary, "id" | "title" | "pluginID"> & { mode?: string };
export type Member = Library & { source: string };
export type Binding = { id: string; name: string; plugin: string; keys: string[] };
export type Catalog = { items: Entry[]; more: boolean; libraries: Record<string, Library> };
export function memberKey(m: Member) {
  return JSON.stringify([legacyIDs.get(m.source) ?? m.source, m.id]);
}
export function memberPath(m: Member) {
  return "/shared/" + encodeURIComponent(m.source) + "/" + encodeURIComponent(m.id);
}
class PeerRefused extends Error {}
export async function readPeer(
  source: string,
  library: string,
  q: string,
  offset: number,
  signal: AbortSignal,
): Promise<Catalog> {
  const r = await fetch(
    peer(source).prefix + "/catalog?" + new URLSearchParams({ library, q, offset: String(offset) }),
    { signal, cache: "no-store" },
  );
  if (r.status === 401 || r.status === 403) throw new PeerRefused("Library unavailable");
  if (!r.ok) throw Error("Library unavailable");
  return r.json();
}
export function compatible(selected: Member[]) {
  return (
    selected.length >= 2 &&
    !!selected[0].pluginID &&
    selected.every((m) => m.pluginID === selected[0].pluginID) &&
    new Set(selected.map(memberKey)).size === selected.length
  );
}
export function resolveBinding(binding: Binding, members: Member[]) {
  return members.filter(
    (m) => binding.keys.includes(memberKey(m)) && m.pluginID === binding.plugin,
  );
}
type Directory = ReturnType<typeof useProfileBindings> & {
  members: Member[];

  offline: string[];
  loading: boolean;

  refresh: () => void;
};
const context = createContext<Directory>({
  members: [],
  bindings: [],
  offline: [],
  loading: false,
  save: async () => {},
  saving: false,
  bindingState: "loading",
  reloadBindings: async () => {},
  refresh: () => {},
});
export function useDirectory() {
  return useContext(context);
}
export function CircleDirectory({ profile, children }: { profile: string; children: ReactNode }) {
  if (!enabled) return children;
  return (
    <DirectoryProvider key={profile} profile={profile}>
      {children}
    </DirectoryProvider>
  );
}
function DirectoryProvider({ profile, children }: { profile: string; children: ReactNode }) {
  const { manifest } = useSession();
  const preferences = useProfileBindings(profile, legacyIDs);
  const [remote, setRemote] = useState<Member[]>([]);
  const [offline, setOffline] = useState<string[]>([]);
  const [loading, setLoading] = useState(true);
  const [revision, update] = useState(0);
  useEffect(() => {
    const ac = new AbortController();
    const refresh = () => update((n) => n + 1);
    const timer = setInterval(() => {
      if (!document.hidden) refresh();
    }, 90000);
    window.addEventListener("online", refresh);
    void Promise.all(
      peers.map(async ({ name }) => {
        let entries: Member[] = [];
        let failed = false;
        try {
          const data = await readPeer(name, "__directory__", "", 0, ac.signal);
          entries = Object.values(data.libraries).map((m) => ({ ...m, source: name }));
        } catch (error) {
          failed = true;
          // A transport failure tells us nothing about membership. Playback
          // authorization is checked independently by the player.
          if (!(error instanceof PeerRefused)) {
            if (!ac.signal.aborted)
              setOffline((old) => (old.includes(name) ? old : [...old, name]));
            return;
          }
        }
        if (ac.signal.aborted) return;
        // Keep the configured order and retain other peers during refresh.
        setRemote((old) => {
          const next = peers.flatMap((p) =>
            p.name === name ? entries : old.filter((m) => m.source === p.name),
          );
          return JSON.stringify(old) === JSON.stringify(next) ? old : next;
        });
        setOffline((old) =>
          failed === old.includes(name)
            ? old
            : failed
              ? [...old, name]
              : old.filter((n) => n !== name),
        );
      }),
    ).then(() => {
      if (!ac.signal.aborted) setLoading(false);
    });
    return () => {
      ac.abort();
      clearInterval(timer);
      window.removeEventListener("online", refresh);
    };
  }, [revision]);
  const members = useMemo(
    () => [...(manifest?.libraries ?? []).map((m) => ({ ...m, source: local })), ...remote],
    [manifest?.libraries, remote],
  );
  return (
    <context.Provider
      value={{
        members,
        ...preferences,
        offline,
        loading: loading || preferences.bindingState === "loading",
        refresh: () => update((n) => n + 1),
      }}
    >
      {children}
    </context.Provider>
  );
}
