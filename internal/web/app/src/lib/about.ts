import { graphql } from "@/lib/api";
import type { StringKey } from "@/strings";

// Help and About (CORE-2015): where help lives, what the server runs, and the
// open-source software and third-party data Beamfall credits.

/** The Beamfall help site, opened from Help & About. */
export const HELP_URL = "https://beamfall.com/docs";

/** What a credit is for: software Beamfall is built on, or a data source. */
export type CreditKind = "software" | "data";

/**
 * One About-screen credit. Name and license are proper names, shown as
 * written; note is an optional localized line (for example a data source's
 * required attribution). Only an https url renders as a link.
 */
export interface Credit {
  kind: CreditKind;
  name: string;
  url: string;
  license?: string;
  note?: StringKey;
}

/**
 * The About screen's credits, rendered in order within each kind. Add a third-party
 * data source here with kind "data" (Fanart.tv artwork attribution lands with
 * CORE-0396); the screen needs no other change.
 */
export const CREDITS: readonly Credit[] = [
  { kind: "software", name: "FFmpeg", url: "https://ffmpeg.org", license: "LGPL-2.1-or-later" },
  { kind: "software", name: "SQLite", url: "https://sqlite.org", license: "Public domain" },
  { kind: "software", name: "Go", url: "https://go.dev", license: "BSD-3-Clause" },
  { kind: "software", name: "React", url: "https://react.dev", license: "MIT" },
  {
    kind: "software",
    name: "Oscillux",
    url: "https://github.com/beamfall/oscillux",
    license: "AGPL-3.0-only",
  },
];

/** The credits of one kind, in list order. */
export function creditsOfKind(kind: CreditKind, credits: readonly Credit[] = CREDITS): Credit[] {
  return credits.filter((credit) => credit.kind === kind);
}

const SERVER_VERSION_QUERY = "query ServerVersion { serverInfo { version } }";

/** The server's version, or "" when the read fails or names none. */
export async function fetchServerVersion(signal?: AbortSignal): Promise<string> {
  try {
    const data = await graphql<{ serverInfo: { version?: string | null } | null }>(
      SERVER_VERSION_QUERY,
      {},
      signal,
    );
    return data.serverInfo?.version?.trim() ?? "";
  } catch {
    return "";
  }
}
