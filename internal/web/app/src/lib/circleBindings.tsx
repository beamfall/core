import { useCallback, useEffect, useRef, useState } from "react";
import { getExpectedProfile, getIdentityEpochSignal, graphql } from "@/lib/api";
import { setClientPref } from "@/lib/graphql/viewer";
import type { Binding } from "./circleDirectory";

const prefix = "circles.library.v1.";
const initialized = prefix + "initialized";
const validID = /^[a-zA-Z0-9_-]{1,120}$/;
type Stored = {
  name: string;
  pluginID: string;
  members: { serverID: string; libraryID: string }[];
};

function decode(id: string, stored: Stored): Binding {
  if (
    !validID.test(id) ||
    id === "initialized" ||
    typeof stored.name !== "string" ||
    !stored.name.trim() ||
    stored.name.length > 64 ||
    typeof stored.pluginID !== "string" ||
    !stored.pluginID ||
    !Array.isArray(stored.members) ||
    stored.members.length < 2
  )
    throw Error("Invalid merged library");
  const keys = stored.members.map(({ serverID, libraryID }) => {
    if (typeof serverID !== "string" || !serverID || typeof libraryID !== "string" || !libraryID)
      throw Error("Invalid member");
    return JSON.stringify([serverID, libraryID]);
  });
  if (new Set(keys).size !== keys.length) throw Error("Duplicate member");
  return { id, name: stored.name, plugin: stored.pluginID, keys };
}

export function encodeBinding(binding: Binding) {
  const stored: Stored = {
    name: binding.name,
    pluginID: binding.plugin,
    members: binding.keys.map((key) => {
      const [serverID, libraryID] = JSON.parse(key);
      return { serverID, libraryID };
    }),
  };
  decode(binding.id, stored);
  const value = JSON.stringify(stored);
  if (new TextEncoder().encode(value).length > 4096)
    throw new RangeError("This merged library exceeds the profile preference size limit.");
  return value;
}

function guard(profile: string, signal: AbortSignal) {
  if (signal.aborted || profile !== getExpectedProfile())
    throw new DOMException("Profile changed", "AbortError");
}
async function read(profile: string, signal: AbortSignal) {
  guard(profile, signal);
  // Bypass the global in-flight preference cache across Profile switches.
  const { clientPrefs } = await graphql<{ clientPrefs: { key: string; value: string }[] | null }>(
    "query ClientPrefs { clientPrefs { key value } }",
    {},
    signal,
  );
  guard(profile, signal);
  const groups: Binding[] = [];
  const expected: Record<string, string> = {};
  let ready = false;
  for (const { key, value } of clientPrefs ?? []) {
    if (!key.startsWith(prefix)) continue;
    expected[key] = value;
    if (key === initialized) {
      ready = value === "1";
      continue;
    }
    groups.push(decode(key.slice(prefix.length), JSON.parse(value)));
  }
  return { ready, groups, expected };
}
async function write(
  profile: string,
  signal: AbortSignal,
  expected: Record<string, string>,
  changes: Record<string, string>,
) {
  guard(profile, signal);
  // This unnamespaced operation key fails validation on older servers.
  // Never retry a rejected batch as unconditional preference writes.
  const key = "circles-library-v1";
  const result = await setClientPref(key, JSON.stringify({ expected, changes }));
  guard(profile, signal);
  if (result.key !== key) throw Error("Preference not acknowledged");
}

// The server commits all missing groups and the migration marker together.
export async function loadBindings(
  profile: string,
  signal: AbortSignal,
  legacyIDs: Map<string, string>,
) {
  const snapshot = await read(profile, signal);
  if (snapshot.ready) return snapshot.groups;
  const raw =
    localStorage.getItem("circles.bindings." + profile) ??
    import.meta.env.VITE_CIRCLE_BINDINGS ??
    "[]";
  const legacy: Binding[] = JSON.parse(raw);
  if (!Array.isArray(legacy)) throw Error("Invalid saved libraries");
  // A new browser cannot know whether another device still has groups to import.
  if (legacy.length === 0) return snapshot.groups;
  const changes: Record<string, string> = {};
  for (const group of legacy) {
    if (snapshot.groups.some((g) => g.id === group.id)) continue;
    const keys = group.keys.map((key) => {
      const [source, library] = JSON.parse(key);
      const server = legacyIDs.get(source);
      if (!server) throw Error("Unknown server");
      return JSON.stringify([server, library]);
    });
    changes[prefix + group.id] = encodeBinding({ ...group, keys });
  }
  await write(profile, signal, snapshot.expected, changes);
  return (await read(profile, signal)).groups;
}

export async function changeBinding(
  profile: string,
  signal: AbortSignal,
  previous: Binding | undefined,
  next: Binding | undefined,
) {
  const id = previous?.id ?? next?.id;
  if (!id || !validID.test(id) || id === "initialized" || (next && id !== next.id))
    throw Error("Invalid group");
  const { groups, expected } = await read(profile, signal);
  const current = groups.find((g) => g.id === id);
  if (JSON.stringify(current) !== JSON.stringify(previous)) throw Error("circle_bindings_changed");
  if (next && groups.some((g) => g.id !== id && g.name.toLowerCase() === next.name.toLowerCase()))
    throw Error("That library name is already in use.");
  await write(profile, signal, expected, { [prefix + id]: next ? encodeBinding(next) : "" });
  return [...groups.filter((g) => g.id !== id), ...(next ? [next] : [])];
}

export function useProfileBindings(profile: string, legacyIDs: Map<string, string>) {
  const [bindings, setBindings] = useState<Binding[]>([]);
  const [state, setState] = useState<"loading" | "ready" | "failed">("loading");
  const [saving, setSaving] = useState(false);
  const generation = useRef(0);
  const busy = useRef(false);
  const lifetime = useRef<AbortController | null>(null);
  const reading = useRef<{ generation: number; request: Promise<void> } | null>(null);
  const refresh = useCallback(async () => {
    const controller = lifetime.current;
    if (!controller || busy.current) return;
    // Loading can migrate preferences. Join the current read unless a save
    // or a profile change invalidated it.
    if (reading.current?.generation === generation.current) return reading.current.request;
    const signal = AbortSignal.any([
      controller.signal,
      getIdentityEpochSignal() ?? controller.signal,
    ]);
    const n = ++generation.current;
    const request = (async () => {
      try {
        const next = await loadBindings(profile, signal, legacyIDs);
        if (n === generation.current && !signal.aborted) {
          setBindings(next);
          setState("ready");
        }
      } catch {
        if (n === generation.current && !signal.aborted) setState("failed");
      }
    })();
    reading.current = { generation: n, request };
    try {
      await request;
    } finally {
      if (reading.current?.generation === n) reading.current = null;
    }
  }, [profile, legacyIDs]);
  useEffect(() => {
    const controller = new AbortController();
    lifetime.current = controller;
    void refresh();
    const tick = () => {
      if (!document.hidden) void refresh();
    };
    window.addEventListener("focus", tick);
    document.addEventListener("visibilitychange", tick);
    const timer = setInterval(tick, 60000);
    return () => {
      generation.current++;
      controller.abort();
      lifetime.current = null;
      clearInterval(timer);
      window.removeEventListener("focus", tick);
      document.removeEventListener("visibilitychange", tick);
    };
  }, [refresh]);
  async function save(previous: Binding | undefined, next: Binding | undefined) {
    const controller = lifetime.current;
    if (!controller || busy.current || state !== "ready")
      throw Error("Profile preferences unavailable");
    const signal = AbortSignal.any([
      controller.signal,
      getIdentityEpochSignal() ?? controller.signal,
    ]);
    busy.current = true;
    setSaving(true);
    generation.current++;
    try {
      const groups = await changeBinding(profile, signal, previous, next);
      if (!signal.aborted) setBindings(groups);
    } finally {
      busy.current = false;
      setSaving(false);
      void refresh();
    }
  }
  return { bindings, save, saving, bindingState: state, reloadBindings: refresh };
}
