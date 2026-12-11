import type {
  LibrarySetupFieldInfo,
  LibrarySetupInfo,
  LibrarySetupRefusal,
  LibrarySetupValueInput,
} from "@/lib/graphql/types";

// The generic Add a library setup form (CORE-4028, ADR-0248): its draft, which
// fields show, the client-side checks that mirror the server's, and the setup
// values createLibrary takes. Nothing here knows a plugin or a media type; the
// form is read from the library type's declared setup alone.

/** The plugin SDK's default caps (MaxLibrarySetupListItems, MaxLibrarySetupValueBytes). */
export const DEFAULT_MAX_ITEMS = 500;
const DEFAULT_MAX_VALUE_BYTES = 4096;

export interface SetupListItem {
  value: string;
  /** What to show for it, a search result's title; the value when absent. */
  label?: string;
}

export interface SetupHeaderRow {
  key: number;
  name: string;
  value: string;
}

/**
 * One field's draft. `value` holds a scalar field's value ("true"/"false" for
 * a toggle) and, for a list field, the text not yet added.
 */
export interface SetupFieldDraft {
  value: string;
  items: SetupListItem[];
  headers: SetupHeaderRow[];
}

export type SetupDraft = Record<string, SetupFieldDraft>;

/** A problem with a field (index -1) or with one item of a list field. */
export interface SetupProblem {
  index: number;
  code: string;
}

export type SetupProblems = Record<string, SetupProblem[]>;

/** The refusal field name the server uses for the folder field. */
export const FOLDERS_FIELD = "folders";

export function setupFields(setup: LibrarySetupInfo): LibrarySetupFieldInfo[] {
  return setup.fields ?? [];
}

/** Secret values are write-only: never prefilled, never sent back. */
export function isSecretField(field: LibrarySetupFieldInfo): boolean {
  return (
    field.secret ||
    field.type === "secret" ||
    field.type === "header-list" ||
    Boolean(field.credential)
  );
}

export function isListField(field: LibrarySetupFieldInfo): boolean {
  return field.type === "url-list" || field.type === "text-list" || field.type === "header-list";
}

export function maxItems(field: LibrarySetupFieldInfo): number {
  return field.maxItems && field.maxItems > 0 ? field.maxItems : DEFAULT_MAX_ITEMS;
}

/** The starting draft: declared defaults, except on secret fields. */
export function initialSetupDraft(setup: LibrarySetupInfo): SetupDraft {
  const draft: SetupDraft = {};
  for (const field of setupFields(setup)) {
    let value = isSecretField(field) || isListField(field) ? "" : (field.default ?? "");
    if (field.type === "toggle") value = value === "true" ? "true" : "false";
    draft[field.name] = { value, items: [], headers: [] };
  }
  return draft;
}

/**
 * Whether a field shows: its visibleWhen field (itself shown) has the given
 * value. A condition naming a field the setup lacks hides the field.
 */
export function fieldVisible(
  field: LibrarySetupFieldInfo,
  fields: readonly LibrarySetupFieldInfo[],
  draft: SetupDraft,
  seen: ReadonlySet<string> = new Set(),
): boolean {
  const condition = field.visibleWhen;
  if (!condition) return true;
  if (seen.has(field.name)) return false;
  const controller = fields.find((other) => other.name === condition.field);
  if (!controller) return false;
  if (!fieldVisible(controller, fields, draft, new Set([...seen, field.name]))) return false;
  // An empty value reads as the declared default, as the server reads it.
  const value = draft[controller.name]?.value ?? "";
  return (value === "" ? (controller.default ?? "") : value) === condition.equals;
}

/** An http(s) address with a host and no spaces, as the server checks it. */
export function validSetupURL(raw: string): boolean {
  if (/[\s\0]/.test(raw)) return false;
  try {
    const url = new URL(raw);
    return (url.protocol === "http:" || url.protocol === "https:") && url.hostname !== "";
  } catch {
    return false;
  }
}

const SCHEME = /^[a-z][a-z0-9+.-]*:/i;

/** Whether typed text is meant as an address rather than a name to search for. */
export function looksLikeAddress(text: string): boolean {
  return SCHEME.test(text.trim());
}

// RFC 9110 token characters, as the SDK checks a header-list name.
const HEADER_NAME = /^[A-Za-z0-9!#$%&'*+.^_`|~-]+$/;
const HEADER_VALUE_CONTROL = /[\0-\x08\n-\x1f\x7f]/;

function tooLong(field: LibrarySetupFieldInfo, text: string): boolean {
  if (new TextEncoder().encode(text).length > DEFAULT_MAX_VALUE_BYTES) return true;
  return Boolean(field.maxLength && [...text].length > field.maxLength);
}

/** What adding `text` to a list field would refuse, or null when it may be added. */
export function listItemProblem(
  field: LibrarySetupFieldInfo,
  items: readonly SetupListItem[],
  text: string,
): string | null {
  if (!text.trim()) return "shape";
  if (items.length >= maxItems(field)) return "too-many";
  if (field.type === "url-list" && !validSetupURL(text)) return "invalid-url";
  if (tooLong(field, text)) return "too-long";
  if (items.some((item) => item.value === text)) return "duplicate";
  return null;
}

/**
 * Adds the text still in each shown list field's box, so pasting an address
 * and pressing Create works, and drops header rows left wholly empty. Text
 * that cannot be added stays, with its problem.
 */
export function commitPendingItems(
  setup: LibrarySetupInfo,
  draft: SetupDraft,
): { draft: SetupDraft; problems: SetupProblems } {
  const fields = setupFields(setup);
  const next: SetupDraft = { ...draft };
  const problems: SetupProblems = {};
  for (const field of fields) {
    const entry = draft[field.name];
    if (field.type === "header-list" && entry) {
      // A row left wholly empty was added by mistake, not typed wrong.
      const headers = entry.headers.filter((row) => row.name.trim() || row.value);
      if (headers.length !== entry.headers.length) next[field.name] = { ...entry, headers };
      continue;
    }
    if (!isListField(field)) continue;
    if (!fieldVisible(field, fields, draft)) continue;
    const text = entry?.value.trim() ?? "";
    if (!entry || !text) continue;
    const problem = listItemProblem(field, entry.items, text);
    if (problem) problems[field.name] = [{ index: -1, code: problem }];
    else next[field.name] = { ...entry, value: "", items: [...entry.items, { value: text }] };
  }
  return { draft: next, problems };
}

/**
 * The checks the server would refuse anyway, run before submit so the owner
 * gets them on the field at once. Hidden fields are not checked or sent.
 * Patterns are left to the server, whose regexp syntax is not JavaScript's.
 */
export function checkSetupDraft(setup: LibrarySetupInfo, draft: SetupDraft): SetupProblems {
  const fields = setupFields(setup);
  const problems: SetupProblems = {};
  const add = (name: string, index: number, code: string) => {
    problems[name] = [...(problems[name] ?? []), { index, code }];
  };
  for (const field of fields) {
    if (!fieldVisible(field, fields, draft)) continue;
    const entry = draft[field.name] ?? { value: "", items: [], headers: [] };
    if (field.type === "header-list") {
      if (field.required && entry.headers.length === 0) add(field.name, -1, "required");
      if (entry.headers.length > maxItems(field)) add(field.name, -1, "too-many");
      const seen = new Set<string>();
      entry.headers.forEach((row, index) => {
        const key = row.name.toLowerCase();
        if (
          !HEADER_NAME.test(row.name) ||
          !row.value ||
          HEADER_VALUE_CONTROL.test(row.value) ||
          row.name.length > 128
        ) {
          add(field.name, index, "shape");
        } else if (tooLong(field, row.value)) {
          add(field.name, index, "too-long");
        } else if (seen.has(key)) {
          add(field.name, index, "duplicate");
        }
        seen.add(key);
      });
    } else if (isListField(field)) {
      if (entry.value.trim()) add(field.name, -1, "pending");
      else if (field.required && entry.items.length === 0) add(field.name, -1, "required");
      if (entry.items.length > maxItems(field)) add(field.name, -1, "too-many");
    } else {
      const value = entry.value;
      if (field.type === "toggle") continue;
      const serverConfigured = field.credential?.scope === "server" && field.credential.configured;
      if (!value) {
        if (field.required && !serverConfigured) add(field.name, -1, "required");
      } else if (field.type === "url" && !validSetupURL(value)) {
        add(field.name, -1, "invalid-url");
      } else if (tooLong(field, value)) {
        add(field.name, -1, "too-long");
      } else if (
        field.type === "select" &&
        !(field.options ?? []).some((option) => option.value === value)
      ) {
        add(field.name, -1, "option");
      }
    }
  }
  return problems;
}

/** The setup values createLibrary takes: shown fields with something entered. */
export function setupValues(setup: LibrarySetupInfo, draft: SetupDraft): LibrarySetupValueInput[] {
  const fields = setupFields(setup);
  const values: LibrarySetupValueInput[] = [];
  for (const field of fields) {
    if (!fieldVisible(field, fields, draft)) continue;
    const entry = draft[field.name];
    if (!entry) continue;
    if (field.type === "header-list") {
      if (entry.headers.length > 0) {
        values.push({
          name: field.name,
          headers: entry.headers.map((row) => ({ name: row.name, value: row.value })),
        });
      }
    } else if (isListField(field)) {
      if (entry.items.length > 0) {
        values.push({ name: field.name, values: entry.items.map((item) => item.value) });
      }
    } else if (entry.value !== "") {
      values.push({ name: field.name, value: entry.value });
    }
  }
  return values;
}

/** The draft with every secret value dropped, once a submit has used them. */
export function withoutSecrets(setup: LibrarySetupInfo, draft: SetupDraft): SetupDraft {
  const next: SetupDraft = { ...draft };
  for (const field of setupFields(setup)) {
    const entry = next[field.name];
    if (!entry || !isSecretField(field)) continue;
    next[field.name] = {
      value: "",
      items: [],
      headers: entry.headers.map((row) => ({ ...row, value: "" })),
    };
  }
  return next;
}

/** Refusals grouped by field, as problems. */
export function problemsFromRefusals(refusals: readonly LibrarySetupRefusal[]): SetupProblems {
  const problems: SetupProblems = {};
  for (const refusal of refusals) {
    problems[refusal.field] = [
      ...(problems[refusal.field] ?? []),
      { index: refusal.index, code: refusal.code },
    ];
  }
  return problems;
}

/**
 * An artwork address safe to load: resolved against this page, http(s) and
 * served by this server, since a directory's remote image would tell a third
 * party who is browsing.
 */
export function safeArtworkURL(src: string | null | undefined): string | null {
  if (!src) return null;
  let url: URL;
  try {
    url = new URL(src, window.location.href);
  } catch {
    return null;
  }
  if (url.protocol !== "http:" && url.protocol !== "https:") return null;
  if (url.origin !== window.location.origin) return null;
  return url.href;
}
