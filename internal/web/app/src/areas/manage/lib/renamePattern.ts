// POWERTOOLS-3 — batch-rename pattern preview (pure, client-side).
//
// The preview is computed locally so the operator sees old→new before any server
// mutation; APPLY then hands the resulting (path, name) pairs to the journaled
// BatchRenameManagedPaths. Server-side validation is still the authority — this is
// only an affordance (the server may reject a name; the preview never invents a
// result).

import type { StringKey } from "@/strings";

/** One file the rename targets: its full managed path + current basename. */
export interface RenameSource {
  path: string;
  name: string;
}

export type CaseTransform = "keep" | "title" | "lower" | "upper";

export interface RenamePattern {
  /** Literal substring or regular expression to find in the stem (empty = no find/replace step). */
  find: string;
  /** Replacement for `find`. */
  replace: string;
  /** Optional `{n}` sequence prefix template, e.g. "Episode " → "Episode 01 …". */
  prefix: string;
  /** Optional `{n}` sequence suffix template appended to the stem, e.g. " ({n})". */
  suffix?: string;
  /** Starting sequence number for `{n}` / prefix / suffix numbering. */
  startAt: number;
  /** Zero-pad width for the sequence number (0 = no padding), at most MAX_PAD. */
  pad: number;
  /** Treat `find` as a JavaScript regular expression when true. */
  useRegex?: boolean;
  /** Match `find` case-sensitively when true (omitted defaults to true for legacy callers). */
  caseSensitive?: boolean;
  /** Case transformation applied to the stem before prefix/suffix attachment. */
  caseTransform?: CaseTransform;
  /** Replace dots (`.`) in the stem with spaces. */
  dotsToSpaces?: boolean;
  /** Replace underscores (`_`) in the stem with spaces. */
  underscoresToSpaces?: boolean;
  /** Collapse consecutive whitespace to a single space and trim stem edges. */
  collapseSpaces?: boolean;
  /** Remove `[tag]` bracketed groups from the stem. */
  stripBrackets?: boolean;
}

export const DEFAULT_PATTERN: RenamePattern = {
  find: "",
  replace: "",
  prefix: "",
  suffix: "",
  startAt: 1,
  pad: 2,
  useRegex: false,
  caseSensitive: false,
  caseTransform: "keep",
  dotsToSpaces: false,
  underscoresToSpaces: false,
  collapseSpaces: false,
  stripBrackets: false,
};

/** One previewed rename: the source path plus old and proposed-new basenames. */
export interface RenamePreview {
  path: string;
  oldName: string;
  newName: string;
  /** True when newName differs from oldName (an actual change to apply). */
  changed: boolean;
}

/** Visual diff segments for comparing an old basename against its proposed new basename. */
export interface FilenameDiff {
  prefix: string;
  removed: string;
  added: string;
  suffix: string;
}

export interface RenamePreset {
  id: string;
  labelKey: StringKey;
  pattern: RenamePattern;
}

export const RENAME_PRESETS: readonly RenamePreset[] = [
  {
    id: "clean-separators",
    labelKey: "renamePresetCleanSeparators",
    pattern: {
      ...DEFAULT_PATTERN,
      dotsToSpaces: true,
      underscoresToSpaces: true,
      collapseSpaces: true,
    },
  },
  {
    id: "episode",
    labelKey: "renamePresetEpisode",
    pattern: {
      ...DEFAULT_PATTERN,
      prefix: "S01E{n} - ",
      startAt: 1,
      pad: 2,
    },
  },
  {
    id: "track",
    labelKey: "renamePresetTrack",
    pattern: {
      ...DEFAULT_PATTERN,
      prefix: "{n} - ",
      startAt: 1,
      pad: 2,
    },
  },
  {
    id: "strip-brackets",
    labelKey: "renamePresetStripBrackets",
    pattern: {
      ...DEFAULT_PATTERN,
      stripBrackets: true,
      collapseSpaces: true,
    },
  },
  {
    id: "title-case",
    labelKey: "renamePresetTitleCase",
    pattern: {
      ...DEFAULT_PATTERN,
      dotsToSpaces: true,
      underscoresToSpaces: true,
      collapseSpaces: true,
      caseTransform: "title",
    },
  },
];

/** Split a basename into stem + extension (extension includes the dot). */
function splitExt(name: string): [string, string] {
  const dot = name.lastIndexOf(".");
  if (dot <= 0) return [name, ""];
  return [name.slice(0, dot), name.slice(dot)];
}

/** The widest padding that the server's filename templates accept ("|pad:4"). */
export const MAX_PAD = 4;

function padNumber(value: number, width: number): string {
  const text = String(value);
  return width > 0 ? text.padStart(Math.min(width, MAX_PAD), "0") : text;
}

function escapeRegExp(text: string): string {
  return text.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
}

function toTitleCase(text: string): string {
  return text
    .toLocaleLowerCase()
    .replace(/(^|[^\p{L}\p{N}'’])(\p{L})/gu, (_, sep: string, ch: string) => {
      return `${sep}${ch.toLocaleUpperCase()}`;
    });
}

/**
 * Validate `pattern.find` as a JavaScript regular expression when `useRegex` is enabled.
 * Returns `null` when valid (or when regex mode is disabled / find is empty), or an error message.
 */
export function validatePatternRegex(pattern: RenamePattern): string | null {
  if (!pattern.useRegex || pattern.find === "") return null;
  const flags = (pattern.caseSensitive ?? true) ? "g" : "gi";
  try {
    new RegExp(pattern.find, flags);
    return null;
  } catch (err) {
    return err instanceof Error ? err.message : "Invalid regular expression";
  }
}

/** True when any rule in `pattern` differs from `DEFAULT_PATTERN`. */
export function isPatternNonDefault(pattern: RenamePattern): boolean {
  return (
    pattern.find !== DEFAULT_PATTERN.find ||
    pattern.replace !== DEFAULT_PATTERN.replace ||
    pattern.prefix !== DEFAULT_PATTERN.prefix ||
    (pattern.suffix ?? "") !== (DEFAULT_PATTERN.suffix ?? "") ||
    pattern.startAt !== DEFAULT_PATTERN.startAt ||
    pattern.pad !== DEFAULT_PATTERN.pad ||
    Boolean(pattern.useRegex) !== Boolean(DEFAULT_PATTERN.useRegex) ||
    Boolean(pattern.caseSensitive) !== Boolean(DEFAULT_PATTERN.caseSensitive) ||
    (pattern.caseTransform ?? "keep") !== (DEFAULT_PATTERN.caseTransform ?? "keep") ||
    Boolean(pattern.dotsToSpaces) !== Boolean(DEFAULT_PATTERN.dotsToSpaces) ||
    Boolean(pattern.underscoresToSpaces) !== Boolean(DEFAULT_PATTERN.underscoresToSpaces) ||
    Boolean(pattern.collapseSpaces) !== Boolean(DEFAULT_PATTERN.collapseSpaces) ||
    Boolean(pattern.stripBrackets) !== Boolean(DEFAULT_PATTERN.stripBrackets)
  );
}

/**
 * Apply the pattern to one stem at sequence index `seq`. The order is:
 *   1. optional cleanup toggles (dots→spaces, underscores→spaces, strip [tags]);
 *   2. find/replace (literal or regex, obeying `caseSensitive`);
 *   3. optional case transform (`title`, `lower`, `upper`);
 *   4. optional whitespace collapse + trim;
 *   5. prefix and suffix templates with `{n}` sequence substitution.
 */
function applyToStem(stem: string, pattern: RenamePattern, seq: number): string {
  let next = stem;

  if (pattern.dotsToSpaces) {
    next = next.split(".").join(" ");
  }
  if (pattern.underscoresToSpaces) {
    next = next.split("_").join(" ");
  }
  if (pattern.stripBrackets) {
    next = next.replace(/\[[^\]]*\]/g, "");
  }

  if (pattern.find !== "") {
    const caseSensitive = pattern.caseSensitive ?? true;
    if (pattern.useRegex) {
      try {
        const re = new RegExp(pattern.find, caseSensitive ? "g" : "gi");
        next = next.replace(re, pattern.replace);
      } catch {
        // Invalid regex: preview never throws; surface validation via validatePatternRegex.
      }
    } else if (caseSensitive) {
      next = next.split(pattern.find).join(pattern.replace);
    } else {
      const re = new RegExp(escapeRegExp(pattern.find), "gi");
      next = next.replace(re, () => pattern.replace);
    }
  }

  switch (pattern.caseTransform ?? "keep") {
    case "lower":
      next = next.toLocaleLowerCase();
      break;
    case "upper":
      next = next.toLocaleUpperCase();
      break;
    case "title":
      next = toTitleCase(next);
      break;
    case "keep":
      break;
  }

  if (pattern.collapseSpaces) {
    next = next.replace(/\s+/g, " ").trim();
  }

  const num = padNumber(seq, pattern.pad);

  if (pattern.prefix !== "") {
    // `{n}` substitutes the sequence number in place and keeps the stem after the
    // rendered prefix; a prefix with no `{n}` token gets the number appended.
    next = pattern.prefix.includes("{n}")
      ? `${pattern.prefix.split("{n}").join(num)}${next}`
      : `${pattern.prefix}${num} ${next}`;
  }

  if (pattern.suffix && pattern.suffix !== "") {
    const renderedSuffix = pattern.suffix.includes("{n}")
      ? pattern.suffix.split("{n}").join(num)
      : pattern.suffix;
    next = `${next}${renderedSuffix}`;
  }

  return next;
}

/**
 * Compute prefix / removed / added / suffix diff segments between `oldName` and `newName`.
 * Invariants:
 *   prefix + removed + suffix === oldName
 *   prefix + added + suffix === newName
 */
export function diffFilename(oldName: string, newName: string): FilenameDiff {
  if (oldName === newName) {
    return { prefix: oldName, removed: "", added: "", suffix: "" };
  }

  const minLen = Math.min(oldName.length, newName.length);
  let prefixLen = 0;
  while (prefixLen < minLen && oldName[prefixLen] === newName[prefixLen]) {
    prefixLen += 1;
  }

  const oldRemaining = oldName.length - prefixLen;
  const newRemaining = newName.length - prefixLen;
  const maxSuffix = Math.min(oldRemaining, newRemaining);
  let suffixLen = 0;
  while (
    suffixLen < maxSuffix &&
    oldName[oldName.length - 1 - suffixLen] === newName[newName.length - 1 - suffixLen]
  ) {
    suffixLen += 1;
  }

  const prefix = oldName.slice(0, prefixLen);
  const suffix = suffixLen > 0 ? oldName.slice(oldName.length - suffixLen) : "";
  const removed = oldName.slice(prefixLen, oldName.length - suffixLen);
  const added = newName.slice(prefixLen, newName.length - suffixLen);
  return { prefix, removed, added, suffix };
}

/**
 * Compute the old→new preview for every source. Sequence numbering counts from
 * `startAt` across the sources in the given order. Extensions are preserved.
 */
export function previewRenames(
  sources: readonly RenameSource[],
  pattern: RenamePattern,
): RenamePreview[] {
  return sources.map((source, index) => {
    const [stem, ext] = splitExt(source.name);
    const newStem = applyToStem(stem, pattern, pattern.startAt + index);
    const newName = `${newStem}${ext}`;
    return {
      path: source.path,
      oldName: source.name,
      newName,
      changed: newName !== source.name && newName.trim() !== "",
    };
  });
}

/** The (path, name) pairs to send to BatchRenameManagedPaths — changes only. */
export function changedRenames(
  previews: readonly RenamePreview[],
): { path: string; name: string }[] {
  return previews.filter((p) => p.changed).map((p) => ({ path: p.path, name: p.newName }));
}
