import { type ReactNode, useEffect, useMemo, useState } from "react";
import { Skeleton } from "@/components/ui/skeleton";
import { fetchSourceItems } from "@/lib/graphql";
import type { MediaRow } from "@/lib/graphql/browse";
import type { EntityInfo, SourceItem } from "@/lib/graphql/types";
import { useDisplayLocale, useT } from "@/lib/i18n";
import { useViewerIdentity } from "@/lib/session";
import { useEngagementEpoch } from "../actions/engagementSync";
import { groupSections } from "../lib/containerPage";
import { filmographyOrder } from "../lib/people";
import { roleGroups } from "../lib/relationOrder";
import {
  appearsOn,
  audioQueue,
  containerTrackRows,
  isAudioListing,
  listedTrackRows,
  TOP_TRACKS_LIMIT,
  topTracks,
} from "../lib/trackList";
import { listsPlaysAlone, playQueueOf } from "../lib/watchQueue";
import { ContainerChildren } from "./ContainerChildren";
import { EntityMasterDetailBrowse, usesMasterDetailBrowse } from "./EntityMasterDetailBrowse";
import { MediaItemCard } from "./MediaItemCard";
import { ContainerTracks, TrackList } from "./TrackList";
import type { ListingRows } from "./useListingRows";
import type { RelationProbe } from "./useRelationProbe";

// The Media an Entity page lists when its Kind has no detail Layout. The
// layout follows the generic rules in lib/trackList (CORE-1635): an audio
// "container" lists numbered tracks, grouped under a heading per stored
// sequence when it has several (discs), an audio "person" lists top tracks,
// then all its tracks when there are more (CORE-2362), and the containers it
// appears on; any other "person" lists its Media as a poster grid, newest year
// first (CORE-2406); anything else lists its children grouped by
// kind (ContainerChildren, CORE-1786). The page reads the per-Media rows
// (useListingRows) and passes them in, so its Play action and this list use
// one track order (containerTrackRows). An audio listing whose relation
// carries a sequence or roles (useRelationProbe, CORE-3014) lists instead as
// a poster grid in the server's sequence order, or grouped by role; each card
// queues only its own Media, so finishing one never starts the next.
export function EntityMediaBrowse({
  entity,
  items,
  label,
  listing,
  guardContainerID,
  probe,
  tracksSearch,
  tracksSearchActive = false,
}: {
  entity: EntityInfo | null;
  items: SourceItem[];
  /** The outermost container the spoiler guard keys on (CORE-3057). */
  guardContainerID?: string;
  /** Accessible name of the child list the non-audio layout renders. */
  label: string;
  /** The page's per-Media rows (useListingRows), shared with its Play action. */
  listing: ListingRows;
  /** The listing relation's attributes (useRelationProbe), shared with the page's Play action. */
  probe: RelationProbe;
  /** Optional inline search control placed inside the Tracks header row. */
  tracksSearch?: ReactNode;
  /** True when the container tracks view has an active search query (keeps header mounted on 0 matches). */
  tracksSearchActive?: boolean;
}) {
  const { wanted, rows } = listing;
  if (probe.pending || (wanted && rows === null)) {
    return (
      <div aria-hidden className="flex flex-col gap-2">
        <Skeleton className="bf-shimmer h-12 w-full" />
        <Skeleton className="bf-shimmer h-12 w-full" />
        <Skeleton className="bf-shimmer h-12 w-full" />
      </div>
    );
  }
  if (probe.sequenced) return <SequencedMedia items={items} label={label} />;
  if (probe.roles) return <PersonRoles items={items} roles={probe.roles} />;
  // Media that plays on its own is no track list (CORE-3147): a person lists it
  // as a filmography, anything else in the server's order, one queue per card.
  // A rolled-up list keeps its container cards (CORE-3058).
  if (listsPlaysAlone(items)) {
    if (usesMasterDetailBrowse(entity, items) && !(rows && isAudioListing(items, rows)))
      return <EntityMasterDetailBrowse entity={entity} items={items} label={label} />;
    if (entity?.archetype === "person") return <PosterGrid items={items} byYear />;
    if (items.some((item) => item.kind === "entity"))
      return <PosterGrid items={items} label={label} />;
    return <SequencedMedia items={items} label={label} />;
  }
  const tracks = containerTrackRows(entity, items, rows);
  if (tracks) return <ContainerTracks tracks={tracks} headerAction={tracksSearch} />;
  if (tracksSearch && tracksSearchActive && items.length === 0) {
    return <ContainerTracks tracks={[]} headerAction={tracksSearch} />;
  }
  if (entity && rows && entity.archetype === "person" && isAudioListing(items, rows))
    return <PersonListening entity={entity} items={items} rows={rows} />;
  if (usesMasterDetailBrowse(entity, items) && !(rows && isAudioListing(items, rows)))
    return <EntityMasterDetailBrowse entity={entity} items={items} label={label} />;
  if (entity?.archetype === "person") return <PosterGrid items={items} byYear />;
  // A rolled-up list stands its containers' Media in as container cards
  // (CORE-3058), which open their Entity page rather than play.
  if (items.some((item) => item.kind === "entity"))
    return <PosterGrid items={items} label={label} />;
  const container = entity?.archetype === "container" ? entity : null;
  return (
    <ContainerChildren
      items={items}
      label={label}
      containerID={guardContainerID}
      containerArt={
        container?.artworkSlots?.backdrop || container?.artworkSlots?.poster || undefined
      }
    />
  );
}

function SequencedMedia({ items, label }: { items: SourceItem[]; label: string }) {
  const media = items.filter((item) => item.kind === "media");
  if (media.length === 0) return null;
  return (
    <section className="bf-section flex flex-col gap-3">
      <ul className="bf-grid" aria-label={label}>
        {media.map((item, index) => (
          <MediaItemCard
            key={item.id}
            item={item}
            posInSet={index + 1}
            setSize={media.length}
            nameContainer={false}
            queue={playQueueOf([item])}
          />
        ))}
      </ul>
    </section>
  );
}

function PersonRoles({ items, roles }: { items: SourceItem[]; roles: Record<string, string[]> }) {
  const t = useT();
  const groups = useMemo(() => roleGroups(items, roles), [items, roles]);
  if (groups.length === 0) return <PosterGrid items={items} byYear />;
  return (
    <>
      {groups.map(({ role, items: groupItems }) => {
        const heading = roleHeading(t, role);
        return (
          <section key={role} className="bf-section flex flex-col gap-3">
            <h2 className="bf-section-title">
              <span>{heading}</span>
            </h2>
            <ul className="bf-grid" aria-label={heading}>
              {groupItems.map((item, index) => (
                <MediaItemCard
                  key={item.id}
                  item={item}
                  posInSet={index + 1}
                  setSize={groupItems.length}
                  nameContainer={false}
                  queue={playQueueOf([item])}
                />
              ))}
            </ul>
          </section>
        );
      })}
    </>
  );
}

function roleHeading(t: ReturnType<typeof useT>, role: string): string {
  switch (role) {
    case "":
      return t("personAppearsIn");
    case "author":
      return t("personRoleWrote");
    case "narrator":
      return t("personRoleNarrated");
    case "translator":
      return t("personRoleTranslated");
    default:
      return t("personRoleOther", { role });
  }
}

/**
 * The listed Media and container cards as a poster grid: a person's, newest
 * year first under "Appears in", or anything else's in the server's order.
 */
function PosterGrid({
  items,
  byYear = false,
  label,
}: {
  items: SourceItem[];
  byYear?: boolean;
  label?: string;
}) {
  const t = useT();
  const ordered = useMemo(() => (byYear ? filmographyOrder(items) : items), [items, byYear]);
  if (ordered.length === 0) return null;
  const heading = byYear ? t("personAppearsIn") : "";
  return (
    <section className="bf-section flex flex-col gap-3">
      {heading && (
        <h2 className="bf-section-title">
          <span>{heading}</span>
        </h2>
      )}
      <ul className="bf-grid" aria-label={heading || label}>
        {ordered.map((item, index) => (
          <MediaItemCard
            key={item.id}
            item={item}
            posInSet={index + 1}
            setSize={ordered.length}
            showYear
            nameContainer={false}
            queue={item.kind === "media" && item.playsAlone ? playQueueOf([item]) : undefined}
          />
        ))}
      </ul>
    </section>
  );
}

// The person's tracks ranked by the profile's play count. The server scopes
// the ranking to the entity, so plays are never cut by a profile-wide limit.
async function readPlayedTracks(entityID: string, signal: AbortSignal) {
  const played = await fetchSourceItems(
    {
      kind: "most-played",
      entityKind: "",
      libraryID: "",
      entityID,
      fieldFilters: null,
      entityFilter: null,
      limit: TOP_TRACKS_LIMIT,
      offset: 0,
    },
    signal,
  );
  signal.throwIfAborted();
  return played;
}

function PersonListening({
  entity,
  items,
  rows,
}: {
  entity: EntityInfo;
  items: SourceItem[];
  rows: Record<string, MediaRow>;
}) {
  const t = useT();
  const displayLocale = useDisplayLocale();
  const identity = useViewerIdentity();
  const epoch = useEngagementEpoch();
  const [ranking, setRanking] = useState<{ identity: string; items: SourceItem[] } | null>(null);

  useEffect(() => {
    if (!identity) return;
    const controller = new AbortController();
    readPlayedTracks(entity.id, controller.signal)
      .then((played) => {
        if (!controller.signal.aborted) setRanking({ identity, items: played });
      })
      .catch(() => {
        if (!controller.signal.aborted) setRanking(null);
      });
    return () => controller.abort();
  }, [identity, entity.id, epoch]);

  const { tracks: top, hasPlays } = topTracks(
    items,
    ranking?.identity === identity ? (ranking?.items ?? []) : [],
  );
  const topLabel = t(hasPlays ? "personTopTracks" : "personTracks");
  const owners = new Set([entity.title]);
  // Numbered by rank; the person's own credit is never repeated on its rows.
  const topRows = listedTrackRows(top, rows, owners);
  // Every track in server order, when the top list leaves some out.
  const all = items.filter((item) => item.kind === "media");
  const allRows = all.length > top.length ? listedTrackRows(all, rows, owners) : null;
  const elsewhere = appearsOn(entity.relatedEntities, items, rows);
  const showAppearsOnCount = (entity.relatedEntities ?? []).some(
    (group) =>
      group.archetype === "container" &&
      groupSections(group, displayLocale).some((section) => section.count !== undefined),
  );
  return (
    <>
      <section className="bf-section flex flex-col gap-3">
        <h2 className="bf-section-title">
          <span>{topLabel}</span>
        </h2>
        <TrackList rows={topRows} queue={audioQueue(top)} label={topLabel} />
      </section>
      {allRows && (
        <section className="bf-section flex flex-col gap-3">
          <h2 className="bf-section-title">
            <span>{t("personAllTracks")}</span>
          </h2>
          <TrackList rows={allRows} queue={audioQueue(all)} label={t("personAllTracks")} />
        </section>
      )}
      {elsewhere.length > 0 && (
        <section className="bf-section flex flex-col gap-3">
          <h2 className="bf-section-title">
            <span>{t("personAppearsOn")}</span>{" "}
            {showAppearsOnCount && <span className="bf-section-count">{elsewhere.length}</span>}
          </h2>
          <ul className="bf-grid" aria-label={t("personAppearsOn")}>
            {elsewhere.map((item, index) => (
              <MediaItemCard
                key={item.id}
                item={item}
                posInSet={index + 1}
                setSize={elsewhere.length}
                nameContainer={false}
              />
            ))}
          </ul>
        </section>
      )}
    </>
  );
}
