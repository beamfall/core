import { spawnSync } from "node:child_process";
import { mkdtempSync, readdirSync, rmSync, utimesSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { ADMIN_PASSWORD, graphqlWithSeedManager } from "./harness";

// A synthetic Photos-plugin Library for the Timeline specs (CORE-2985). The
// pictures are generated test-pattern frames with no EXIF, so the photos
// plugin dates each one from its file time; the files are stamped across a run
// of months, a few per month, so the Timeline has years and months to scrub.

export interface PhotoTimelineSpec {
  title: string;
  /** The newest month, "YYYY-MM"; the run counts back from it. */
  newest: string;
  months: number;
  perMonth: number;
}

export const TEST_TIMELINE: PhotoTimelineSpec = {
  title: "Timeline Photos",
  newest: "2024-06",
  months: 42,
  perMonth: 3,
};

export interface SeededPhotoLibrary {
  libraryID: string;
  root: string;
  /** The month keys the files were stamped in, newest first. */
  months: string[];
  total: number;
}

/** The month keys of `spec`, newest first ("2024-06", "2024-05", ...). */
export function timelineMonths(spec: PhotoTimelineSpec): string[] {
  const [year, month] = spec.newest.split("-").map(Number);
  return Array.from({ length: spec.months }, (_, back) => {
    const at = new Date(Date.UTC(year, month - 1 - back, 1));
    return `${at.getUTCFullYear()}-${String(at.getUTCMonth() + 1).padStart(2, "0")}`;
  });
}

/** Writes the pictures under `root` and stamps each into its month. Needs ffmpeg on PATH. */
function writePhotos(root: string, spec: PhotoTimelineSpec, months: string[]): number {
  const total = months.length * spec.perMonth;
  // One ffmpeg run writes every frame; the moving test pattern keeps each distinct.
  const result = spawnSync(
    "ffmpeg",
    [
      "-hide_banner",
      "-loglevel",
      "error",
      "-y",
      "-f",
      "lavfi",
      "-i",
      "testsrc2=size=160x120:rate=1",
      "-frames:v",
      String(total),
      "-q:v",
      "6",
      join(root, "photo-%04d.jpg"),
    ],
    { encoding: "utf8" },
  );
  if (result.error || result.status !== 0) {
    throw new Error(
      `ffmpeg could not write the photos (is ffmpeg installed?): ${
        result.error?.message ?? result.stderr
      }`,
    );
  }
  const files = readdirSync(root)
    .filter((name) => name.endsWith(".jpg"))
    .sort();
  files.forEach((name, index) => {
    const [year, month] = months[Math.floor(index / spec.perMonth)].split("-").map(Number);
    // Mid-month, mid-day UTC: no zone puts the picture in another month. Long
    // past, so the scanner's stability window never skips it.
    const at = new Date(Date.UTC(year, month - 1, 10 + (index % spec.perMonth), 12));
    utimesSync(join(root, name), at, at);
  });
  return files.length;
}

interface TimelineRead {
  total: number;
  dates: { key: string; count: number }[];
}

async function timelineRead(baseURL: string, libraryID: string): Promise<TimelineRead | null> {
  const data = (await graphqlWithSeedManager(
    baseURL,
    'query T($libraryID: String!) { libraryItems(libraryID: $libraryID, sort: "field:capture-date", direction: "desc", limit: 1, offset: 0, dateBucket: "month") { total dates { key count } } }',
    { libraryID },
  )) as { libraryItems?: TimelineRead | null };
  return data.libraryItems ?? null;
}

async function openSeedAdminSession(baseURL: string): Promise<void> {
  await graphqlWithSeedManager(
    baseURL,
    "mutation V($password: String!) { verifyAdminSession(password: $password) { active } }",
    { password: ADMIN_PASSWORD },
  );
}

/**
 * Generates `spec` as pictures, creates a Photos-plugin Library over them,
 * scans it and waits until the Timeline reports every picture in its month.
 * Only for the self-booted harness: the server reads the files from this host.
 */
export async function seedPhotoLibrary(
  baseURL: string,
  spec: PhotoTimelineSpec = TEST_TIMELINE,
  timeoutMs = 90_000,
): Promise<SeededPhotoLibrary> {
  const root = mkdtempSync(join(tmpdir(), "beamfall-e2e-photos-"));
  try {
    const months = timelineMonths(spec);
    const total = writePhotos(root, spec, months);
    await openSeedAdminSession(baseURL);
    const created = (await graphqlWithSeedManager(
      baseURL,
      "mutation C($title: String!, $pluginID: String, $roots: [String!]) { createLibrary(title: $title, pluginID: $pluginID, roots: $roots) { id } }",
      { title: spec.title, pluginID: "photos", roots: [root] },
    )) as { createLibrary?: { id?: string } };
    const libraryID = created.createLibrary?.id;
    if (!libraryID) throw new Error(`createLibrary returned ${JSON.stringify(created)}`);
    await graphqlWithSeedManager(
      baseURL,
      "mutation S($libraryID: String!, $root: String!) { scanLibrary(libraryID: $libraryID, root: $root) { id status } }",
      { libraryID, root },
    );

    const deadline = Date.now() + timeoutMs;
    let read: TimelineRead | null = null;
    while (Date.now() < deadline) {
      read = await timelineRead(baseURL, libraryID).catch(() => null);
      const dated = (read?.dates ?? []).reduce((sum, date) => sum + date.count, 0);
      if (read && read.total === total && dated === total && read.dates.length === months.length)
        return { libraryID, root, months, total };
      await new Promise((resolve) => setTimeout(resolve, 500));
    }
    throw new Error(
      `photo library ${libraryID} never dated ${total} pictures over ${months.length} months; saw ${JSON.stringify(read)}`,
    );
  } catch (err) {
    rmSync(root, { recursive: true, force: true });
    throw err;
  }
}

/** Soft-deletes the seeded Library and removes its files. */
export async function removePhotoLibrary(
  baseURL: string,
  library: SeededPhotoLibrary,
): Promise<void> {
  try {
    await openSeedAdminSession(baseURL);
    await graphqlWithSeedManager(
      baseURL,
      "mutation D($libraryID: String!) { deleteLibrary(libraryID: $libraryID) }",
      { libraryID: library.libraryID },
    );
  } finally {
    rmSync(library.root, { recursive: true, force: true });
  }
}
