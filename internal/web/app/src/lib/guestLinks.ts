import { getJSON, postJSON } from "./api";
import { isLoopbackHost } from "./loopback";
import { publicOrigin, shareOrigin } from "./shareAddress";

// Guest links as an admin sees them (CORE-5112). The guest's own client is
// areas/viewer/guest/guestApi.ts: it has no session and never uses this one.

export type GuestLinkState = "active" | "expired" | "stopped";

export interface GuestLink {
  id: string;
  targetKind: "media" | "entity";
  targetID: string;
  title: string;
  createdAt: string;
  expiresAt: string;
  stoppedAt?: string;
  lastUsedAt?: string;
  state: GuestLinkState;
  maxViewers: number;
  /** Viewers holding a place right now. */
  watching: number;
}

export type GuestLinkTarget = { mediaID: string } | { entityID: string };

const GUEST_PASSWORD_MIN = 8;
export const GUEST_PASSWORD_MAX = 256;

/** Measures a password the way the server does: at least 8 characters, at most 256 UTF-8 bytes. */
export function checkGuestPassword(password: string): "ok" | "short" | "long" {
  if ([...password].length < GUEST_PASSWORD_MIN) return "short";
  return new TextEncoder().encode(password).length > GUEST_PASSWORD_MAX ? "long" : "ok";
}

export async function fetchGuestLinks(signal?: AbortSignal): Promise<GuestLink[]> {
  return (await getJSON<{ links: GuestLink[] }>("/api/guest-links", signal)).links ?? [];
}

export function createGuestLink(
  input: GuestLinkTarget & { password: string; expiresInHours: number; maxViewers: number },
): Promise<{ link: GuestLink; path: string }> {
  return postJSON("/api/guest-links", input);
}

export async function stopGuestLink(id: string): Promise<GuestLink> {
  return (await postJSON<{ link: GuestLink }>("/api/guest-links/stop", { id })).link;
}

/** Where a guest link's address opens. */
export type GuestLinkReach = "anywhere" | "home" | "this-computer";

/**
 * The full address for a new link's path, and where it opens: the server's
 * public address, or this page's own when it has none.
 */
export async function guestLinkAddress(
  path: string,
  signal: AbortSignal,
  here = window.location.origin,
): Promise<{ href: string; reach: GuestLinkReach }> {
  const origin = (await shareOrigin(signal).catch(() => null)) ?? publicOrigin(here);
  if (origin) return { href: origin + path, reach: "anywhere" };
  const local = isLoopbackHost(new URL(here).hostname);
  return { href: here + path, reach: local ? "this-computer" : "home" };
}

// No 0/o, 1/l/i: the password may be read out loud.
const ALPHABET = "abcdefghjkmnpqrstuvwxyz23456789";
const GROUPS = 3;
const GROUP_LENGTH = 5;

/** Three groups of five random characters, about 74 bits. */
export function generateGuestPassword(): string {
  const limit = 256 - (256 % ALPHABET.length);
  let picked = "";
  while (picked.length < GROUPS * GROUP_LENGTH) {
    for (const byte of crypto.getRandomValues(new Uint8Array(32))) {
      // Bytes past the last whole multiple would favour the first letters.
      if (byte < limit && picked.length < GROUPS * GROUP_LENGTH) {
        picked += ALPHABET[byte % ALPHABET.length];
      }
    }
  }
  return Array.from({ length: GROUPS }, (_, group) =>
    picked.slice(group * GROUP_LENGTH, (group + 1) * GROUP_LENGTH),
  ).join("-");
}
