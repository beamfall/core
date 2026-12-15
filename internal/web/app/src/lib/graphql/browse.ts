// Listening browse reads (CORE-1635): the per-Media row a track list draws
// (title, runtime, class, credits and, for a container's listing, the scan's
// ordinal positions). Domain-neutral: the server reports the Media class and
// each credit's archetype, and the positions are core's own generic fields;
// nothing here names a domain or a plugin field.

import { graphql } from "@/lib/api";
import type { GenericMediaInfo, SourceItemContainer } from "./types";

const MEDIA_ROW_FIELDS =
  "id title durationSeconds mediaClass credits { entityID title kind archetype relation attributes artworkSlots }";
const MEDIA_ROW_QUERY = `query MediaRow($id: String!) { media(id: $id) { ${MEDIA_ROW_FIELDS} } }`;
// The same row plus the Media's stored fields, read for core's scan positions.
const MEDIA_TRACK_ROW_QUERY = `query MediaTrackRow($id: String!) { media(id: $id) { ${MEDIA_ROW_FIELDS} } mediaFields(mediaID: $id) { name value } }`;

/** Core's scan writes a Media item's parsed ordinals as these stored fields (sdk ParsedMedia). */
export const SEQUENCE_FIELD = "sequence";
export const INDEX_FIELD = "index";

/**
 * A Media row, plus, when read with positions, the generic ordinals core's
 * scan stored for it: `sequence` (the outer ordinal) and `index` (the inner
 * one). Each is absent when the scan stored none.
 */
export interface MediaRow extends GenericMediaInfo {
  sequence?: number;
  index?: number;
  /**
   * Set only on a row built from its listing item instead of a media(id) read
   * (CORE-2922): the credited people's names the server put on the item, and
   * the container holding it. Such a row carries no `credits`.
   */
  byline?: readonly string[];
  container?: SourceItemContainer;
}

type StoredField = { name: string; value: string };

function positiveNumber(value: string | undefined): number | undefined {
  const number = Number(value);
  return value && Number.isFinite(number) && number > 0 ? number : undefined;
}

function buildMediaRow(
  media: GenericMediaInfo | null | undefined,
  positions: boolean,
  mediaFields?: readonly StoredField[] | null,
): MediaRow | null {
  if (!media) return null;
  if (!positions) return media;
  const row: MediaRow = { ...media };
  const fields = mediaFields ?? [];
  const sequence = positiveNumber(fields.find((field) => field.name === SEQUENCE_FIELD)?.value);
  const index = positiveNumber(fields.find((field) => field.name === INDEX_FIELD)?.value);
  if (sequence !== undefined) row.sequence = sequence;
  if (index !== undefined) row.index = index;
  return row;
}

/** One Media item's row fields; null when the item is missing or not visible. */
export async function fetchMediaRow(
  id: string,
  signal?: AbortSignal,
  options: { positions?: boolean } = {},
): Promise<MediaRow | null> {
  if (!options.positions) {
    const data = await graphql<{ media: GenericMediaInfo | null }>(MEDIA_ROW_QUERY, { id }, signal);
    return buildMediaRow(data.media, false);
  }
  const data = await graphql<{
    media: GenericMediaInfo | null;
    mediaFields: StoredField[] | null;
  }>(MEDIA_TRACK_ROW_QUERY, { id }, signal);
  return buildMediaRow(data.media, true, data.mediaFields);
}

const ROW_CONCURRENCY = 4;
const ROW_BATCH = 20;

async function fetchMediaRowChunk(
  chunk: readonly string[],
  signal: AbortSignal | undefined,
  positions: boolean,
): Promise<Record<string, MediaRow>> {
  const decls = chunk.map((_, i) => `$id${i}: String!`).join(", ");
  const fields = chunk
    .map((_, i) =>
      positions
        ? `m${i}: media(id: $id${i}) { ${MEDIA_ROW_FIELDS} } f${i}: mediaFields(mediaID: $id${i}) { name value }`
        : `m${i}: media(id: $id${i}) { ${MEDIA_ROW_FIELDS} }`,
    )
    .join(" ");
  const vars = Object.fromEntries(chunk.map((id, i) => [`id${i}`, id]));
  const opName = positions ? "MediaTrackRows" : "MediaRows";
  const data = await graphql<Record<string, GenericMediaInfo | StoredField[] | null | undefined>>(
    `query ${opName}(${decls}) { ${fields} }`,
    vars,
    signal,
  );
  const rows: Record<string, MediaRow> = {};
  for (let i = 0; i < chunk.length; i++) {
    const media = data[`m${i}`] as GenericMediaInfo | null | undefined;
    const mediaFields = positions ? (data[`f${i}`] as StoredField[] | null | undefined) : undefined;
    const row = buildMediaRow(media, positions, mediaFields);
    if (row) rows[chunk[i]] = row;
  }
  return rows;
}

async function fetchMediaRowsPerID(
  ids: readonly string[],
  signal: AbortSignal | undefined,
  options: { positions?: boolean },
): Promise<Record<string, MediaRow>> {
  const rows: Record<string, MediaRow> = {};
  let next = 0;
  async function worker() {
    while (next < ids.length) {
      if (signal?.aborted) {
        throw signal.reason ?? new DOMException("The operation was aborted.", "AbortError");
      }
      const id = ids[next++];
      try {
        const row = await fetchMediaRow(id, signal, options);
        if (row) rows[id] = row;
      } catch (err) {
        if (signal?.aborted) throw err;
      }
    }
  }
  await Promise.all(Array.from({ length: Math.min(ROW_CONCURRENCY, ids.length) }, worker));
  return rows;
}

/**
 * Rows for many Media items, keyed by id, fetched in batched aliased GraphQL
 * operations (CORE-3087). An item whose read fails is simply absent (a failed
 * batch falls back to per-id reads so one bad id loses only itself); an abort
 * rejects the whole call.
 */
export async function fetchMediaRows(
  ids: readonly string[],
  signal?: AbortSignal,
  options: { positions?: boolean } = {},
): Promise<Record<string, MediaRow>> {
  const unique = [...new Set(ids)];
  if (unique.length === 0) return {};
  const chunks: string[][] = [];
  for (let start = 0; start < unique.length; start += ROW_BATCH) {
    chunks.push(unique.slice(start, start + ROW_BATCH));
  }
  const positions = Boolean(options.positions);
  const rows: Record<string, MediaRow> = {};
  let next = 0;
  async function worker() {
    while (next < chunks.length) {
      if (signal?.aborted) {
        throw signal.reason ?? new DOMException("The operation was aborted.", "AbortError");
      }
      const chunk = chunks[next++];
      try {
        Object.assign(rows, await fetchMediaRowChunk(chunk, signal, positions));
      } catch (err) {
        if (signal?.aborted) throw err;
        Object.assign(rows, await fetchMediaRowsPerID(chunk, signal, options));
      }
    }
  }
  await Promise.all(Array.from({ length: Math.min(ROW_CONCURRENCY, chunks.length) }, worker));
  return rows;
}
