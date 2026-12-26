import type { SubjectKind } from "./types";

// The tabs in display order. `advanced` tabs show only in the Advanced view,
// or when the address names one. `media` tabs edit a Media record, so they do
// not apply to an Entity.
export const ITEM_EDITOR_TABS = [
  { id: "details", media: true, advanced: false },
  { id: "artwork", media: true, advanced: false },
  { id: "markers", media: true, advanced: true },
  { id: "versions", media: false, advanced: true },
  { id: "field-locks", media: true, advanced: true },
  { id: "lookup", media: false, advanced: false },
] as const;

export type ItemEditorTab = (typeof ITEM_EDITOR_TABS)[number]["id"];

export function isItemEditorTab(value: string | null | undefined): value is ItemEditorTab {
  return ITEM_EDITOR_TABS.some((tab) => tab.id === value);
}

// The address of one tab for one item. With no item the tab travels in the
// query, because a path segment after /items is always an item ID.
export function itemEditorPath(
  id: string,
  tab: ItemEditorTab = "details",
  as: SubjectKind = "media",
): string {
  if (!id) return tab === "details" ? "/manage/items" : `/manage/items?tab=${tab}`;
  const base = `/manage/items/${encodeURIComponent(id)}`;
  const path = tab === "details" ? base : `${base}/${tab}`;
  return as === "entity" ? `${path}?as=entity` : path;
}
