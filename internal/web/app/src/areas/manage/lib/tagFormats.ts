import type { CompanionSidecarInfo, FileManagementSpec } from "@/lib/graphql";

// The names the server gives to tag formats, for extensions that differ from them.
// Which formats a library supports comes from the server, not from this table.
const FORMAT_EXTENSIONS: Record<string, string[]> = {
  id3v2: ["mp3", "wav", "aiff", "aif"],
  vorbis: ["flac"],
  mp4: ["mp4", "m4a", "m4b", "m4v", "mov"],
  mkv: ["mkv", "mka", "mks", "webm"],
  "xmp-embedded": ["jpg", "jpeg", "png", "webp"],
  "xmp-sidecar": ["cr2", "cr3", "nef", "arw", "raf", "orf", "rw2", "pef", "srw", "xmp"],
  "nfo-sidecar": ["nfo"],
  "json-sidecar": ["json", "abs-json"],
  "opf-sidecar": ["opf"],
  "lrc-sidecar": ["lrc"],
};

/** Whether the library's server-reported tag formats cover this file. */
export function hasTagFormat(spec: FileManagementSpec | null | undefined, filePath: string) {
  return covers(spec?.tagWriteback?.formats ?? [], filePath);
}

function covers(formats: string[], filePath: string) {
  const ext = /\.([^./\\]+)$/.exec(filePath)?.[1].toLowerCase();
  if (!ext) return false;
  return formats.some((format) => format === ext || FORMAT_EXTENSIONS[format]?.includes(ext));
}

/** The library's formats that are separate files beside the media. */
export function separateTagFormats(spec: FileManagementSpec | null | undefined) {
  return (spec?.tagWriteback?.formats ?? []).filter((format) => format.endsWith("-sidecar"));
}

/** Whether this item can have its tags in a separate file, such as an .nfo or a RAW's .xmp. */
export function hasSeparateTagFile(
  spec: FileManagementSpec | null | undefined,
  filePath: string,
  sidecars: CompanionSidecarInfo[],
) {
  const formats = separateTagFormats(spec);
  return (
    covers(formats, filePath) ||
    sidecars.some((sc) => (sc.kind ?? "metadata") === "metadata" && covers(formats, sc.relPath))
  );
}
