import type { FileManagementSpec } from "@/lib/graphql";

// The names the server gives to tag formats, for extensions that differ from them.
// Which formats a library supports comes from the server, not from this table.
const FORMAT_EXTENSIONS: Record<string, string[]> = {
  id3v2: ["mp3", "wav", "aiff", "aif"],
  vorbis: ["flac"],
  mp4: ["mp4", "m4a", "m4b", "m4v", "mov"],
  mkv: ["mkv", "mka", "mks", "webm"],
  "xmp-embedded": ["jpg", "jpeg", "png", "webp"],
  "xmp-sidecar": ["cr2", "cr3", "nef", "arw", "raf", "orf", "rw2", "pef", "srw"],
};

/** Whether the library's server-reported tag formats cover this file. */
export function hasTagFormat(spec: FileManagementSpec | null | undefined, filePath: string) {
  const ext = /\.([^./\\]+)$/.exec(filePath)?.[1].toLowerCase();
  if (!ext) return false;
  return (spec?.tagWriteback?.formats ?? []).some(
    (format) => format === ext || FORMAT_EXTENSIONS[format]?.includes(ext),
  );
}
