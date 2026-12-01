// Live Library reads (ADR-0244 D2/D5, CORE-3774): a live Library's lineup with
// each Live Source's now and next Schedule Slots, and a bounded guide-window
// read. Shapes mirror internal/graph/graph_live.go. Generic over core's live
// seam: nothing here names a provider, playlist format or service.

import { graphql } from "@/lib/api";

/** One Schedule Slot, a guide row of a Live Source (graph.ScheduleSlotInfo). */
export interface ScheduleSlot {
  liveSourceID: string;
  /** RFC 3339 start and end of the airing. */
  start: string;
  end: string;
  title?: string;
  subtitle?: string;
  summary?: string;
  tags?: string[];
  artworkURL?: string;
  rating?: string;
  /**
   * The caller's certification ceiling may not see this airing: it keeps its
   * timing and rating and carries no title, text, tags or artwork.
   */
  withheld?: boolean;
}

/** One Live Source in a live Library's lineup (graph.LiveSourceInfo). */
export interface LiveSource {
  /** The Live Source's Media ID: what a tune and the media(id) read take. */
  id: string;
  libraryID: string;
  number?: string;
  title: string;
  artworkURL?: string;
  /** Visible but refused a tune by a locked certification ceiling. */
  locked?: boolean;
  now?: ScheduleSlot | null;
  next?: ScheduleSlot | null;
}

/** One bounded guide-window read (graph.LiveScheduleInfo). */
export interface LiveSchedule {
  from: string;
  to: string;
  slots: ScheduleSlot[];
  /** More slots overlap the window than the read returned: narrow it. */
  truncated: boolean;
}

const SLOT_FIELDS =
  "{ liveSourceID start end title subtitle summary tags artworkURL rating withheld }";

const LIVE_SOURCES_QUERY = `query LiveSources($libraryID: String!, $at: String) { liveSources(libraryID: $libraryID, at: $at) { id libraryID number title artworkURL locked now ${SLOT_FIELDS} next ${SLOT_FIELDS} } }`;

const LIVE_SCHEDULE_QUERY = `query LiveSchedule($libraryID: String!, $from: String!, $to: String!, $liveSourceIDs: [String!], $limit: Int) { liveSchedule(libraryID: $libraryID, from: $from, to: $to, liveSourceIDs: $liveSourceIDs, limit: $limit) { from to truncated slots ${SLOT_FIELDS} } }`;

/** An RFC 3339 instant at whole seconds, as core's live reads parse it. */
export function rfc3339(at: Date): string {
  return at.toISOString().replace(/\.\d{3}Z$/, "Z");
}

/** The guide-window read's largest page (graph liveScheduleMaxLimit). */
export const LIVE_SCHEDULE_MAX_LIMIT = 5000;

/** A live Library's lineup in display order, with now/next at `at` (default: the server's now). */
export async function fetchLiveSources(
  libraryID: string,
  options: { at?: Date; signal?: AbortSignal } = {},
): Promise<LiveSource[]> {
  const data = await graphql<{ liveSources: LiveSource[] | null }>(
    LIVE_SOURCES_QUERY,
    { libraryID, ...(options.at ? { at: rfc3339(options.at) } : {}) },
    options.signal,
    { adminUnlock: false },
  );
  return data.liveSources ?? [];
}

/** The Schedule Slots of a live Library overlapping [from, to), ordered by start. */
export async function fetchLiveSchedule(
  params: {
    libraryID: string;
    from: Date;
    to: Date;
    liveSourceIDs?: string[];
    limit?: number;
  },
  signal?: AbortSignal,
): Promise<LiveSchedule> {
  const data = await graphql<{ liveSchedule: LiveSchedule }>(
    LIVE_SCHEDULE_QUERY,
    {
      libraryID: params.libraryID,
      from: rfc3339(params.from),
      to: rfc3339(params.to),
      ...(params.liveSourceIDs ? { liveSourceIDs: params.liveSourceIDs } : {}),
      ...(params.limit ? { limit: params.limit } : {}),
    },
    signal,
    { adminUnlock: false },
  );
  return { ...data.liveSchedule, slots: data.liveSchedule.slots ?? [] };
}
