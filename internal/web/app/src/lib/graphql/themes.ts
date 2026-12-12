// The session Profile's custom themes (ADR-0231 D6, CORE-1178) for the Theme Studio (CORE-1185).
// Core validates every write with its resolver: a document that fails the schema is rejected with
// the resolver's reason, and one that fails contrast is stored as authored and answered with the
// repairs the resolver makes. Types mirror internal/graph/graph_theme.go.

import { graphql } from "@/lib/api";

/** One contrast repair the resolver made: the role and scheme, authored and repaired colours. */
export interface ThemeRepairInfo {
  scheme: string;
  role: string;
  from: string;
  to: string;
  reason: string;
}

/** One of the Profile's stored themes; `document` is the theme as authored (compacted JSON). */
export interface ThemeInfo {
  themeID: string;
  document: string;
  selected: boolean;
  createdAt: string;
  updatedAt: string;
  repairs: ThemeRepairInfo[];
}

/** The server-default layer: the owner's default theme document and the operator accent. */
export interface ServerThemeInfo {
  document: string;
  accentColor: string;
}

const THEME_FIELDS =
  "themeID document selected createdAt updatedAt repairs { scheme role from to reason }";

const THEMES_QUERY = `query Themes { themes { ${THEME_FIELDS} } }`;

const SERVER_DEFAULT_THEME_QUERY =
  "query ServerDefaultTheme { serverDefaultTheme { document accentColor } }";

const SAVE_THEME_MUTATION = `mutation SaveTheme($themeID: String, $document: String!) {
  saveTheme(themeID: $themeID, document: $document) { ${THEME_FIELDS} }
}`;

const DELETE_THEME_MUTATION =
  "mutation DeleteTheme($themeID: String!) { deleteTheme(themeID: $themeID) }";

/** Themes — the session Profile's stored themes, oldest first. */
export async function fetchThemes(): Promise<ThemeInfo[]> {
  const data = await graphql<{ themes: ThemeInfo[] | null }>(THEMES_QUERY, {});
  return data.themes ?? [];
}

/** ServerDefaultTheme — the layer every Profile's theme resolves over. */
export async function fetchServerDefaultTheme(): Promise<ServerThemeInfo> {
  const data = await graphql<{ serverDefaultTheme: ServerThemeInfo }>(
    SERVER_DEFAULT_THEME_QUERY,
    {},
  );
  return data.serverDefaultTheme;
}

/** SaveTheme — create a theme, or replace the one named by `themeID`. */
export async function saveTheme(document: string, themeID?: string): Promise<ThemeInfo> {
  const data = await graphql<{ saveTheme: ThemeInfo }>(SAVE_THEME_MUTATION, {
    themeID: themeID || null,
    document,
  });
  return data.saveTheme;
}

/** DeleteTheme — remove one of the Profile's themes (clears the selection when it named it). */
export async function deleteTheme(themeID: string): Promise<boolean> {
  const data = await graphql<{ deleteTheme: boolean }>(DELETE_THEME_MUTATION, { themeID });
  return data.deleteTheme;
}
