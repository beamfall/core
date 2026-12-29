import { useSyncExternalStore } from "react";
import type { ClientPref } from "@/lib/graphql/types";

// Shared wire keys use Oscillux release IDs. Device overrides never enter clientPrefs.
export const VISUAL_PREFIX = "visuals.v1.";
type Values = Record<string, string>;
let owner = "";
let shared: Values = {};
let device: Values | null = null;
let save: ((entries: ClientPref[]) => void) | undefined;
const listeners = new Set<() => void>();
let active: Values = {};
function publish() {
  active = device ?? shared;
  for (const notify of listeners) notify();
}
export function watchVisuals(fn: () => void) {
  listeners.add(fn);
  return () => {
    listeners.delete(fn);
  };
}
export function useVisualValues() {
  return useSyncExternalStore(watchVisuals, () => active);
}
export function visualValue(key: string) {
  return active[key];
}
export function deviceOnly() {
  return !!device;
}
export function hasVisualProfile() {
  return !!owner;
}
function deviceKey() {
  return "beamfall.visuals.device." + owner;
}
function localValues(): Values | null {
  try {
    const raw = JSON.parse(localStorage.getItem(deviceKey()) ?? "null");
    if (!raw || typeof raw !== "object" || Array.isArray(raw)) return null;
    return Object.fromEntries(
      Object.entries(raw).filter((pair): pair is [string, string] => typeof pair[1] === "string"),
    );
  } catch {
    return null;
  }
}
export function bindVisualProfile(
  id: string,
  entries: ClientPref[],
  write?: (prefs: ClientPref[]) => void,
) {
  const changed = id !== owner;
  owner = id;
  save = write;
  if (changed) device = id ? localValues() : null;
  const next = Object.fromEntries(
    entries
      .filter((p) => p.key.startsWith(VISUAL_PREFIX))
      .map((p) => [p.key.slice(VISUAL_PREFIX.length), p.value]),
  );
  if (changed || JSON.stringify(shared) !== JSON.stringify(next)) {
    shared = next;
    publish();
  }
}
export function setDeviceOnly(enabled: boolean) {
  if (!owner || enabled === !!device) return;
  if (enabled) {
    device = { ...shared };
    try {
      localStorage.setItem(deviceKey(), JSON.stringify(device));
    } catch {
      /* Session-only override. */
    }
  } else {
    device = null;
    try {
      localStorage.removeItem(deviceKey());
    } catch {
      /* Storage may be unavailable. */
    }
  }
  publish();
}
export function putVisual(key: string, value: string) {
  if (device) {
    device = { ...device, [key]: value };
    try {
      localStorage.setItem(deviceKey(), JSON.stringify(device));
    } catch {
      /* Keep this session's changes. */
    }
  } else {
    shared = { ...shared, [key]: value };
    if (owner) save?.([{ key: VISUAL_PREFIX + key, value }]);
  }
  publish();
}
