import { Plus } from "lucide-react";
import { type FormEvent, useCallback, useEffect, useId, useState } from "react";
import { Link, useNavigate } from "react-router";
import { AppShell } from "@/components/chrome/AppShell";
import { InlineAlert, PageContainer, PageHeader, StateView } from "@/components/layout";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Input } from "@/components/ui/input";
import { NativeSelect } from "@/components/ui/select";
import { type CollectionInfo, createCollection, fetchHouseholdProfiles } from "@/lib/graphql";
import { useT } from "@/lib/i18n";
import { useSession } from "@/lib/session";
import { PosterGlyph } from "../components/PosterGlyph";
import { ViewerActions } from "../components/ViewerActions";
import { artworkBucketURL, artworkSrcSet } from "../lib/artwork";
import {
  COLLAGE_POSTERS,
  fetchCollectionPosters,
  fetchViewerCollections,
  type LibraryCollections,
} from "../lib/collections";
import "./collection-grid.css";

// The viewer's Collections (/collections, CORE-1684): every ordered Collection
// the session can see, each opening its own page. Any Profile can start one
// here; a new Collection is private to that Profile unless a Manager Device
// shares it with the household (CORE-2992). The caller's private Collections
// come first, then those another Profile shared with it (CORE-2988), then the
// household's, grouped by Library. Each Collection is a
// poster card (CORE-2438): a collage led by its cover, its name and its item
// count.
export function CollectionListPage() {
  const t = useT();
  const navigate = useNavigate();
  const { manifest, isManager } = useSession();
  const libraries = manifest?.libraries ?? [];
  const [groups, setGroups] = useState<LibraryCollections[] | null>(null);
  const [failed, setFailed] = useState(false);
  // Member posters by Collection id; absent until read, so cards paint first.
  const [posters, setPosters] = useState<Map<string, string[]>>(() => new Map());

  const load = useCallback(async () => {
    setFailed(false);
    try {
      setGroups(await fetchViewerCollections(libraries));
    } catch {
      setFailed(true);
    }
    // The manifest's Library list is the input; its identity changes per read.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [libraries.map((library) => library.id).join("\n")]);

  useEffect(() => {
    void load();
  }, [load]);

  const memberKey =
    groups
      ?.flatMap((group) => group.collections)
      .filter((collection) => collection.memberCount > 0)
      .map(
        (collection) =>
          `${collection.id}\t${collection.memberCount}\t${collection.coverMediaID ?? ""}`,
      )
      .join("\n") ?? "";
  useEffect(() => {
    if (!memberKey) return;
    const controller = new AbortController();
    const sources = memberKey.split("\n").map((line) => {
      const [id, count, cover] = line.split("\t");
      return { id, memberCount: Number(count), coverMediaID: cover || undefined };
    });
    fetchCollectionPosters(sources, controller.signal)
      .then((read) => {
        if (!controller.signal.aborted) setPosters(read);
      })
      // The cards keep their placeholders: the posters are decoration.
      .catch(() => undefined);
    return () => controller.abort();
  }, [memberKey]);

  const total = groups?.reduce((sum, group) => sum + group.collections.length, 0) ?? 0;
  const showLibrary = libraries.length > 1;
  const all = groups?.flatMap((group) => group.collections) ?? [];
  const mine = all.filter((collection) => isPrivate(collection) && !collection.sharedWithMe);
  const sharedWithMe = all.filter((collection) => collection.sharedWithMe === true);
  const ownerNames = useOwnerNames(sharedWithMe.length > 0);
  const household =
    groups?.map((group) => ({
      ...group,
      collections: group.collections.filter((collection) => !isPrivate(collection)),
    })) ?? [];
  const householdHeading = (title: string) =>
    showLibrary
      ? title
      : mine.length > 0 || sharedWithMe.length > 0
        ? t("viewerCollectionsHousehold")
        : "";

  return (
    <AppShell actions={<ViewerActions />}>
      <PageContainer width="medium">
        <PageHeader title={t("viewerCollectionsTitle")} subtitle={t("viewerCollectionsLead")} />
        {libraries.length > 0 && (
          <NewCollectionForm
            libraries={libraries}
            canShare={isManager}
            onCreated={(libraryID, id) =>
              navigate(`/collections/${encodeURIComponent(libraryID)}/${encodeURIComponent(id)}`)
            }
          />
        )}
        {groups === null && !failed && (
          <p className="m-0 text-sm text-[var(--text-muted)]" role="status">
            {t("loading")}
          </p>
        )}
        {failed && (
          <StateView
            kind="error"
            title={t("viewerCollectionsLoadFailed")}
            onRetry={() => void load()}
            retryLabel={t("jobRetryAction")}
          />
        )}
        {groups !== null && total === 0 && (
          <StateView kind="empty" description={t("viewerCollectionsEmpty")} />
        )}
        {mine.length > 0 && (
          <section
            className="flex flex-col gap-4 rounded-[var(--radius-surface)] border border-[var(--border-hairline)] bg-[var(--bg-surface)] px-[22px] py-5"
            aria-label={t("viewerCollectionsMine")}
          >
            <h2 className="m-0 text-[17px] font-semibold leading-6 text-[var(--text-primary)]">
              {t("viewerCollectionsMine")}
            </h2>
            <CollectionCards collections={mine} posters={posters} />
          </section>
        )}
        {sharedWithMe.length > 0 && (
          <section
            className="flex flex-col gap-4 rounded-[var(--radius-surface)] border border-[var(--border-hairline)] bg-[var(--bg-surface)] px-[22px] py-5"
            aria-label={t("viewerCollectionsSharedWithMe")}
          >
            <h2 className="m-0 text-[17px] font-semibold leading-6 text-[var(--text-primary)]">
              {t("viewerCollectionsSharedWithMe")}
            </h2>
            <CollectionCards
              collections={sharedWithMe}
              posters={posters}
              caption={(collection) => {
                const name = ownerNames.get(collection.ownerProfileID ?? "");
                return name ? t("viewerCollectionSharedBy", { name }) : undefined;
              }}
            />
          </section>
        )}
        {household
          .filter((group) => group.collections.length > 0)
          .map((group) => {
            const heading = householdHeading(group.library.title);
            return (
              <section
                key={group.library.id}
                className="flex flex-col gap-4 rounded-[var(--radius-surface)] border border-[var(--border-hairline)] bg-[var(--bg-surface)] px-[22px] py-5"
                aria-label={heading || t("viewerCollectionsTitle")}
              >
                {heading && (
                  <h2 className="m-0 text-[17px] font-semibold leading-6 text-[var(--text-primary)]">
                    {heading}
                  </h2>
                )}
                <CollectionCards collections={group.collections} posters={posters} />
              </section>
            );
          })}
      </PageContainer>
    </AppShell>
  );
}

function isPrivate(collection: CollectionInfo): boolean {
  return collection.private === true;
}

// Profile names by id, read once when something is shared with the viewer;
// a card without its owner's name still shows, so a failed read is quiet.
function useOwnerNames(wanted: boolean): ReadonlyMap<string, string> {
  const [names, setNames] = useState<ReadonlyMap<string, string>>(() => new Map());
  useEffect(() => {
    if (!wanted) return;
    let live = true;
    fetchHouseholdProfiles()
      .then((profiles) => {
        if (live) setNames(new Map(profiles.map((profile) => [profile.id, profile.name])));
      })
      .catch(() => undefined);
    return () => {
      live = false;
    };
  }, [wanted]);
  return names;
}

function CollectionCards({
  collections,
  posters,
  caption,
}: {
  collections: readonly CollectionInfo[];
  posters: ReadonlyMap<string, string[]>;
  caption?: (collection: CollectionInfo) => string | undefined;
}) {
  const t = useT();
  return (
    <ul className="bf-collection-grid">
      {collections.map((collection) => (
        <li key={collection.id} className="bf-collection-card">
          <Link
            className="bf-collection-link"
            to={`/collections/${encodeURIComponent(collection.libraryID)}/${encodeURIComponent(collection.id)}`}
          >
            <CollectionCollage urls={posters.get(collection.id) ?? []} />
            <span className="bf-collection-name" title={collection.name}>
              {collection.name}
            </span>
          </Link>
          <span className="bf-collection-count">
            {caption?.(collection) ??
              t("viewerCollectionsItemCount", { count: collection.memberCount })}
          </span>
        </li>
      ))}
    </ul>
  );
}

// The card's artwork: one poster fills the frame, more tile it two by two; a
// Collection with no member posters shows the placeholder glyph. Decorative:
// the link's name is the Collection's name.
function CollectionCollage({ urls }: { urls: readonly string[] }) {
  const tiles = urls.slice(0, COLLAGE_POSTERS);
  return (
    <span className="bf-poster bf-collection-collage" data-tiles={tiles.length} aria-hidden>
      {tiles.length === 0 ? (
        <PosterGlyph />
      ) : (
        tiles.map((url, index) => <CollageTile key={`${url}-${index}`} url={url} />)
      )}
    </span>
  );
}

function CollageTile({ url }: { url: string }) {
  const [failed, setFailed] = useState(false);
  if (failed) return <span className="bf-collection-tile" />;
  return (
    <img
      className="bf-collection-tile"
      alt=""
      loading="lazy"
      decoding="async"
      src={artworkBucketURL(url, "w320")}
      srcSet={artworkSrcSet(url, ["w320", "w640"])}
      sizes="200px"
      onError={() => setFailed(true)}
    />
  );
}

// A new Collection is private to the calling Profile; only a Manager Device
// may share one with the household instead (CORE-2992).
function NewCollectionForm({
  libraries,
  canShare,
  onCreated,
}: {
  libraries: readonly { id: string; title: string }[];
  canShare: boolean;
  onCreated: (libraryID: string, collectionID: string) => void;
}) {
  const t = useT();
  const nameID = useId();
  const libraryID = useId();
  const shareID = useId();
  const [name, setName] = useState("");
  const [shared, setShared] = useState(false);
  const [library, setLibrary] = useState(libraries[0]?.id ?? "");
  const [busy, setBusy] = useState(false);
  const [failed, setFailed] = useState(false);
  const target = libraries.some((entry) => entry.id === library) ? library : libraries[0]?.id;

  async function submit(event: FormEvent) {
    event.preventDefault();
    const trimmed = name.trim();
    if (!trimmed || !target || busy) return;
    setBusy(true);
    setFailed(false);
    try {
      const created = await createCollection({
        libraryID: target,
        name: trimmed,
        private: !(canShare && shared),
      });
      onCreated(target, created.id);
    } catch {
      setFailed(true);
      setBusy(false);
    }
  }

  return (
    <form
      className="flex flex-col gap-4 rounded-[var(--radius-surface)] border border-[var(--border-hairline)] bg-[var(--bg-surface)] px-[22px] py-5"
      onSubmit={submit}
      aria-label={t("viewerCollectionsNew")}
    >
      <h2 className="m-0 text-[17px] font-semibold leading-6 text-[var(--text-primary)]">
        {t("viewerCollectionsNew")}
      </h2>
      <div className="flex flex-wrap items-end gap-3">
        <label htmlFor={nameID} className="flex min-w-48 flex-1 flex-col gap-1 text-sm">
          {t("viewerCollectionsName")}
          <Input
            id={nameID}
            value={name}
            maxLength={200}
            onChange={(event) => setName(event.target.value)}
          />
        </label>
        {libraries.length > 1 && (
          <label htmlFor={libraryID} className="flex flex-col gap-1 text-sm">
            {t("viewerCollectionsLibrary")}
            <NativeSelect
              id={libraryID}
              size="default"
              value={target ?? ""}
              onValueChange={setLibrary}
            >
              {libraries.map((entry) => (
                <option key={entry.id} value={entry.id}>
                  {entry.title}
                </option>
              ))}
            </NativeSelect>
          </label>
        )}
        <Button type="submit" disabled={busy || !name.trim()}>
          <Plus aria-hidden />
          {t("viewerCollectionsCreate")}
        </Button>
      </div>
      {canShare && (
        <label htmlFor={shareID} className="flex items-center gap-2 text-sm">
          <Checkbox
            id={shareID}
            checked={shared}
            onCheckedChange={(value) => setShared(value === true)}
          />
          {t("viewerCollectionsShareHousehold")}
        </label>
      )}
      {!(canShare && shared) && (
        <p className="m-0 text-sm text-[var(--text-muted)]">{t("viewerCollectionsPrivateHint")}</p>
      )}
      {failed && <InlineAlert tone="danger">{t("viewerCollectionsCreateFailed")}</InlineAlert>}
    </form>
  );
}
