import type { MediaCredit } from "@/lib/graphql/types";

// The audiobook bundle's vocabulary (beamfall-plugin-audiobook bundle.go):
// a Series contains-book Media with a fractional `sequence` attribute, and a
// Person is credited-on Media with a comma-separated `role` attribute.
export const AUDIOBOOK_PLUGIN_ID = "audiobook";
export const SERIES_KIND = "series";
export const PERSON_KIND = "person";
export const CONTAINS_BOOK = "contains-book";
export const CREDITED_ON = "credited-on";
export const CREDIT_ROLES = ["author", "narrator", "translator"] as const;
export type CreditRole = (typeof CREDIT_ROLES)[number];

export interface SeriesLink {
  entityID: string;
  title: string;
  sequence: string;
}

export interface PersonCredit {
  entityID: string;
  title: string;
  roles: string[];
}

export function seriesLinks(credits: readonly MediaCredit[] | undefined): SeriesLink[] {
  return (credits ?? [])
    .filter((credit) => credit.relation === CONTAINS_BOOK && credit.kind === SERIES_KIND)
    .map((credit) => ({
      entityID: credit.entityID,
      title: credit.title,
      sequence: credit.attributes?.sequence ?? "",
    }));
}

export function personCredits(credits: readonly MediaCredit[] | undefined): PersonCredit[] {
  return (credits ?? [])
    .filter((credit) => credit.relation === CREDITED_ON && credit.kind === PERSON_KIND)
    .map((credit) => ({
      entityID: credit.entityID,
      title: credit.title,
      roles: parseRoles(credit.attributes?.role),
    }));
}

export function parseRoles(raw: string | undefined): string[] {
  const roles = (raw ?? "")
    .split(",")
    .map((role) => role.trim())
    .filter(Boolean);
  return [...new Set(roles)];
}

/** Joins roles for the `role` attribute, known roles first in their declared order. */
export function joinRoles(roles: readonly string[]): string {
  const unique = [...new Set(roles)];
  const known = CREDIT_ROLES.filter((role) => unique.includes(role));
  const other = unique.filter((role) => !(CREDIT_ROLES as readonly string[]).includes(role));
  return [...known, ...other].join(",");
}

const SEQUENCE = /^(\d+)(?:\.(\d+))?$/;
const MAX_SORT_SEQUENCE = 1e6;

/**
 * Normalises a typed series number the way audiobook hydration does ("04.50"
 * → "4.5", sort order 4500), so an operator's 4.5 lists between 4 and 5.
 * Empty input is an unnumbered book; anything else non-numeric is null.
 */
export function normaliseSequence(raw: string): { sequence: string; sortOrder?: number } | null {
  const text = raw.trim().replace(",", ".");
  if (!text) return { sequence: "" };
  const match = SEQUENCE.exec(text);
  if (!match) return null;
  let sequence = match[1].replace(/^0+/, "") || "0";
  const fraction = (match[2] ?? "").replace(/0+$/, "");
  if (fraction) sequence += `.${fraction}`;
  const value = Number(sequence);
  if (!Number.isFinite(value) || value > MAX_SORT_SEQUENCE) return { sequence };
  return { sequence, sortOrder: Math.round(value * 1000) };
}
