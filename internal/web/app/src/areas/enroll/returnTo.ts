// Where a successful enrollment lands (ADR-0240 D9). A player display's QR
// code opens /play-on before the phone is enrolled; the enroll gate carries
// that path as `next` so the phone resolves the display straight after
// enrolling, without a second scan. A TV's sign-in QR opens
// /console/access?code=<code> (CORE-3710): a phone that has never signed in to
// this server is carried back to that approval after it signs in. These routes and shared playback or Library
// destinations are carried, and only as a same-origin path, so `next` can never
// send the browser elsewhere. The TV code only shades its row in the Console;
// approving still needs a fresh Admin Session.

import { shareDestination } from "@/lib/shareAddress";

function returnable(path: string) {
  return shareDestination(path) || RETURNABLE.test(path);
}

const RETURNABLE = /^\/(?:play-on(?:\?[^#]*)?|console\/access\?code=[0-9A-Z]{4,16})$/;

/** The `next` value to put on /enroll for an allowed path, or null. */
export function enrollReturnPath(pathname: string, search: string): string | null {
  const path = pathname + search;
  return returnable(path) ? path : null;
}

/** The enroll gate's path, carrying `next` when the current path is an allowed route. */
export function enrollPathFor(pathname: string, search: string): string {
  const next = enrollReturnPath(pathname, search);
  return next ? `/enroll?next=${encodeURIComponent(next)}` : "/enroll";
}

/**
 * The same server's /enroll at another address, carrying the validated `next`
 * so enrolling there still lands on the QR route; `address` itself when
 * `next` is absent or not one afterEnrollURL accepts.
 */
export function enrollLinkAt(address: string, search: string = window.location.search): string {
  const next = new URLSearchParams(search).get("next");
  if (!next || !returnable(next)) return address;
  return new URL(`enroll?next=${encodeURIComponent(next)}`, address).href;
}

/** The URL to load once enrollment succeeds: BASE_URL, or BASE_URL + `next`. */
export function afterEnrollURL(search: string = window.location.search): string {
  const base = import.meta.env.BASE_URL;
  const next = new URLSearchParams(search).get("next");
  if (!next || !returnable(next)) return base;
  return base.replace(/\/$/, "") + next;
}
