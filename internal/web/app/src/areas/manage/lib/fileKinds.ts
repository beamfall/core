import type { StringKey } from "@/strings";

const FILE_KIND_LABELS: Record<string, StringKey> = {
  rename: "fileKindRename",
  organize: "fileKindOrganize",
  move: "fileKindMove",
  trash: "fileKindTrash",
  hygiene: "fileKindHygiene",
  "write-tags": "fileKindWriteTags",
  "tag-writeback": "fileKindWriteTags",
  "tag-readback": "fileKindReadTags",
  skip: "fileKindSkip",
};

/** The name of a file plan, action or batch kind, or the kind itself when it is unknown. */
export function fileKindLabel(kind: string, t: (key: StringKey) => string): string {
  const key = Object.hasOwn(FILE_KIND_LABELS, kind) ? FILE_KIND_LABELS[kind] : undefined;
  return key ? t(key) : kind;
}
