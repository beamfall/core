import {
  ArrowDown,
  ArrowUp,
  ImageIcon,
  Pencil,
  Play,
  Plus,
  Search,
  Trash2,
  Users,
} from "lucide-react";
import { type FormEvent, useCallback, useEffect, useId, useMemo, useRef, useState } from "react";
import { useNavigate, useParams } from "react-router";
import { AppShell } from "@/components/chrome/AppShell";
import { DetailHeroLayout, InlineAlert, PageContainer, StateView } from "@/components/layout";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Skeleton } from "@/components/ui/skeleton";
import {
  addCollectionMedia,
  type CollectionInfo,
  deleteCollection,
  fetchHouseholdProfiles,
  removeCollectionMedia,
  reorderCollectionMedia,
  searchResult,
  updateCollection,
} from "@/lib/graphql";
import type { SearchResultItem, SourceItem } from "@/lib/graphql/types";
import { useT } from "@/lib/i18n";
import { useSession, useViewerIdentity } from "@/lib/session";
import { SlideshowButton } from "../../slideshow/SlideshowButton";
import { CollectionShareSheet } from "../components/CollectionShareSheet";
import { MediaItemCard } from "../components/MediaItemCard";
import { useVirtualGrid, VIRTUAL_GRID_MIN_ITEMS } from "../components/useVirtualGrid";
import { ViewerActions } from "../components/ViewerActions";
import { artworkBucketURL, artworkSlotURL, artworkSrcSet } from "../lib/artwork";
import { repeatedTitles, showsYear } from "../lib/cardTitles";
import { fetchCollection, fetchCollectionItems, memberOrder, moveEntry } from "../lib/collections";
import { mediaPath } from "../lib/mediaAddress";
import {
  navTitleState,
  type PlayerNavState,
  playQueueOf,
  queueWindow,
  rememberFullCatalogQueue,
} from "../lib/watchQueue";
import "./media-detail.css";

// One ordered Collection's own page (/collections/:libraryId/:collectionId,
// CORE-1684): a playlist or a box set, its entries in curated order. Play all
// hands the whole order to the player as its queue, so previous/next and
// auto-advance walk the list. Whoever may edit the Collection can reorder,
// remove and add entries, pick the cover, rename it and move it to the trash,
// where Manage can restore it: its owner for a private Collection, a Manager
// Device for a household one, whose change every Profile sees (CORE-2992).
// The owner can share a private Collection with other Profiles and with
// Ambient displays; a Profile it was shared with views it read-only and sees
// who shared it (CORE-2988). A
// long Collection, such as a photo album, renders its grid windowed.
export function CollectionPage() {
  const t = useT();
  const navigate = useNavigate();
  const identity = useViewerIdentity();
  const { isManager } = useSession();
  const { libraryId = "", collectionId = "" } = useParams();
  const [collection, setCollection] = useState<CollectionInfo | null | undefined>(undefined);
  const [items, setItems] = useState<SourceItem[]>([]);
  const [failed, setFailed] = useState(false);
  const [editing, setEditing] = useState(false);
  const [saving, setSaving] = useState(false);
  const [saveFailed, setSaveFailed] = useState(false);
  const queue = useMemo(() => playQueueOf(items), [items]);
  const repeated = useMemo(() => repeatedTitles(items), [items]);
  const [sharing, setSharing] = useState(false);
  const [ownerName, setOwnerName] = useState<string | null>(null);
  const sharedWithMe = collection?.sharedWithMe === true;
  const ownsPrivate = collection?.private === true && !sharedWithMe;
  const canEdit = collection ? ownsPrivate || (collection.private !== true && isManager) : false;
  const ownerID = sharedWithMe ? collection?.ownerProfileID : undefined;
  useEffect(() => {
    if (!ownerID) return;
    let live = true;
    fetchHouseholdProfiles()
      .then((profiles) => {
        if (live) setOwnerName(profiles.find((profile) => profile.id === ownerID)?.name ?? null);
      })
      .catch(() => undefined);
    return () => {
      live = false;
    };
  }, [ownerID]);
  const gridRef = useRef<HTMLUListElement | null>(null);
  const gridWindow = useVirtualGrid({
    gridRef,
    itemCount: items.length,
    enabled: !editing && items.length > VIRTUAL_GRID_MIN_ITEMS,
    variableRows: items,
  });
  const start = gridWindow?.startIndex ?? 0;
  const end = gridWindow?.endIndex ?? items.length;

  const load = useCallback(async () => {
    setFailed(false);
    try {
      const found = await fetchCollection(libraryId, collectionId);
      setCollection(found);
      setItems(found ? await fetchCollectionItems(collectionId, undefined, found.memberCount) : []);
    } catch {
      setFailed(true);
    }
  }, [libraryId, collectionId]);

  useEffect(() => {
    setCollection(undefined);
    setItems([]);
    void load();
  }, [load]);

  // Every edit answers with the Collection's new state; the entries are read
  // again through the feed so artwork, engagement and reveal stay server-owned.
  async function save(change: () => Promise<CollectionInfo>): Promise<boolean> {
    setSaving(true);
    setSaveFailed(false);
    try {
      const next = await change();
      setCollection(next);
      setItems(await fetchCollectionItems(next.id, undefined, next.memberCount));
      return true;
    } catch {
      setSaveFailed(true);
      return false;
    } finally {
      setSaving(false);
    }
  }

  function move(id: string, delta: -1 | 1) {
    if (!collection) return;
    const order = moveEntry(
      memberOrder(collection),
      items.map((item) => item.id),
      id,
      delta,
    );
    if (!order) return;
    void save(() => reorderCollectionMedia(collection.id, order));
  }

  function remove(id: string) {
    if (!collection) return;
    void save(() => removeCollectionMedia(collection.id, [id]));
  }

  // The cover button toggles: pressing the current cover clears it.
  function cover(id: string) {
    if (!collection) return;
    const next = collection.coverMediaID === id ? "" : id;
    void save(() => updateCollection({ id: collection.id, coverMediaID: next }));
  }

  function rename(name: string): Promise<boolean> {
    if (!collection) return Promise.resolve(false);
    return save(() => updateCollection({ id: collection.id, name }));
  }

  async function trash() {
    if (!collection) return;
    setSaving(true);
    setSaveFailed(false);
    try {
      await deleteCollection(collection.id);
      navigate("/collections", { replace: true });
    } catch {
      setSaveFailed(true);
      setSaving(false);
    }
  }

  function playAll() {
    const first = queue[0];
    if (!first) return;
    const titleState = navTitleState(identity, first.title);
    const windowed = identity ? queueWindow(queue, first.id) : undefined;
    const catalogKey =
      identity && windowed ? rememberFullCatalogQueue(identity, windowed, queue) : undefined;
    const state: PlayerNavState =
      identity && windowed
        ? {
            ...titleState,
            queue: windowed,
            queueIdentity: identity,
            explicitQueue: true,
            ...(catalogKey ? { catalogKey } : {}),
          }
        : titleState;
    navigate(mediaPath("watch", first.id), { state });
  }

  const backConfig = {
    label: t("viewerCollectionsTitle"),
    onClick: () => navigate("/collections"),
  };

  const coverItem = collection?.coverMediaID
    ? (items.find((item) => item.id === collection.coverMediaID) ?? items[0])
    : items[0];
  const coverURL = coverItem
    ? artworkSlotURL(coverItem, "poster") || artworkSlotURL(coverItem, "thumb")
    : "";

  if (failed) {
    return (
      <AppShell actions={<ViewerActions />}>
        <PageContainer width="full" className="gap-3">
          <DetailHeroLayout as="header" back={backConfig} />
          <StateView
            kind="error"
            description={t("viewerCollectionsLoadFailed")}
            onRetry={() => void load()}
            retryLabel={t("jobRetryAction")}
          />
        </PageContainer>
      </AppShell>
    );
  }

  if (collection === null) {
    return (
      <AppShell actions={<ViewerActions />}>
        <PageContainer width="full" className="gap-3">
          <DetailHeroLayout as="header" back={backConfig} />
          <StateView kind="missing" description={t("viewerCollectionNotFound")} />
        </PageContainer>
      </AppShell>
    );
  }

  return (
    <AppShell actions={<ViewerActions />}>
      <PageContainer width="full" className="bf-detail">
        <DetailHeroLayout
          as="header"
          back={backConfig}
          artwork={
            coverURL ? (
              <div className="bf-poster bf-detail-poster">
                <img
                  alt=""
                  decoding="async"
                  data-loaded=""
                  src={artworkBucketURL(coverURL, "w320")}
                  srcSet={artworkSrcSet(coverURL, ["w320", "w640"])}
                  sizes="(max-width: 640px) 120px, 240px"
                />
              </div>
            ) : undefined
          }
          title={collection?.name}
          titlePlaceholder={
            collection === undefined ? (
              <Skeleton aria-hidden className="bf-shimmer h-8 w-64" />
            ) : null
          }
          meta={
            collection ? (
              <p className="m-0 text-sm text-[var(--text-secondary)]">
                {t("viewerCollectionsItemCount", { count: items.length })}
                {sharedWithMe && ownerName && (
                  <> · {t("viewerCollectionSharedBy", { name: ownerName })}</>
                )}
              </p>
            ) : undefined
          }
          actions={
            collection ? (
              <div className="bf-detail-actions">
                <Button onClick={playAll} disabled={queue.length === 0}>
                  <Play aria-hidden />
                  {t("viewerCollectionPlayAll")}
                </Button>
                {collectionId && (
                  <SlideshowButton
                    source={{ kind: "collection", collectionID: collectionId }}
                    items={items}
                  />
                )}
                {canEdit && (
                  <Button
                    variant="outline"
                    aria-pressed={editing}
                    onClick={() => setEditing((value) => !value)}
                  >
                    <Pencil aria-hidden />
                    {editing ? t("viewerCollectionDone") : t("viewerCollectionEdit")}
                  </Button>
                )}
                {ownsPrivate && (
                  <Button variant="outline" onClick={() => setSharing(true)}>
                    <Users aria-hidden />
                    {t("viewerCollectionShare")}
                  </Button>
                )}
              </div>
            ) : undefined
          }
        />
        {collection === undefined && (
          <div aria-busy="true" className="bf-grid">
            <span className="sr-only">{t("loading")}</span>
            {Array.from({ length: 6 }).map((_, i) => (
              <Skeleton key={i} aria-hidden className="bf-shimmer aspect-[2/3] w-full" />
            ))}
          </div>
        )}
        {saveFailed && <InlineAlert tone="danger">{t("viewerCollectionSaveFailed")}</InlineAlert>}
        {collection && items.length === 0 && (
          <StateView kind="empty" description={t("viewerCollectionEntriesEmpty")} />
        )}
        {collection && editing && canEdit ? (
          <>
            <CollectionSettings
              key={collection.id}
              name={collection.name}
              disabled={saving}
              onRename={rename}
              onTrash={() => void trash()}
            />
            <ol
              className="flex flex-col divide-y divide-[var(--border-hairline)] rounded-[var(--radius-surface)] border border-[var(--border-hairline)] bg-[var(--bg-surface)] p-0 list-none"
              aria-label={collection.name}
            >
              {items.map((item, index) => (
                <li key={item.id} className="flex items-center gap-2 px-3 py-2">
                  <span className="w-6 text-right text-sm tabular-nums text-[var(--text-secondary)]">
                    {index + 1}
                  </span>
                  <span className="min-w-0 flex-1 truncate" title={item.title}>
                    {item.title}
                  </span>
                  <Button
                    variant="ghost"
                    size="icon-sm"
                    aria-label={t(
                      collection.coverMediaID === item.id
                        ? "viewerCollectionIsCover"
                        : "viewerCollectionUseAsCover",
                      { title: item.title },
                    )}
                    aria-pressed={collection.coverMediaID === item.id}
                    disabled={saving}
                    onClick={() => cover(item.id)}
                  >
                    <ImageIcon aria-hidden />
                  </Button>
                  <Button
                    variant="ghost"
                    size="icon-sm"
                    aria-label={t("viewerCollectionMoveUp", { title: item.title })}
                    disabled={saving || index === 0}
                    onClick={() => move(item.id, -1)}
                  >
                    <ArrowUp aria-hidden />
                  </Button>
                  <Button
                    variant="ghost"
                    size="icon-sm"
                    aria-label={t("viewerCollectionMoveDown", { title: item.title })}
                    disabled={saving || index === items.length - 1}
                    onClick={() => move(item.id, 1)}
                  >
                    <ArrowDown aria-hidden />
                  </Button>
                  <Button
                    variant="ghost"
                    size="icon-sm"
                    aria-label={t("viewerCollectionRemove", { title: item.title })}
                    disabled={saving}
                    onClick={() => remove(item.id)}
                  >
                    <Trash2 aria-hidden />
                  </Button>
                </li>
              ))}
            </ol>
            <AddEntries
              libraryID={libraryId}
              members={collection.members.map((member) => member.mediaID)}
              disabled={saving}
              onAdd={(id) => save(() => addCollectionMedia(collection.id, [id]))}
            />
          </>
        ) : (
          items.length > 0 && (
            <ul ref={gridRef} className="bf-grid">
              {gridWindow && gridWindow.topPad > 0 && <GridSpacer height={gridWindow.topPad} />}
              {items.slice(start, end).map((item, offset) => (
                <MediaItemCard
                  key={item.id}
                  item={item}
                  posInSet={start + offset + 1}
                  setSize={items.length}
                  queue={queue}
                  explicitQueue
                  showYear={showsYear(item, repeated)}
                />
              ))}
              {gridWindow && gridWindow.bottomPad > 0 && (
                <GridSpacer height={gridWindow.bottomPad} />
              )}
            </ul>
          )
        )}
      </PageContainer>
      {sharing && collection && ownsPrivate && (
        <CollectionShareSheet
          collectionID={collection.id}
          name={collection.name}
          ownerProfileID={collection.ownerProfileID}
          onClose={() => setSharing(false)}
        />
      )}
    </AppShell>
  );
}

function GridSpacer({ height }: { height: number }) {
  return (
    <li
      aria-hidden
      role="presentation"
      className="bf-grid-spacer"
      style={{ gridColumn: "1 / -1", height: `${height}px` }}
    />
  );
}

// The Collection's own edits: its name, and a move to the trash behind a
// confirmation. The trash is recoverable from Manage, which the prompt says.
function CollectionSettings({
  name,
  disabled,
  onRename,
  onTrash,
}: {
  name: string;
  disabled: boolean;
  onRename: (name: string) => Promise<boolean>;
  onTrash: () => void;
}) {
  const t = useT();
  const nameID = useId();
  const [draft, setDraft] = useState(name);
  const [confirming, setConfirming] = useState(false);
  const trimmed = draft.trim();

  async function submit(event: FormEvent) {
    event.preventDefault();
    if (!trimmed || trimmed === name || disabled) return;
    if (await onRename(trimmed)) setDraft(trimmed);
  }

  return (
    <div className="flex flex-col gap-3 rounded-[var(--radius-surface)] border border-[var(--border-hairline)] bg-[var(--bg-surface)] p-4">
      <form
        className="flex flex-wrap items-end gap-3"
        onSubmit={submit}
        aria-label={t("viewerCollectionRename")}
      >
        <label htmlFor={nameID} className="flex min-w-48 flex-1 flex-col gap-1 text-sm">
          {t("viewerCollectionsName")}
          <Input
            id={nameID}
            value={draft}
            maxLength={200}
            onChange={(event) => setDraft(event.target.value)}
          />
        </label>
        <Button type="submit" disabled={disabled || !trimmed || trimmed === name}>
          {t("viewerCollectionRename")}
        </Button>
      </form>
      {confirming ? (
        <div role="group" aria-label={t("viewerCollectionTrash")} className="flex flex-col gap-2">
          <p className="m-0 text-sm">{t("viewerCollectionTrashConfirm", { name })}</p>
          <div className="flex flex-wrap gap-2">
            <Button variant="destructive" disabled={disabled} onClick={onTrash}>
              <Trash2 aria-hidden />
              {t("viewerCollectionTrash")}
            </Button>
            <Button variant="outline" disabled={disabled} onClick={() => setConfirming(false)}>
              {t("viewerCollectionCancel")}
            </Button>
          </div>
        </div>
      ) : (
        <Button
          variant="outline"
          className="self-start"
          disabled={disabled}
          onClick={() => setConfirming(true)}
        >
          <Trash2 aria-hidden />
          {t("viewerCollectionTrash")}
        </Button>
      )}
    </div>
  );
}

// Adds entries from a keyword search of the Collection's own Library: the
// server keeps a Collection to one Library, so other Libraries' rows are not
// offered.
function AddEntries({
  libraryID,
  members,
  disabled,
  onAdd,
}: {
  libraryID: string;
  members: readonly string[];
  disabled: boolean;
  onAdd: (id: string) => Promise<boolean>;
}) {
  const t = useT();
  const searchID = useId();
  const [term, setTerm] = useState("");
  const [results, setResults] = useState<SearchResultItem[] | null>(null);
  const [message, setMessage] = useState<{ text: string; failed: boolean } | null>(null);

  async function submit(event: FormEvent) {
    event.preventDefault();
    const query = term.trim();
    if (!query) return;
    setMessage(null);
    try {
      const response = await searchResult(query, "keyword", undefined, undefined, [libraryID]);
      setResults(response.items.filter((item) => item.kind === "media"));
    } catch {
      setResults([]);
    }
  }

  async function add(item: SearchResultItem) {
    setMessage(null);
    const added = await onAdd(item.id);
    setMessage({
      text: t(added ? "viewerCollectionAdded" : "viewerCollectionAddFailed", { title: item.title }),
      failed: !added,
    });
  }

  const offered = results?.filter((item) => !members.includes(item.id)) ?? null;

  return (
    <section
      className="flex flex-col gap-3 rounded-[var(--radius-surface)] border border-[var(--border-hairline)] bg-[var(--bg-surface)] p-4"
      aria-labelledby={`${searchID}-heading`}
    >
      <h2 id={`${searchID}-heading`} className="m-0 text-base font-semibold">
        {t("viewerCollectionAddHeading")}
      </h2>
      <form className="flex gap-2" onSubmit={submit}>
        <Input
          id={searchID}
          type="search"
          data-unsaved-until-submit
          aria-label={t("viewerCollectionAddSearch")}
          placeholder={t("viewerCollectionAddSearch")}
          value={term}
          onChange={(event) => setTerm(event.target.value)}
        />
        <Button type="submit" variant="outline" aria-label={t("viewerCollectionAddSearch")}>
          <Search aria-hidden />
        </Button>
      </form>
      {offered !== null && offered.length === 0 && (
        <p className="m-0 text-sm text-[var(--text-secondary)]" role="status">
          {t("viewerCollectionAddNoResults")}
        </p>
      )}
      {offered !== null && offered.length > 0 && (
        <ul className="flex flex-col divide-y divide-[var(--border-hairline)] rounded-[var(--radius-field)] border border-[var(--border-hairline)] bg-[var(--bg-root)] p-0 list-none">
          {offered.map((item) => (
            <li key={item.id} className="flex items-center gap-2 px-3 py-2">
              <span className="min-w-0 flex-1 truncate" title={item.title}>
                {item.title}
              </span>
              <Button
                variant="ghost"
                size="icon-sm"
                aria-label={t("viewerCollectionAddAction", { title: item.title })}
                disabled={disabled}
                onClick={() => void add(item)}
              >
                <Plus aria-hidden />
              </Button>
            </li>
          ))}
        </ul>
      )}
      {message && (
        <InlineAlert tone={message.failed ? "danger" : "info"}>{message.text}</InlineAlert>
      )}
    </section>
  );
}
