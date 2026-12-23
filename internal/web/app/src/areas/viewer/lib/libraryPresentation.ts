import type { Layout, NavigationManifest, Section } from "@/lib/graphql/types";
import type { useT } from "@/lib/i18n";
import { KARAOKE_PLUGIN_ID } from "./karaoke";
import { MAX_RENDERED_SECTIONS, SECTION_KINDS } from "./sections";

// The plugin controls presentation. A layout carries no authority to read
// from the library that supplied it.
export function libraryPresentation(
  manifest: NavigationManifest | null | undefined,
  pluginID: string | null | undefined,
  layoutID: string | undefined,
  t: ReturnType<typeof useT>,
  advertised?: Section[],
) {
  const local = layoutID ? manifest?.layouts?.find((l) => l.id === layoutID) : undefined;
  // Compatibility for peers predating layout projection. Borrow only generic
  // sections from a matching plugin, never the local library's filters.
  const template =
    pluginID && pluginID !== "home"
      ? manifest?.layouts?.find((l) => l.id === "layout-" + pluginID && !l.role)
      : undefined;
  const fallback: Section[] =
    pluginID === "music"
      ? [
          {
            id: "album",
            kind: "grid",
            title: t("assignLibraryAlbums"),
            artworkSlot: "poster",
            source: { kind: "entity-items", entityKind: "album" },
          },
          {
            id: "artist",
            kind: "shelf",
            title: {
              en: "Artists",
              fr: "Artistes",
              de: "Künstler",
              es: "Artistas",
              pt: "Artistas",
            },
            artworkSlot: "poster",
            source: { kind: "entity-items", entityKind: "artist" },
          },
        ]
      : [];

  const raw =
    local?.sections ?? (Array.isArray(advertised) ? advertised : (template?.sections ?? fallback));
  const sections = raw
    .filter(
      (s) =>
        s &&
        typeof s.id === "string" &&
        SECTION_KINDS.has(s.kind) &&
        typeof s.source?.kind === "string",
    )
    .filter(
      (s) =>
        local ||
        (!s.source.entityFilter && !s.source.fieldFilters && !s.source.value && !s.source.seed),
    )
    .slice(0, MAX_RENDERED_SECTIONS);
  const entities = sections.filter(
    (s) => s.source.kind === "entity-items" && s.source.entityKind && !s.source.fieldFilters,
  );
  const kinds = entities.flatMap((s, i) => {
    const kind = s.source.entityKind;
    if (
      !kind ||
      s.source.creditRole ||
      entities.findIndex((e) => !e.source.creditRole && e.source.entityKind === kind) !== i
    )
      return [];
    return [{ kind, label: s.title }];
  });
  const allLabel =
    sections.find(
      (s) => s.source.kind === "all-items" && !s.source.entityFilter && !s.source.fieldFilters,
    )?.title ?? (pluginID === "music" ? t("trackListLabel") : undefined);
  const layout: Layout | null = local ?? null;
  return {
    layout,
    sections,
    entities,
    kinds,
    allLabel,
    songbook: pluginID === KARAOKE_PLUGIN_ID,
    square: pluginID === "music" || pluginID === "audiobook",
    expandArtist: pluginID === "music",
  };
}
