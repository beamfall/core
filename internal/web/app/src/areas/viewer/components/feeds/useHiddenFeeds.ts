import { useState } from "react";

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
      return new Set<string>(list.filter((item) => typeof item === "string"));
  } catch {
    // Storage may be unavailable in a private window.
  }
  return new Set<string>();
}

export function useHiddenFeeds(profile?: string) {
  const key = "beamfall.hiddenFeeds.v1." + profile;
  const load = () => ({
    key,
    ids: profile ? read(key) : new Set<string>(),
    reveal: false,
    failed: false,
  });
  const [state, setState] = useState(load);
  if (state.key !== key) setState(load());
  const has = (value: string) => state.ids.has(fingerprint(value));
  function toggle(value?: string) {
    if (!profile) return;
    const ids = new Set(state.ids);
    if (!value) ids.clear();
    else if (has(value)) ids.delete(fingerprint(value));
    else ids.add(fingerprint(value));
    let failed = false;
    try {
      if (ids.size) localStorage.setItem(key, JSON.stringify([...ids]));
      else localStorage.removeItem(key);
    } catch {
      failed = true;
    }
    setState({ key, ids, reveal: state.reveal && ids.size > 0, failed });
  }
  return {
    has,
    toggle,
    count: state.ids.size,
    failed: state.failed,
    reveal: state.reveal,
    flip: () => setState({ ...state, reveal: !state.reveal }),
  };
}
