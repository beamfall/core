import type { ArtworkCandidate } from "@/lib/graphql/types";

// Only relative same-origin preview URLs render an <img> (app.js
// isRelativePreviewURL) — artwork bytes are served by the server at
// /api/media/artwork-candidate/...; an absolute or protocol-relative URL is
// never followed.
const CANDIDATE_PATH_PREFIX = "/api/media/artwork-candidate/";
const PARSE_BASE = "http://relative.invalid";

export function isRelativePreviewURL(value: string | undefined): value is string {
  if (typeof value !== "string" || !value.startsWith("/") || value.startsWith("//")) return false;
  let parsed: URL;
  try {
    parsed = new URL(value, PARSE_BASE);
  } catch {
    return false;
  }
  // A backslash or encoded form can turn a leading slash into another origin.
  return parsed.origin === PARSE_BASE && parsed.pathname.startsWith(CANDIDATE_PATH_PREFIX);
}

/** Where a candidate came from: "plugin / scraper", or "" when unknown. */
export function candidateProvenance(candidate: ArtworkCandidate): string {
  return [candidate.pluginID, candidate.scraperID].filter(Boolean).join(" / ");
}
