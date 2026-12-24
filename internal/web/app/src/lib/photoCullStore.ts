// Browser-local photo culling flags (CORE-4759, openspec web-photo-culling). Core has no
// per-Profile pick/reject state, so picks and rejects live in this browser only, scoped to
// the server this app was served from, the acting Profile and the Library. Records hold only
// opaque Media IDs and the flag; they are never sent to the server or logged.
//
// It lives in src/lib, not the viewer area, because removing this device (the enroll area's
// sign-out) must clear every record too.
//
// Keys, every one under the versioned prefix so a reset can never touch anything else:
//   beamfall.photoCull.v1.rec.<server>.<profile>.<library>  -> { v: 1, flags: { [id]: flag } }
//   beamfall.photoCull.v1.index.<server>.<profile>          -> [libraryID, ...]
//   beamfall.photoCull.v1.cleared                           -> token of the last device removal
// Each segment is URI-encoded with "." escaped, so the separator is unambiguous.
//
// A Revealed session never writes: anything it flags may be restricted media, so its flags
// live in memory for the page's lifetime and are dropped at the next identity transition.

import { clearCullMarkMemory, clearCullMarks } from "@/lib/cullMarks";

export type CullFlag = "pick" | "reject";

export const PHOTO_CULL_PREFIX = "beamfall.photoCull.v1.";
/** Most flags one Library record holds; past it a new flag is refused, never dropped. */
export const PHOTO_CULL_MAX_FLAGS = 20_000;

const RECORD = `${PHOTO_CULL_PREFIX}rec.`;
const INDEX = `${PHOTO_CULL_PREFIX}index.`;
// Changes each time this device is removed (sign-out). A store opened before then must not write
// its record back from a tab that has not yet noticed the sign-out.
const CLEARED = `${PHOTO_CULL_PREFIX}cleared`;

function clearedToken(storage: Storage): string | null {
  try {
    return storage.getItem(CLEARED);
  } catch {
    return null;
  }
}

export interface PhotoCullScope {
  /** The server this app talks to (its origin and base path). */
  server: string;
  profileID: string;
  libraryID: string;
  /** A Revealed session keeps its flags in memory only. */
  revealed: boolean;
}

/** Why flags are not being kept in this browser, or "" when they are. */
export type PhotoCullNotKept = "" | "revealed" | "unavailable";

export type PhotoCullSetResult = "ok" | "limit";

/** The server scope for this app: origin plus base path, so two servers behind one host differ. */
export function photoCullServerScope(): string {
  try {
    return new URL(import.meta.env.BASE_URL || "/", window.location.href).href;
  } catch {
    return "";
  }
}

function segment(value: string): string {
  return encodeURIComponent(value).replaceAll(".", "%2E");
}

export function photoCullRecordKey(server: string, profileID: string, libraryID: string): string {
  return `${RECORD}${segment(server)}.${segment(profileID)}.${segment(libraryID)}`;
}

export function photoCullIndexKey(server: string, profileID: string): string {
  return `${INDEX}${segment(server)}.${segment(profileID)}`;
}

/** This browser's storage, or null when the browser blocks it. */
function browserStorage(): Storage | null {
  try {
    return window.localStorage ?? null;
  } catch {
    return null;
  }
}

function isFlag(value: unknown): value is CullFlag {
  return value === "pick" || value === "reject";
}

/**
 * Reads and validates one Library record. A record that fails to parse or validate is
 * removed and read as empty, never trusted.
 */
function readRecord(
  storage: Storage,
  key: string,
): { flags: Map<string, CullFlag>; discarded: boolean; unreadable: boolean } {
  let raw: string | null;
  try {
    raw = storage.getItem(key);
  } catch {
    // Unreadable is not the same as absent: callers holding flags keep them.
    return { flags: new Map(), discarded: false, unreadable: true };
  }
  if (raw === null) return { flags: new Map(), discarded: false, unreadable: false };
  try {
    const parsed: unknown = JSON.parse(raw);
    if (typeof parsed === "object" && parsed !== null && !Array.isArray(parsed)) {
      const record = parsed as { v?: unknown; flags?: unknown };
      if (
        record.v === 1 &&
        typeof record.flags === "object" &&
        record.flags !== null &&
        !Array.isArray(record.flags)
      ) {
        const entries = Object.entries(record.flags as Record<string, unknown>);
        if (
          entries.length <= PHOTO_CULL_MAX_FLAGS &&
          entries.every(([id, flag]) => id.length > 0 && isFlag(flag))
        ) {
          return {
            flags: new Map(entries as [string, CullFlag][]),
            discarded: false,
            unreadable: false,
          };
        }
      }
    }
  } catch {
    // Unparseable: discarded below.
  }
  try {
    storage.removeItem(key);
  } catch {
    // Nothing more can be done; the record is still not trusted.
  }
  return { flags: new Map(), discarded: true, unreadable: false };
}

function readIndex(storage: Storage, key: string): string[] {
  try {
    const parsed: unknown = JSON.parse(storage.getItem(key) ?? "[]");
    if (Array.isArray(parsed)) {
      return parsed.filter((id): id is string => typeof id === "string" && id.length > 0);
    }
  } catch {
    // A corrupt index reads as empty; resets also scan the record prefix.
  }
  return [];
}

function writeIndex(storage: Storage, key: string, libraries: string[]): void {
  if (libraries.length === 0) storage.removeItem(key);
  else storage.setItem(key, JSON.stringify([...new Set(libraries)]));
}

function storageKeys(storage: Storage): string[] {
  const keys: string[] = [];
  try {
    for (let index = 0; index < storage.length; index += 1) {
      const key = storage.key(index);
      if (key !== null) keys.push(key);
    }
  } catch {
    return [];
  }
  return keys;
}

// Flags that could not be kept (blocked storage, a full quota, a Revealed session), by record
// key, so they last for the page's lifetime. A change of signed-in identity clears them, and so
// does removing this device. A viewer-cache clear does not: an admin edit or a refused request
// clears that cache without changing who is signed in.
const memory = new Map<string, Map<string, CullFlag>>();
let memoryIdentity: string | null = null;

/**
 * Tells the store who is signed in: the session's Profile and Reveal state, or null once the
 * session has ended (sign-in required, access schedule ended). A different identity drops every
 * flag held in memory. The session spine calls this; a reload that ends on the same identity
 * keeps them.
 */
export function notePhotoCullIdentity(
  identity: { profileID: string; revealed: boolean } | null,
): void {
  const key = identity ? JSON.stringify([identity.profileID, identity.revealed]) : null;
  if (key === memoryIdentity) return;
  memoryIdentity = key;
  memory.clear();
  clearCullMarkMemory();
}

function memoryKey(scope: PhotoCullScope): string {
  return `${scope.revealed ? "revealed" : "plain"}|${photoCullRecordKey(
    scope.server,
    scope.profileID,
    scope.libraryID,
  )}`;
}

/**
 * The culling flags of one server, Profile and Library. Construct a new store for a new scope;
 * one store never serves two.
 */
export class PhotoCullFlagStore {
  readonly scope: Readonly<PhotoCullScope>;
  private readonly storage: Storage | null;
  private readonly flags: Map<string, CullFlag>;
  private notKeptReason: PhotoCullNotKept;
  /** The device-removal token when this store opened. */
  private readonly cleared: string | null;
  /** A stored record was unreadable and was discarded when this store opened. */
  readonly discarded: boolean;

  constructor(scope: PhotoCullScope, storage: Storage | null = browserStorage()) {
    this.scope = { ...scope };
    this.storage = scope.revealed ? null : storage;
    this.cleared = this.storage ? clearedToken(this.storage) : null;
    const remembered = memory.get(memoryKey(scope));
    if (scope.revealed) {
      this.notKeptReason = "revealed";
      this.flags = remembered ?? new Map();
      this.discarded = false;
    } else if (!this.storage) {
      this.notKeptReason = "unavailable";
      this.flags = remembered ?? new Map();
      this.discarded = false;
    } else {
      const read = readRecord(this.storage, this.recordKey());
      this.flags = remembered ?? read.flags;
      this.discarded = read.discarded;
      this.notKeptReason = remembered ? "unavailable" : "";
    }
    memory.set(memoryKey(scope), this.flags);
    if (!this.notKeptReason) memory.delete(memoryKey(scope));
  }

  private recordKey(): string {
    return photoCullRecordKey(this.scope.server, this.scope.profileID, this.scope.libraryID);
  }

  get notKept(): PhotoCullNotKept {
    return this.notKeptReason;
  }

  get(mediaID: string): CullFlag | undefined {
    return this.flags.get(mediaID);
  }

  get size(): number {
    return this.flags.size;
  }

  /** Sets or (with null) clears one photo's flag. A new flag past the bound is refused. */
  set(mediaID: string, flag: CullFlag | null): PhotoCullSetResult {
    this.refresh();
    if (flag === null) {
      if (!this.flags.delete(mediaID)) return "ok";
    } else {
      if (this.flags.get(mediaID) === flag) return "ok";
      if (!this.flags.has(mediaID) && this.flags.size >= PHOTO_CULL_MAX_FLAGS) return "limit";
      this.flags.set(mediaID, flag);
    }
    this.persist();
    return "ok";
  }

  /**
   * Another tab may have flagged photos or reset this Library since this store opened. Each change
   * applies to the latest stored record, so a stale tab never restores flags a reset removed or
   * drops another tab's flags.
   */
  private refresh(): void {
    if (!this.storage || this.notKeptReason) return;
    const read = readRecord(this.storage, this.recordKey());
    // A failed read says nothing about the record, so keep the flags already loaded.
    if (read.unreadable) return;
    const latest = read.flags;
    this.flags.clear();
    for (const [id, flag] of latest) this.flags.set(id, flag);
  }

  /**
   * Calls `listener` after another tab changes this Library's record, resets this Profile's
   * index or clears storage, once this store has re-read the latest record. Returns the
   * unsubscribe. A store that keeps its flags in memory has nothing to follow.
   */
  subscribe(listener: () => void): () => void {
    if (!this.storage || typeof window === "undefined") return () => {};
    const recordKey = this.recordKey();
    const indexKey = photoCullIndexKey(this.scope.server, this.scope.profileID);
    const onStorage = (event: StorageEvent) => {
      if (event.storageArea && event.storageArea !== this.storage) return;
      // A null key is a whole-storage clear.
      if (event.key !== null && event.key !== recordKey && event.key !== indexKey) return;
      if (this.notKeptReason) return;
      this.refresh();
      listener();
    };
    window.addEventListener("storage", onStorage);
    return () => window.removeEventListener("storage", onStorage);
  }

  private persist(): void {
    if (!this.storage || this.notKeptReason) return;
    const { server, profileID, libraryID } = this.scope;
    const indexKey = photoCullIndexKey(server, profileID);
    if (clearedToken(this.storage) !== this.cleared) {
      // Another tab signed out after this store opened: keep this change in memory only, so the
      // removed device holds no record again.
      this.notKeptReason = "unavailable";
      memory.set(memoryKey(this.scope), this.flags);
      return;
    }
    try {
      const libraries = readIndex(this.storage, indexKey).filter((id) => id !== libraryID);
      if (this.flags.size === 0) {
        this.storage.removeItem(this.recordKey());
        writeIndex(this.storage, indexKey, libraries);
        return;
      }
      this.storage.setItem(
        this.recordKey(),
        JSON.stringify({ v: 1, flags: Object.fromEntries(this.flags) }),
      );
      writeIndex(this.storage, indexKey, [...libraries, libraryID]);
    } catch {
      // Full or newly blocked: keep the flags for the page's lifetime and say they are not kept.
      this.notKeptReason = "unavailable";
      memory.set(memoryKey(this.scope), this.flags);
    }
  }
}

function profileRecordPrefix(server: string, profileID: string): string {
  return `${RECORD}${segment(server)}.${segment(profileID)}.`;
}

/**
 * The Libraries this Profile has flags for on this server, with their flag counts: stored flags,
 * flags held in memory because storage refused them (a photo in both counts once) and a Revealed
 * session's flags. These are the flags `clearPhotoCullLibrary` removes.
 */
export function photoCullLibraryCounts(
  server: string,
  profileID: string,
  storage: Storage | null = browserStorage(),
): { libraryID: string; count: number }[] {
  const libraries = new Map<string, { kept: Set<string>; revealed: number }>();
  const library = (libraryID: string) => {
    let entry = libraries.get(libraryID);
    if (!entry) {
      entry = { kept: new Set(), revealed: 0 };
      libraries.set(libraryID, entry);
    }
    return entry;
  };
  const recordPrefix = profileRecordPrefix(server, profileID);
  // The Library segment is URI-encoded with no "." left, so it decodes back to the ID.
  const libraryOf = (recordKey: string) => decodeURIComponent(recordKey.slice(recordPrefix.length));
  if (storage) {
    // The index and a scan of the record keys, as `clearPhotoCullProfile` does: a record whose
    // index write failed on a full quota is still listed, so its reset stays reachable.
    const libraryIDs = new Set(readIndex(storage, photoCullIndexKey(server, profileID)));
    for (const key of storageKeys(storage)) {
      if (key.startsWith(recordPrefix)) libraryIDs.add(libraryOf(key));
    }
    for (const libraryID of libraryIDs) {
      const kept = library(libraryID).kept;
      const key = photoCullRecordKey(server, profileID, libraryID);
      for (const id of storedIDs(storage, key)) kept.add(id);
    }
  }
  for (const [key, flags] of memory) {
    const split = key.indexOf("|");
    const recordKey = key.slice(split + 1);
    if (!recordKey.startsWith(recordPrefix)) continue;
    const entry = library(libraryOf(recordKey));
    if (key.slice(0, split) === "revealed") entry.revealed += flags.size;
    else for (const id of flags.keys()) entry.kept.add(id);
  }
  return [...libraries]
    .map(([libraryID, { kept, revealed }]) => ({ libraryID, count: kept.size + revealed }))
    .filter((entry) => entry.count > 0);
}

function storedIDs(storage: Storage, key: string): Set<string> {
  return new Set(readRecord(storage, key).flags.keys());
}

/**
 * Clears one Library's kept flags for one Profile: the stored record and any flags held in memory
 * because storage refused them. A photo in both counts once. Revealed flags are left alone.
 */
function clearKeptLibrary(
  server: string,
  profileID: string,
  libraryID: string,
  storage: Storage | null,
): number {
  const memoryID = memoryKey({ server, profileID, libraryID, revealed: false });
  const ids = new Set(memory.get(memoryID)?.keys());
  memory.delete(memoryID);
  if (!storage) return ids.size;
  const key = photoCullRecordKey(server, profileID, libraryID);
  try {
    const stored = storedIDs(storage, key);
    storage.removeItem(key);
    for (const id of stored) ids.add(id);
  } catch {
    // Storage refused: only the in-memory flags went.
    return ids.size;
  }
  try {
    const indexKey = photoCullIndexKey(server, profileID);
    writeIndex(
      storage,
      indexKey,
      readIndex(storage, indexKey).filter((id) => id !== libraryID),
    );
  } catch {
    // The record is gone; a stale index entry lists the Library with no flags and is skipped.
  }
  return ids.size;
}

/**
 * Clears one Library's flags for one Profile, kept and Revealed alike (Profile settings); returns
 * how many flags were removed, counting those held in memory.
 */
export function clearPhotoCullLibrary(
  server: string,
  profileID: string,
  libraryID: string,
  storage: Storage | null = browserStorage(),
): number {
  const revealedID = memoryKey({ server, profileID, libraryID, revealed: true });
  const revealed = memory.get(revealedID)?.size ?? 0;
  memory.delete(revealedID);
  return revealed + clearKeptLibrary(server, profileID, libraryID, storage);
}

/**
 * Clears the flags of exactly this culling scope (the culling view's reset). A Revealed scope
 * clears only its in-memory flags and never the Profile's kept record; a plain scope clears the
 * kept record and leaves a Revealed session's flags alone. Returns how many flags were removed.
 */
export function clearPhotoCullScope(
  scope: PhotoCullScope,
  storage: Storage | null = browserStorage(),
): number {
  if (!scope.revealed) {
    return clearKeptLibrary(scope.server, scope.profileID, scope.libraryID, storage);
  }
  const revealedID = memoryKey(scope);
  const count = memory.get(revealedID)?.size ?? 0;
  memory.delete(revealedID);
  return count;
}

/**
 * Clears every Library's flags for one Profile on this server, kept and Revealed alike; returns
 * the flags removed, counting those held in memory.
 */
export function clearPhotoCullProfile(
  server: string,
  profileID: string,
  storage: Storage | null = browserStorage(),
): number {
  const recordPrefix = profileRecordPrefix(server, profileID);
  // Photo IDs per record key for kept flags; Revealed flags are a separate set per Library.
  const kept = new Map<string, Set<string>>();
  let revealed = 0;
  for (const [key, flags] of [...memory]) {
    const split = key.indexOf("|");
    const recordKey = key.slice(split + 1);
    if (!recordKey.startsWith(recordPrefix)) continue;
    if (key.slice(0, split) === "revealed") revealed += flags.size;
    else kept.set(recordKey, new Set(flags.keys()));
    memory.delete(key);
  }
  const count = () => revealed + [...kept.values()].reduce((sum, ids) => sum + ids.size, 0);
  if (!storage) return count();
  const indexKey = photoCullIndexKey(server, profileID);
  const keys = new Set(
    readIndex(storage, indexKey).map((libraryID) =>
      photoCullRecordKey(server, profileID, libraryID),
    ),
  );
  for (const key of storageKeys(storage)) if (key.startsWith(recordPrefix)) keys.add(key);
  try {
    for (const key of keys) {
      const stored = storedIDs(storage, key);
      storage.removeItem(key);
      const ids = kept.get(key) ?? new Set<string>();
      for (const id of stored) ids.add(id);
      kept.set(key, ids);
    }
    storage.removeItem(indexKey);
  } catch {
    // Report what was removed before storage refused.
  }
  return count();
}

/** Removes every culling record of every Profile in this browser (removing this device). */
export function clearPhotoCullDevice(storage: Storage | null = browserStorage()): number {
  memory.clear();
  clearCullMarks();
  if (!storage) return 0;
  let removed = 0;
  for (const key of storageKeys(storage)) {
    if (!key.startsWith(PHOTO_CULL_PREFIX)) continue;
    try {
      storage.removeItem(key);
      removed += 1;
    } catch {
      // Keep going: every other record still goes.
    }
  }
  try {
    storage.setItem(CLEARED, `${Date.now()}.${Math.random().toString(36).slice(2)}`);
  } catch {
    // Blocked storage: nothing could be written back either.
  }
  return removed;
}
