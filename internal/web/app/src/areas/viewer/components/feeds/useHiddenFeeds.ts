import { useEffect, useRef, useState } from "react";
import { getExpectedProfile, getIdentityEpochSignal } from "@/lib/api";
import { fetchClientPrefs, setClientPref } from "@/lib/graphql";
import { recommendAvailable } from "../../lib/searchModes";

const prefix = "web.discover.hidden.";
const valid = (id: string) => /^[a-z0-9]{1,13}$/.test(id);

// Keep addresses and titles out of storage. This is a local lookup key only.
function fingerprint(value: string) {
  let hash = 14695981039346656037n;
  for (let i = 0; i < value.length; i++) {
    hash = BigInt.asUintN(64, (hash ^ BigInt(value.charCodeAt(i))) * 1099511628211n);
  }
  return hash.toString(36);
}

function read(key: string) {
  try {
    const list: unknown = JSON.parse(localStorage.getItem(key) ?? "[]");
    if (Array.isArray(list))
      return new Set<string>(list.filter((item) => typeof item === "string" && valid(item)));
  } catch {
    // Storage may be unavailable in a private window.
  }
  return new Set<string>();
}

export function useHiddenFeeds(profile?: string) {
  const key = "beamfall.hiddenFeeds.v1." + profile;
  const [ids, setIDs] = useState(() => (profile ? read(key) : new Set<string>()));
  const [reveal, setReveal] = useState(false);
  const [failed, setFailed] = useState(false);
  const [personalize, setPersonalize] = useState(false);
  const [busy, setBusy] = useState(!!profile);
  const [retry, setRetry] = useState(0);
  const lease = useRef<AbortController | null>(null);

  // Each dismissal has its own key. Devices editing different shows never
  // overwrite a shared array. Never store a feed URL, title or listening history.
  useEffect(() => {
    if (!profile) return;
    const controller = new AbortController();
    const epoch = getIdentityEpochSignal();
    const active = () =>
      !controller.signal.aborted &&
      !epoch?.aborted &&
      (!getExpectedProfile() || profile === getExpectedProfile());
    let reading = false;
    async function sync() {
      if (reading || lease.current || !active()) return;
      reading = true;
      lease.current = controller;
      setBusy(true);
      try {
        const prefs = await fetchClientPrefs(controller.signal);
        if (!active()) return;
        setPersonalize(recommendAvailable(prefs));
        const remote = new Set<string>();
        for (const { key: name, value } of prefs) {
          if (!name.startsWith(prefix) || value !== "on") continue;
          const id = name.slice(prefix.length);
          if (valid(id)) remote.add(id);
        }
        const legacy = read(key);
        setIDs(new Set([...remote, ...legacy]));
        // A failed import remains on disk for retry. Retire each confirmed
        // item so a restore elsewhere isn't reversed by a partial import.
        for (const id of legacy) {
          if (!active()) return;
          if (!remote.has(id)) await setClientPref(prefix + id, "on");
          if (!active()) return;
          legacy.delete(id);
          if (legacy.size) localStorage.setItem(key, JSON.stringify([...legacy]));
          else localStorage.removeItem(key);
        }
        setFailed(false);
      } catch {
        if (active()) {
          setFailed(true);
          setPersonalize(false);
        }
      } finally {
        reading = false;
        if (lease.current === controller) lease.current = null;
        if (active()) setBusy(false);
      }
    }
    void sync();
    window.addEventListener("focus", sync);
    return () => {
      controller.abort();
      lease.current?.abort();
      lease.current = null;
      window.removeEventListener("focus", sync);
    };
  }, [profile, key, retry]);

  async function toggle(value?: string) {
    if (!profile || lease.current || busy || failed) return;
    const controller = new AbortController();
    const epoch = getIdentityEpochSignal();
    lease.current = controller;
    setBusy(true);
    const next = new Set(ids);
    try {
      for (const id of value ? [fingerprint(value)] : ids) {
        if (
          controller.signal.aborted ||
          epoch?.aborted ||
          (getExpectedProfile() && getExpectedProfile() !== profile)
        )
          return;
        const hide = !next.has(id);
        await setClientPref(prefix + id, hide ? "on" : "");
        if (hide) next.add(id);
        else next.delete(id);
      }
    } catch {
      setFailed(true);
    } finally {
      if (lease.current === controller) {
        lease.current = null;
        setIDs(next);
        if (!next.size) setReveal(false);
        setBusy(false);
      }
    }
  }
  return {
    has: (value: string) => ids.has(fingerprint(value)),
    toggle,
    count: ids.size,
    failed,
    busy,
    personalize,
    reveal: reveal && ids.size > 0,
    flip: () => setReveal(!reveal),
    retry: () => setRetry((n) => n + 1),
  };
}
