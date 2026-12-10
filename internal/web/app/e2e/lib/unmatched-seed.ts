// Seeded Unmatched queue for the Unmatched records goldens (CORE-4051): the shape of
// the owner's live queue on 2026-12-10, with invented IDs.
export interface SeedItem {
  mediaID: string;
  title: string;
  pluginID: string;
  scraperID: string;
  confidence: number;
  threshold: number;
  candidateID: string | null;
  candidateTitle: string | null;
  queuedAt: string;
  failureReason: string;
  libraryID: string;
}
const groups: [string, number, number, string | null, string | null, string, string][] = [
  // [title stem, files, confidence, candidateID, candidateTitle, reason, library]
  ["The Office (US)", 118, 0.64, "tmdb:2316", "The Office", "below-threshold", "lib-tv"],
  ["Lindsay Adler Posing", 20, 0, null, null, "no-candidates", "lib-training"],
  [
    "Dogs Behaving (Very) Badly",
    16,
    0.49,
    "tmdb:4512",
    "Dogs Behaving (Very) Badly",
    "below-threshold",
    "lib-tv",
  ],
  [
    "The Reluctant Traveler",
    16,
    0.45,
    "tmdb:211288",
    "The Reluctant Traveller with Eugene Levy",
    "below-threshold",
    "lib-tv",
  ],
  ["The Traitors (UK)", 12, 0.64, "tmdb:136311", "The Traitors", "ambiguous", "lib-tv"],
  ["Yellowstone (2018)", 10, 0, null, null, "no-candidates", "lib-tv"],
  [
    "Yellowstone",
    9,
    0.52,
    "tmdb:99001",
    "Yellowstone: A Year in the Wild",
    "below-threshold",
    "lib-tv",
  ],
  [
    "The Murder of JonBenet Ramsey",
    6,
    0.41,
    "tmdb:66101",
    "The Murder of JonBenét Ramsey",
    "below-threshold",
    "lib-tv",
  ],
  [
    "The Synanon Fix",
    4,
    0.59,
    "tmdb:230001",
    "The Synanon Fix: Cult, Commune, Con",
    "below-threshold",
    "lib-tv",
  ],
  [
    "Your Friends and Neighbors",
    2,
    0.34,
    "tmdb:240002",
    "Your Friends & Neighbours",
    "ambiguous",
    "lib-tv",
  ],
];
export const seedItems: SeedItem[] = groups.flatMap(
  ([stem, n, conf, cid, ctitle, reason, lib], g) =>
    Array.from({ length: n }, (_, i) => ({
      mediaID: `seed-${g}-${i}`,
      title:
        n > 1
          ? `${stem} S${String(Math.floor(i / 20) + 1).padStart(2, "0")}E${String((i % 20) + 1).padStart(2, "0")}`
          : stem,
      pluginID: lib === "lib-training" ? "familyarchive" : "filmtv",
      scraperID: "tmdb",
      confidence: Math.max(0, conf - (i % 3) * 0.01),
      threshold: 0.75,
      candidateID: cid,
      candidateTitle: ctitle,
      queuedAt: new Date(Date.UTC(2026, 11, 9, 12, 0, g)).toISOString(),
      failureReason: reason,
      libraryID: lib,
    })),
);

const byID = new Map(seedItems.map((it) => [it.mediaID, it]));
const stems = groups.map((g) => g[0]);

/** seedPath is the file path the seed claims for one item. */
export function seedPath(mediaID: string): string | null {
  const it = byID.get(mediaID);
  if (!it) return null;
  const g = Number(mediaID.split("-")[1]);
  const root = it.libraryID === "lib-training" ? "/photography/training" : "/tv";
  return `${root}/${stems[g]}/Season 01/${it.title.replace(/ /g, ".")}.mkv`;
}

/** seedCandidates answers fixMatchCandidates for one seeded item. */
export function seedCandidates(mediaID: string) {
  const it = byID.get(mediaID);
  if (!it?.candidateID) return [];
  const base = { pluginID: it.pluginID, scraperID: it.scraperID, threshold: 0.75, scored: true };
  const others =
    it.candidateTitle === "The Office"
      ? [
          {
            ...base,
            id: "tmdb:2996",
            title: "The Office",
            year: 2001,
            summary: "UK mockumentary, 2 series.",
            confidence: 0.64,
          },
          {
            ...base,
            id: "tmdb:93401",
            title: "The Office",
            year: 2019,
            summary: "Indian adaptation.",
            confidence: 0.61,
          },
        ]
      : [];
  return [
    {
      ...base,
      id: it.candidateID,
      title: it.candidateTitle,
      year: it.candidateTitle === "The Office" ? 2005 : 2019,
      summary: "",
      confidence: it.confidence,
    },
    ...others,
  ];
}

/** seedGraphQL answers the seeded reads, or returns null to pass the request through. */
export function seedGraphQL(query: string, vars: Record<string, unknown>): unknown | null {
  if (query.includes("unmatchedQueue("))
    return { unmatchedQueue: (vars.offset ?? 0) === 0 ? seedItems : [] };
  const id = String(vars.mediaID ?? "");
  if (!byID.has(id)) return null;
  if (query.includes("mediaFiles("))
    return {
      mediaFiles: [
        {
          mediaID: id,
          path: seedPath(id),
          contentFingerprint: "",
          versionLabel: "",
          partOrdinal: 0,
          osHash: "",
          pHash: "",
        },
      ],
    };
  if (query.includes("fixMatchCandidates(")) return { fixMatchCandidates: seedCandidates(id) };
  return null;
}
