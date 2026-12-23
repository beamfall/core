import { ExternalLink } from "lucide-react";
import {
  type ReactNode,
  type RefObject,
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import {
  Link,
  Navigate,
  useHref,
  useLocation,
  useNavigate,
  useParams,
  useSearchParams,
} from "react-router";
import { EntityPicker, entityPickerKindLabel } from "@/components/beamfall/EntityPicker";
import { ManageSection, StatusBadge } from "@/components/beamfall/workbench";
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog";
import { Button } from "@/components/ui/button";
import { Label } from "@/components/ui/label";
import { Tabs } from "@/components/ui/tabs";
import { useAdvancedSettings } from "@/lib/advancedSettings";
import { fetchEntity, fetchLibraries, fetchMedia } from "@/lib/graphql";
import type { SearchResultItem } from "@/lib/graphql/types";
import { useI18n } from "@/lib/i18n";
import type { StringKey } from "@/strings";
import { ArtworkPanel } from "./ArtworkPanel";
import { DetailsPanel } from "./DetailsPanel";
import { FieldLocksPanel } from "./FieldLocksPanel";
import { LookupPanel } from "./LookupPanel";
import { MarkersPanel } from "./MarkersPanel";
import { ITEM_EDITOR_TABS, type ItemEditorTab, isItemEditorTab, itemEditorPath } from "./paths";
import type { ItemPanelProps, SubjectKind } from "./types";
import { VersionsPanel } from "./VersionsPanel";

const TAB_LABELS: Record<ItemEditorTab, StringKey> = {
  details: "itemMetadataDetailsHeading",
  artwork: "itemMetadataArtworkHeading",
  markers: "markersHeading",
  versions: "curationHeading",
  "field-locks": "fieldLocksHeading",
  lookup: "manageEntitiesTitle",
};

function appliesTo(tab: ItemEditorTab, as: SubjectKind): boolean {
  return as === "media" || !ITEM_EDITOR_TABS.some((entry) => entry.id === tab && entry.media);
}

// Edit item (CORE-5036): one page for everything that edits a single catalog
// item. The item and the tab both live in the address, so a reload or a shared
// link returns to the same place: /manage/items/<id>/<tab>. An Entity (a group
// such as a series) adds ?as=entity, because its ID alone does not say which
// kind of record it is.
export function ItemEditorPage() {
  const { mediaID = "", tab: tabParam } = useParams<{ mediaID?: string; tab?: string }>();
  const [params] = useSearchParams();
  const { hash } = useLocation();
  const as: SubjectKind = mediaID && params.get("as") === "entity" ? "entity" : "media";
  const named = mediaID ? tabParam : params.get("tab");
  const tab: ItemEditorTab = isItemEditorTab(named) ? named : "details";

  // An address that names an unknown tab, or one an Entity does not have.
  if ((mediaID && tabParam && !isItemEditorTab(tabParam)) || !appliesTo(tab, as)) {
    const next = appliesTo(tab, as) ? tab : "lookup";
    return <Navigate to={`${itemEditorPath(mediaID, next, as)}${hash}`} replace />;
  }
  return <ItemEditor key={`${as}:${mediaID}`} mediaID={mediaID} as={as} tab={tab} />;
}

// Everything below belongs to one item: picking another mounts it afresh.
function ItemEditor({
  mediaID,
  as,
  tab,
}: {
  mediaID: string;
  as: SubjectKind;
  tab: ItemEditorTab;
}) {
  const { t } = useI18n();
  const navigate = useNavigate();
  const [advanced] = useAdvancedSettings();
  const [picking, setPicking] = useState(false);
  const [pending, setPending] = useState<(() => void) | null>(null);
  const leaving = useRef(false);

  // A visited tab stays mounted while hidden, so its unsaved edits survive. A
  // tab nobody opened is never mounted, so it sends no requests.
  const visited = useRef(new Set<ItemEditorTab>());
  visited.current.add(tab);

  const dirty = useRef(new Set<ItemEditorTab>());
  const { panelKeys, refreshes, revision, onWritten } = usePanelReloads(tab, dirty.current);

  const panelProps = useMemo(() => {
    const entries = ITEM_EDITOR_TABS.map(({ id }): [ItemEditorTab, ItemPanelProps] => [
      id,
      {
        mediaID,
        onDirtyChange: (now) => {
          if (now) dirty.current.add(id);
          else dirty.current.delete(id);
        },
        onWritten: () => onWritten(id),
      },
    ]);
    return Object.fromEntries(entries) as Record<ItemEditorTab, ItemPanelProps>;
  }, [mediaID, onWritten]);

  // Leaving this item with something unsaved asks first.
  const heldBack = useCallback(
    (path: string, leave: () => void) => {
      if (leaving.current) return false;
      const base = itemEditorPath(mediaID);
      const target = path.split(/[?#]/)[0];
      const sameItem = Boolean(mediaID) && (target === base || target.startsWith(`${base}/`));
      if (sameItem || dirty.current.size === 0) return false;
      setPending(() => leave);
      return true;
    },
    [mediaID],
  );

  useLeaveGuard(dirty, heldBack);

  const onPick = (picked: string, item?: SearchResultItem) => {
    const id = picked.trim();
    if (!id) return;
    setPicking(false);
    const path = itemEditorPath(id, tab, item?.kind === "entity" ? "entity" : "media");
    if (!heldBack(path, () => navigate(path))) navigate(path);
  };

  const confirmLeave = () => {
    leaving.current = true;
    pending?.();
    leaving.current = false;
  };

  const tabs = ITEM_EDITOR_TABS.filter(
    ({ id, advanced: expert }) =>
      appliesTo(id, as) && (advanced || !expert || visited.current.has(id)),
  );

  const panel = (id: ItemEditorTab): ReactNode => {
    const props = { ...panelProps[id], refresh: refreshes[id] };
    switch (id) {
      case "details":
        return <DetailsPanel key={panelKeys[id]} {...props} />;
      case "artwork":
        return <ArtworkPanel key={panelKeys[id]} {...props} />;
      case "markers":
        return <MarkersPanel key={panelKeys[id]} {...props} />;
      case "versions":
        return <VersionsPanel key={panelKeys[id]} {...props} as={as} />;
      case "field-locks":
        return <FieldLocksPanel key={panelKeys[id]} {...props} />;
      case "lookup":
        return (
          <LookupPanel
            entityID={as === "entity" ? mediaID : ""}
            search={Boolean(mediaID) && as === "media"}
          />
        );
    }
  };

  return (
    <>
      <div className="space-y-4">
        <ManageSection>
          {mediaID && (
            <ItemHeader
              mediaID={mediaID}
              as={as}
              tab={tab}
              revision={revision}
              picking={picking}
              onTogglePicking={() => setPicking((open) => !open)}
            />
          )}
          {(!mediaID || picking) && (
            <ItemSearchField
              className={mediaID ? "mt-4" : undefined}
              focus={picking}
              onPick={onPick}
            />
          )}
        </ManageSection>

        <Tabs.Root
          value={tab}
          onValueChange={(next) => {
            if (isItemEditorTab(next)) navigate(itemEditorPath(mediaID, next, as));
          }}
        >
          <Tabs.List className="manage-tabs" aria-label={t("itemMetadataHeading")}>
            {tabs.map(({ id }) => (
              <Tabs.Tab key={id} value={id} className="manage-tab">
                {t(TAB_LABELS[id])}
              </Tabs.Tab>
            ))}
          </Tabs.List>
          {tabs.map(({ id }) => (
            <Tabs.Panel key={id} value={id} keepMounted={visited.current.has(id)} className="mt-4">
              {panel(id)}
            </Tabs.Panel>
          ))}
        </Tabs.Root>
      </div>

      <AlertDialog open={pending !== null} onOpenChange={(open) => !open && setPending(null)}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>{t("itemEditorLeaveTitle")}</AlertDialogTitle>
            <AlertDialogDescription>{t("itemEditorLeaveBody")}</AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>{t("itemEditorLeaveStay")}</AlertDialogCancel>
            <AlertDialogAction onClick={confirmLeave}>
              {t("itemEditorLeaveConfirm")}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </>
  );
}

// Every link on the page, the menu and header included, asks before it discards
// unsaved edits, and the browser asks on reload or close. The browser's Back
// button is not covered: the router offers no way to hold it.
function useLeaveGuard(
  dirty: RefObject<ReadonlySet<ItemEditorTab>>,
  heldBack: (path: string, leave: () => void) => boolean,
) {
  const navigate = useNavigate();
  const root = useHref("/").replace(/\/$/, "");
  useEffect(() => {
    const onClick = (event: MouseEvent) => {
      if (event.button !== 0 || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey)
        return;
      const link = event.target instanceof Element ? event.target.closest("a[href]") : null;
      if (!(link instanceof HTMLAnchorElement) || link.target === "_blank") return;
      if (link.hasAttribute("download")) return;
      const url = new URL(link.href);
      // The router writes its home address without the closing slash.
      const inApp = url.pathname === root || url.pathname.startsWith(`${root}/`);
      if (url.origin !== window.location.origin || !inApp) return;
      const path = (url.pathname.slice(root.length) || "/") + url.search + url.hash;
      // Replaying the click keeps what the address lacks, such as the setting a
      // search result reveals.
      const leave = () => (link.isConnected ? link.click() : navigate(path));
      if (!heldBack(path, leave)) return;
      event.preventDefault();
      // The link's own handler must not run yet: it can remove the link.
      event.stopPropagation();
    };
    const onUnload = (event: BeforeUnloadEvent) => {
      if (dirty.current.size > 0) event.preventDefault();
    };
    document.addEventListener("click", onClick, true);
    window.addEventListener("beforeunload", onUnload);
    return () => {
      document.removeEventListener("click", onClick, true);
      window.removeEventListener("beforeunload", onUnload);
    };
  }, [root, heldBack, dirty, navigate]);
}

// Tabs share server state: saving a detail locks it, and choosing artwork
// locks its slot. So a tab that loaded before another tab's write is mounted
// afresh when it is next shown. One with unsaved edits stays mounted and is
// asked to read the saved state again instead.
function usePanelReloads(tab: ItemEditorTab, dirty: ReadonlySet<ItemEditorTab>) {
  const [revision, setRevision] = useState(0);
  const [panelKeys, setPanelKeys] = useState<Partial<Record<ItemEditorTab, number>>>({});
  const [refreshes, setRefreshes] = useState<Partial<Record<ItemEditorTab, number>>>({});
  const latest = useRef(0);
  const loadedAt = useRef<Partial<Record<ItemEditorTab, number>>>({});

  const onWritten = useCallback((writer: ItemEditorTab) => {
    // A writer that was already behind another tab's write stays behind.
    const current = loadedAt.current[writer] === latest.current;
    latest.current++;
    if (current) loadedAt.current[writer] = latest.current;
    setRevision(latest.current);
  }, []);

  useEffect(() => {
    const seen = loadedAt.current[tab];
    if (seen === undefined) {
      loadedAt.current[tab] = revision;
    } else if (seen < revision && dirty.has(tab)) {
      // Still behind: it reloads in full once its edits are saved or cleared.
      setRefreshes((counts) => ({ ...counts, [tab]: revision }));
    } else if (seen < revision) {
      loadedAt.current[tab] = revision;
      setPanelKeys((keys) => ({ ...keys, [tab]: revision }));
    }
  }, [tab, revision, dirty]);

  return { panelKeys, refreshes, revision, onWritten };
}

function ItemSearchField({
  className,
  focus,
  onPick,
}: {
  className?: string;
  focus: boolean;
  onPick: (id: string, item?: SearchResultItem) => void;
}) {
  const { t } = useI18n();
  useEffect(() => {
    if (focus) document.getElementById("item-editor-item")?.focus();
  }, [focus]);
  return (
    <div className={`min-w-0 space-y-1 ${className ?? ""}`}>
      <Label htmlFor="item-editor-item">{t("itemEditorPick")}</Label>
      <EntityPicker id="item-editor-item" kind="any" value="" onChange={onPick} />
    </div>
  );
}

// Names the chosen item. A title that cannot be read falls back to the ID, so
// the tabs stay usable and each reports its own error.
function ItemHeader({
  mediaID,
  as,
  tab,
  revision,
  picking,
  onTogglePicking,
}: {
  mediaID: string;
  as: SubjectKind;
  tab: ItemEditorTab;
  // Changes after a save, which may have changed the title.
  revision: number;
  picking: boolean;
  onTogglePicking: () => void;
}) {
  const { t, locale, displayLocale } = useI18n();
  const navigate = useNavigate();
  const { hash } = useLocation();
  const [subject, setSubject] = useState<{ title: string; kind: string; libraryID?: string }>();
  const [libraries, setLibraries] = useState<Record<string, string>>({});
  const here = useRef({ tab, hash });
  here.current = { tab, hash };

  // A save (revision) can change the title, so it reads again.
  useEffect(() => {
    const controller = new AbortController();
    const { signal } = controller;
    const read = async () => {
      if (as === "media") {
        const media = await fetchMedia(mediaID, signal).catch(() => null);
        if (signal.aborted) return;
        if (media) {
          const row = { kind: "media", mediaClass: media.mediaClass } as SearchResultItem;
          setSubject({
            title: media.title,
            kind: entityPickerKindLabel(row, t, [displayLocale, locale]),
            libraryID: media.libraryID ?? undefined,
          });
          return;
        }
      }
      const entity = await fetchEntity(mediaID).catch(() => null);
      if (signal.aborted || !entity) return;
      if (as === "media") {
        // A pasted ID does not say what it names. This one names an Entity.
        const at = here.current;
        const next = appliesTo(at.tab, "entity") ? at.tab : "lookup";
        navigate(`${itemEditorPath(mediaID, next, "entity")}${at.hash}`, { replace: true });
        return;
      }
      setSubject({ title: entity.title, kind: entity.kind || t("curationKindEntity") });
    };
    void read();
    return () => controller.abort();
  }, [mediaID, as, revision, t, locale, displayLocale, navigate]);

  const libraryID = subject?.libraryID;
  useEffect(() => {
    if (!libraryID) return;
    const controller = new AbortController();
    fetchLibraries(controller.signal)
      .then((rows) => setLibraries(Object.fromEntries(rows.map((row) => [row.id, row.title]))))
      .catch(() => {});
    return () => controller.abort();
  }, [libraryID]);

  const library = libraryID ? libraries[libraryID] : undefined;
  return (
    <div className="flex flex-wrap items-center justify-between gap-3">
      <div className="flex min-w-0 flex-wrap items-center gap-2">
        <h2 className="min-w-0 break-words text-base font-semibold text-[var(--text-primary)]">
          {subject?.title || mediaID}
        </h2>
        {subject && <StatusBadge state="cyan">{subject.kind}</StatusBadge>}
        {library && <span className="text-sm text-[var(--text-muted)]">{library}</span>}
        {subject && (
          <Link
            to={`/${as === "entity" ? "entity" : "media"}/${encodeURIComponent(mediaID)}`}
            className="inline-flex items-center gap-1 text-xs text-[var(--accent-fg)] hover:underline"
          >
            <ExternalLink aria-hidden="true" className="size-3" />
            {t("entityPickerOpen")}
          </Link>
        )}
      </div>
      <Button
        type="button"
        variant="outline"
        size="sm"
        aria-expanded={picking}
        onClick={onTogglePicking}
      >
        {picking ? t("cancel") : t("curationChooseAnother")}
      </Button>
    </div>
  );
}
