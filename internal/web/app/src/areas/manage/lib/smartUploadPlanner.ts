import { postJSON } from "@/lib/api";
import { droppedRelativeDir, type MediaUploadParse, type MediaUploadTarget } from "./mediaUpload";

export type UploadPlacementKind = "matched" | "title-year" | "sequence" | "folder";
export type UploadPlacementMode = "auto" | "folder";

export interface MediaUploadPlanInput {
  clientID: string;
  fileName: string;
  relativeDir: string;
}

export interface MediaUploadPlan {
  clientID: string;
  fileName: string;
  relativeDir: string;
  parsed?: MediaUploadParse;
  target?: MediaUploadTarget;
  destination: string;
  placementKind: UploadPlacementKind;
  conflict: boolean;
}

export interface DroppedUploadFile {
  file: File;
  relativeDir: string;
}

/**
 * Calls the server-side Smart Upload Destination Planner (`POST /api/media/uploads/plan`)
 * so dropped files and folders receive canonical destinations + collision checks before upload.
 */
export async function planMediaUploads(
  libraryID: string,
  targetFolder: string,
  mode: UploadPlacementMode,
  items: MediaUploadPlanInput[],
): Promise<MediaUploadPlan[]> {
  const result = await postJSON<{ plans: MediaUploadPlan[] }>("/api/media/uploads/plan", {
    libraryID,
    targetFolder,
    mode,
    items,
  });
  return result.plans ?? [];
}

const VIDEO_EXTS = new Set([".mkv", ".mp4", ".m4v", ".mov", ".avi", ".webm", ".ts"]);
const EPISODIC_RE = /^(.+?)[.\s_-]+(?:s(\d{1,2})e(\d{1,3})|(\d{1,2})x(\d{2,3}))(?:[.\s_-]|$)/i;
const TITLE_YEAR_PAREN_RE = /^(.+?)\s*\(((?:19|20)\d{2})\)\s*$/;
const TITLE_YEAR_DOT_RE =
  /^(.+?)[.\s_-]+((?:19|20)\d{2})(?:[.\s_-]+(?:2160p|1080p|720p|480p|4k|uhd|hdr|bluray|bdrip|web|webrip|h264|h265|x264|x265|hevc)|[.\s_-]|$)/i;

function cleanTitle(raw: string): string {
  return raw
    .replace(/[._]+/g, " ")
    .replace(/\s+/g, " ")
    .replace(/^[-\s]+|[-\s]+$/g, "");
}

function joinPath(base: string, ...segments: string[]): string {
  const cleanBase = base.replace(/[/\\]+$/, "");
  const cleanSegs = segments
    .flatMap((s) => s.split(/[/\\]+/))
    .map((s) => s.trim())
    .filter((s) => s && s !== "." && s !== "..");
  if (cleanSegs.length === 0) return cleanBase || "/";
  return `${cleanBase}/${cleanSegs.join("/")}`;
}

/**
 * Pure client-side destination hint used immediately for instant preview or tests
 * while/if the server planner request is in flight.
 */
export function computeLocalSmartDestination(
  baseRoot: string,
  fileName: string,
  relativeDir: string,
  mode: UploadPlacementMode = "auto",
): { destination: string; placementKind: UploadPlacementKind } {
  const cleanRel = relativeDir
    .replace(/\\/g, "/")
    .split("/")
    .map((s) => s.trim())
    .filter((s) => s && s !== "." && s !== "..")
    .join("/");

  if (mode === "folder") {
    return {
      destination: cleanRel ? joinPath(baseRoot, cleanRel) : baseRoot,
      placementKind: "folder",
    };
  }

  const dot = fileName.lastIndexOf(".");
  const ext = dot > 0 ? fileName.slice(dot).toLowerCase() : "";
  const stem = dot > 0 ? fileName.slice(0, dot) : fileName;

  if (VIDEO_EXTS.has(ext)) {
    const ep = EPISODIC_RE.exec(stem);
    if (ep) {
      const rawTitle = cleanTitle(ep[1]);
      const seqNum = Number(ep[2] || ep[4] || 1);
      const seasonDir = `Season ${String(seqNum).padStart(2, "0")}`;
      if (rawTitle) {
        return {
          destination: joinPath(baseRoot, rawTitle, seasonDir),
          placementKind: "sequence",
        };
      }
    }
    const paren = TITLE_YEAR_PAREN_RE.exec(stem);
    if (paren) {
      const title = cleanTitle(paren[1]);
      if (title) {
        return {
          destination: joinPath(baseRoot, `${title} (${paren[2]})`),
          placementKind: "title-year",
        };
      }
    }
    const dotted = TITLE_YEAR_DOT_RE.exec(stem);
    if (dotted) {
      const title = cleanTitle(dotted[1]);
      if (title) {
        return {
          destination: joinPath(baseRoot, `${title} (${dotted[2]})`),
          placementKind: "title-year",
        };
      }
    }
  }

  return {
    destination: cleanRel ? joinPath(baseRoot, cleanRel) : baseRoot,
    placementKind: "folder",
  };
}

interface WebKitEntryLike {
  isFile: boolean;
  isDirectory: boolean;
  name: string;
  file: (success: (f: File) => void, error?: (err: unknown) => void) => void;
  createReader: () => {
    readEntries: (
      success: (entries: WebKitEntryLike[]) => void,
      error?: (err: unknown) => void,
    ) => void;
  };
}

function readAllEntries(entry: WebKitEntryLike): Promise<WebKitEntryLike[]> {
  return new Promise((resolve) => {
    const reader = entry.createReader();
    const acc: WebKitEntryLike[] = [];
    const step = () => {
      reader.readEntries(
        (batch) => {
          if (batch.length === 0) {
            resolve(acc);
            return;
          }
          acc.push(...batch);
          step();
        },
        () => resolve(acc),
      );
    };
    step();
  });
}

async function walkEntry(
  entry: WebKitEntryLike,
  relDir: string,
  out: DroppedUploadFile[],
): Promise<void> {
  if (entry.isFile) {
    const file = await new Promise<File | null>((resolve) => {
      entry.file(
        (f) => resolve(f),
        () => resolve(null),
      );
    });
    if (file) out.push({ file, relativeDir: relDir });
    return;
  }
  if (entry.isDirectory) {
    const nextDir = relDir ? `${relDir}/${entry.name}` : entry.name;
    const children = await readAllEntries(entry);
    for (const child of children) {
      await walkEntry(child, nextDir, out);
    }
  }
}

/**
 * Collects files from a drop event, recursively traversing dropped folders via
 * `DataTransferItem.webkitGetAsEntry()` when supported, falling back to `files`.
 */
export async function collectDroppedFiles(
  dataTransfer: DataTransfer,
): Promise<DroppedUploadFile[]> {
  const items = Array.from(dataTransfer.items ?? []);
  const entries = items
    .map(
      (item) =>
        (
          item as DataTransferItem & {
            webkitGetAsEntry?: () => WebKitEntryLike | null;
          }
        ).webkitGetAsEntry?.() as unknown as WebKitEntryLike | null | undefined,
    )
    .filter((entry): entry is WebKitEntryLike => Boolean(entry));

  if (entries.length > 0) {
    const collected: DroppedUploadFile[] = [];
    for (const entry of entries) {
      await walkEntry(entry, "", collected);
    }
    if (collected.length > 0) return collected;
  }

  return Array.from(dataTransfer.files).map((file) => ({
    file,
    relativeDir: droppedRelativeDir(file),
  }));
}
