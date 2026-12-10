import { ArrowLeft, ArrowRight, Check, Loader2, type LucideIcon, Plus, X } from "lucide-react";
import { type FormEvent, useEffect, useId, useRef, useState } from "react";
import { Link } from "react-router";
import { PathPickerField } from "@/components/beamfall/workbench";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Skeleton } from "@/components/ui/skeleton";
import { isBeamfallAppStoreHost } from "@/lib/beamfallHost";
import { createLibrary, fetchImporters, followFeed, setLiveSourceConfig } from "@/lib/graphql";
import type { PluginSummary } from "@/lib/graphql/types";
import { useDisplayLocale, useT } from "@/lib/i18n";
import {
  feedPluginIDs,
  type LibrarySetupKind,
  type LibraryTypeOption,
  librarySetupKind,
  libraryTypeDescription,
  libraryTypeOptions,
  type MissingLibraryType,
  missingLibraryTypes,
} from "@/lib/libraryTypes";
import { requestManifestRefresh } from "@/lib/manifestRefresh";
import { cn } from "@/lib/utils";
import { MutationFailure } from "./DeletedLibraries";
import {
  emptyFeedDraft,
  type FeedDraft,
  type FeedErrors,
  FeedSourceFields,
  feedFieldID,
  readFeedAddress,
  withFeed,
} from "./FeedSourceFields";
import {
  checkLiveSourceDraft,
  emptyLiveSourceDraft,
  firstLiveSourceProblem,
  type LiveSourceDraft,
  type LiveSourceErrors,
  LiveSourceFields,
  liveSourceFieldID,
} from "./LiveSourceFields";
import { CARD } from "./libraryStyles";

// Add a library (CORE-1156, CORE-4015) in two steps: what kind of media, then
// only what that kind needs. How a type is set up comes from its plugin
// (librarySetupKind): folders on the server, feeds to follow, or a provider's
// playlist and guide.
//
// A folder library is created with its folders in one createLibrary call, so
// a refused folder leaves nothing half-made. A provider library (CORE-3984) is
// created without roots and then its source is saved; a feed library is
// created with its download folder and then each feed is followed. For those
// two, a second step that fails leaves the library in place, so a second
// submit retries only that step.

interface FolderField {
  key: number;
  path: string;
}

interface TypeChoice extends LibraryTypeOption {
  kind: LibrarySetupKind;
  description: string;
}

const KIND_GROUPS: readonly {
  kinds: readonly LibrarySetupKind[];
  heading: "libraryGroupFiles" | "libraryGroupInternet";
}[] = [
  { kinds: ["folder"], heading: "libraryGroupFiles" },
  { kinds: ["feed", "provider"], heading: "libraryGroupInternet" },
];

// The setup step's lead line says what that kind of library needs.
const KIND_LEADS = {
  folder: "taskAddLibraryLead",
  feed: "addLibraryLeadFeed",
  provider: "addLibraryLeadProvider",
} as const satisfies Record<LibrarySetupKind, string>;

export function AddLibrary({
  plugins,
  pluginsState,
  onCreated,
  onCancel,
}: {
  plugins: PluginSummary[];
  pluginsState: "loading" | "failed" | "ready";
  onCreated: (library: {
    id: string;
    title: string;
    roots: string[];
    live?: boolean;
  }) => Promise<void>;
  onCancel?: () => void;
}) {
  const t = useT();
  const locale = useDisplayLocale();
  const ids = useId();
  // Which plugins follow feeds, from their importers. Until that answer comes
  // the picker waits; if it fails, every non-provider type reads folders.
  const [feedPlugins, setFeedPlugins] = useState<ReadonlySet<string> | null>(null);
  useEffect(() => {
    const controller = new AbortController();
    fetchImporters(controller.signal)
      .then((importers) => setFeedPlugins(feedPluginIDs(importers)))
      .catch(() => {
        if (!controller.signal.aborted) setFeedPlugins(new Set());
      });
    return () => controller.abort();
  }, []);

  const choices: TypeChoice[] = libraryTypeOptions(plugins, t, locale).map((option) => {
    const kind = librarySetupKind(
      plugins.find((plugin) => plugin.id === option.pluginID),
      feedPlugins ?? new Set(),
    );
    return { ...option, kind, description: libraryTypeDescription(option.key, kind, t) };
  });
  // A failed plugin list says nothing about what is installed, so it offers no
  // "Get plugin" cards either.
  const missing =
    pluginsState === "ready" ? missingLibraryTypes(plugins, t, isBeamfallAppStoreHost()) : [];

  const [step, setStep] = useState<"type" | "setup">("type");
  const [typeKey, setTypeKey] = useState("");
  const [title, setTitle] = useState("");
  const [folders, setFolders] = useState<FolderField[]>([{ key: 0, path: "" }]);
  const nextKey = useRef(1);
  const [typeError, setTypeError] = useState(false);
  const [folderError, setFolderError] = useState(false);
  const [busy, setBusy] = useState(false);
  // null: the server has not refused. Otherwise its reason, which may be empty.
  const [failure, setFailure] = useState<string | null>(null);
  const [followFailure, setFollowFailure] = useState<{ feeds: string; reason: string } | null>(
    null,
  );
  const typeGroupRef = useRef<HTMLFieldSetElement>(null);
  const [liveDraft, setLiveDraft] = useState<LiveSourceDraft>(emptyLiveSourceDraft);
  const [liveErrors, setLiveErrors] = useState<LiveSourceErrors>({});
  const [feedDraft, setFeedDraft] = useState<FeedDraft>(emptyFeedDraft);
  const [feedErrors, setFeedErrors] = useState<FeedErrors>({});
  // A provider or feed library whose second step was refused: retry only that.
  const created = useRef<{ id: string; title: string; key: string; roots: string[] } | null>(null);

  const selected = choices.find((choice) => choice.key === typeKey);
  const typesReady = pluginsState !== "loading" && feedPlugins !== null;
  const folderID = (index: number) => `${ids}-folder-${index}`;
  const nameID = `${ids}-title`;

  function focusChosenType() {
    queueMicrotask(() => {
      const group = typeGroupRef.current;
      (
        group?.querySelector<HTMLInputElement>("input[type=radio]:checked") ??
        group?.querySelector<HTMLInputElement>("input[type=radio]")
      )?.focus();
    });
  }

  function onContinue() {
    setTypeError(!selected);
    if (!selected) {
      focusChosenType();
      return;
    }
    setStep("setup");
    queueMicrotask(() => document.getElementById(nameID)?.focus());
  }

  function onBack() {
    setStep("type");
    setFailure(null);
    setFollowFailure(null);
    focusChosenType();
  }

  function setFolderPath(key: number, path: string) {
    setFolders((list) => list.map((item) => (item.key === key ? { ...item, path } : item)));
    if (path.trim()) setFolderError(false);
  }

  function addFolderField() {
    const key = nextKey.current++;
    setFolders((list) => [...list, { key, path: "" }]);
    queueMicrotask(() => document.getElementById(folderID(folders.length))?.focus());
  }

  function removeFolderField(key: number, index: number) {
    setFolders((list) => list.filter((item) => item.key !== key));
    queueMicrotask(() => document.getElementById(folderID(index - 1))?.focus());
  }

  async function onSubmit(e: FormEvent) {
    e.preventDefault();
    if (busy) return;
    if (step === "type" || !selected) {
      onContinue();
      return;
    }
    if (selected.kind === "provider") await submitLive(selected);
    else if (selected.kind === "feed") await submitFeed(selected);
    else await submitFolders(selected);
  }

  async function submitFolders(type: TypeChoice) {
    const roots = [...new Set(folders.map((item) => item.path.trim()).filter(Boolean))];
    setFolderError(roots.length === 0);
    if (roots.length === 0) {
      document.getElementById(folderID(0))?.focus();
      return;
    }
    const name = title.trim() || type.label;
    setBusy(true);
    setFailure(null);
    try {
      const library = await createLibrary(
        name,
        type.pluginID,
        type.familyScope ?? undefined,
        roots,
      );
      requestManifestRefresh();
      await onCreated({ id: library.id, title: library.title || name, roots });
    } catch (err) {
      setFailure(err instanceof Error ? err.message : "");
    } finally {
      setBusy(false);
    }
  }

  /** The library made for `type` by an earlier, partly refused submit, or a new one. */
  async function createOnce(type: TypeChoice, roots: string[]) {
    const earlier = created.current?.key === type.key ? created.current : null;
    if (earlier) return earlier;
    const name = title.trim() || type.label;
    const library = roots.length
      ? await createLibrary(name, type.pluginID, type.familyScope ?? undefined, roots)
      : await createLibrary(name, type.pluginID, type.familyScope ?? undefined);
    created.current = { id: library.id, title: library.title || name, key: type.key, roots };
    requestManifestRefresh();
    return created.current;
  }

  async function submitLive(type: TypeChoice) {
    const checked = checkLiveSourceDraft(liveDraft);
    if (checked.errors) {
      setLiveErrors(checked.errors);
      const field = firstLiveSourceProblem(checked.errors);
      if (field) document.getElementById(liveSourceFieldID(`${ids}-live`, field))?.focus();
      return;
    }
    setLiveErrors({});
    setBusy(true);
    setFailure(null);
    try {
      const library = await createOnce(type, []);
      await setLiveSourceConfig(library.id, checked.config);
      created.current = null;
      await onCreated({ id: library.id, title: library.title, roots: [], live: true });
    } catch (err) {
      setFailure(err instanceof Error ? err.message : "");
    } finally {
      setBusy(false);
    }
  }

  async function submitFeed(type: TypeChoice) {
    // An address still in the box counts, so pasting and pressing Create works.
    const pending = readFeedAddress(feedDraft.query);
    const errors: FeedErrors = {};
    if (pending === "invalid") errors.query = "feedAddressInvalid";
    const folder = feedDraft.folder.trim();
    if (!folder && !created.current) errors.folder = "feedDownloadFolderRequired";
    setFeedErrors(errors);
    const firstProblem = errors.query ? "query" : errors.folder ? "folder" : null;
    if (firstProblem) {
      document.getElementById(feedFieldID(`${ids}-feed`, firstProblem))?.focus();
      return;
    }
    const feeds = pending
      ? withFeed(feedDraft.feeds, { url: pending, title: pending })
      : feedDraft.feeds;
    if (pending) setFeedDraft((draft) => ({ ...draft, feeds, query: "" }));
    setBusy(true);
    setFailure(null);
    setFollowFailure(null);
    try {
      const library = await createOnce(type, [folder]);
      const refused: typeof feeds = [];
      let reason = "";
      for (const feed of feeds) {
        try {
          await followFeed(feed.url, { libraryID: library.id });
        } catch (err) {
          refused.push(feed);
          reason = err instanceof Error ? err.message : "";
        }
      }
      if (refused.length > 0) {
        setFeedDraft((draft) => ({ ...draft, feeds: refused, query: "" }));
        setFollowFailure({ feeds: refused.map((feed) => feed.title).join(", "), reason });
        return;
      }
      created.current = null;
      await onCreated({ id: library.id, title: library.title, roots: library.roots });
    } catch (err) {
      setFailure(err instanceof Error ? err.message : "");
    } finally {
      setBusy(false);
    }
  }

  const typeErrorID = `${ids}-type-error`;
  const nameHintID = `${ids}-name-hint`;
  const folderHintID = `${ids}-folder-hint`;
  const folderErrorID = `${ids}-folder-error`;

  return (
    <form
      onSubmit={onSubmit}
      noValidate
      aria-labelledby={`${ids}-heading`}
      aria-busy={busy || undefined}
      className={cn(CARD, "space-y-5 p-4 sm:p-5")}
    >
      <div>
        <h3 id={`${ids}-heading`} className="m-0 text-base font-semibold">
          {t("taskAddLibrary")}
        </h3>
        <p className="m-0 text-xs text-muted-foreground">
          {step === "type" ? t("addLibraryChooseType") : t(KIND_LEADS[selected?.kind ?? "folder"])}
        </p>
      </div>

      {step === "type" ? (
        <fieldset
          ref={typeGroupRef}
          aria-describedby={typeError ? typeErrorID : undefined}
          className="m-0 min-w-0 space-y-4 border-0 p-0"
          disabled={busy}
        >
          <legend className="sr-only">{t("libraryKind")}</legend>
          {!typesReady ? (
            <div className="grid gap-2 sm:grid-cols-2">
              <Skeleton className="h-[72px] w-full" />
              <Skeleton className="h-[72px] w-full" />
              <Skeleton className="h-[72px] w-full" />
              <Skeleton className="h-[72px] w-full" />
            </div>
          ) : choices.length === 0 && missing.length === 0 ? (
            <p className="m-0 text-sm text-muted-foreground">
              {pluginsState === "failed" ? t("libraryKindsFailed") : t("libraryKindsNone")}{" "}
              {pluginsState !== "failed" && (
                <Link
                  to="/console/plugins"
                  className="text-primary underline-offset-2 hover:underline"
                >
                  {t("openPlugins")}
                </Link>
              )}
            </p>
          ) : (
            KIND_GROUPS.map((group) => {
              const groupChoices = choices.filter((choice) => group.kinds.includes(choice.kind));
              const groupMissing = missing.filter((type) => group.kinds.includes(type.kind));
              if (groupChoices.length === 0 && groupMissing.length === 0) return null;
              const headingID = `${ids}-${group.heading}`;
              return (
                <div
                  key={group.heading}
                  role="group"
                  aria-labelledby={headingID}
                  className="space-y-2"
                >
                  <h4
                    id={headingID}
                    className="m-0 text-[11px] font-semibold uppercase tracking-wider text-muted-foreground"
                  >
                    {t(group.heading)}
                  </h4>
                  <div className="grid gap-2 sm:grid-cols-2">
                    {groupChoices.map((choice) => (
                      <TypeCard
                        key={choice.key}
                        groupName={`${ids}-type`}
                        idPrefix={`${ids}-type-${choice.key}`}
                        choice={choice}
                        checked={choice.key === typeKey}
                        invalid={typeError}
                        onSelect={() => {
                          setTypeKey(choice.key);
                          setTypeError(false);
                        }}
                        onConfirm={onContinue}
                      />
                    ))}
                    {groupMissing.map((type) => (
                      <MissingTypeCard key={type.key} type={type} />
                    ))}
                  </div>
                </div>
              );
            })
          )}
          {typeError && (
            <p id={typeErrorID} className="m-0 text-xs text-destructive">
              {t("libraryKindRequired")}
            </p>
          )}
        </fieldset>
      ) : (
        selected && (
          <>
            <ChosenType choice={selected} disabled={busy} onChange={onBack} />

            <div className="space-y-1.5">
              <Label htmlFor={nameID}>{t("libraryName")}</Label>
              <Input
                id={nameID}
                value={title}
                disabled={busy}
                autoComplete="off"
                placeholder={selected.label}
                aria-describedby={nameHintID}
                onChange={(e) => setTitle(e.target.value)}
                className="sm:max-w-sm"
              />
              <p id={nameHintID} className="m-0 text-xs text-muted-foreground">
                {t("libraryNameHint", { name: selected.label })}
              </p>
            </div>

            {selected.kind === "provider" ? (
              <LiveSourceFields
                idPrefix={`${ids}-live`}
                draft={liveDraft}
                errors={liveErrors}
                disabled={busy}
                onChange={(next, changed) => {
                  setLiveDraft(next);
                  if (changed !== "groups" && liveErrors[changed]) {
                    setLiveErrors(({ [changed]: _cleared, ...rest }) => rest);
                  }
                }}
              />
            ) : selected.kind === "feed" ? (
              <FeedSourceFields
                idPrefix={`${ids}-feed`}
                draft={feedDraft}
                errors={feedErrors}
                disabled={busy}
                onChange={(next, changed) => {
                  setFeedDraft(next);
                  if (changed !== "feeds" && feedErrors[changed]) {
                    setFeedErrors(({ [changed]: _cleared, ...rest }) => rest);
                  }
                }}
              />
            ) : (
              <div className="space-y-2">
                {folders.map((folder, index) => (
                  <div key={folder.key} className="flex items-end gap-2">
                    <PathPickerField
                      id={folderID(index)}
                      label={
                        folders.length > 1
                          ? t("libraryFolderNumbered", { number: index + 1 })
                          : t("libraryFolder")
                      }
                      role="libraryRoot"
                      value={folder.path}
                      placeholder="/media"
                      disabled={busy}
                      describedBy={
                        index === 0 ? cn(folderHintID, folderError && folderErrorID) : undefined
                      }
                      invalid={index === 0 && folderError}
                      onChange={(path) => setFolderPath(folder.key, path)}
                      className="min-w-0 flex-1"
                      inputClassName="min-w-0 flex-1 font-mono"
                    />
                    {index > 0 && (
                      <Button
                        type="button"
                        variant="ghost"
                        size="sm"
                        disabled={busy}
                        onClick={() => removeFolderField(folder.key, index)}
                        aria-label={t("removeFolderField", { number: index + 1 })}
                        title={t("removeFolderField", { number: index + 1 })}
                      >
                        <X aria-hidden className="size-4" />
                      </Button>
                    )}
                  </div>
                ))}
                <p id={folderHintID} className="m-0 text-xs text-muted-foreground">
                  {t("libraryFolderHint")}
                </p>
                {folderError && (
                  <p id={folderErrorID} className="m-0 text-xs text-destructive">
                    {t("libraryFolderRequired")}
                  </p>
                )}
                <Button
                  type="button"
                  variant="ghost"
                  size="sm"
                  disabled={busy}
                  onClick={addFolderField}
                >
                  <Plus className="console-nav-icon" aria-hidden />
                  {t("addAnotherFolder")}
                </Button>
              </div>
            )}
          </>
        )
      )}

      <MutationFailure
        title={
          followFailure
            ? t("feedFollowFailed", { feeds: followFailure.feeds })
            : t("couldNotCreateLibrary")
        }
        reason={followFailure ? followFailure.reason : failure}
      />

      <div className="flex flex-wrap items-center justify-end gap-2 border-t border-foreground/[0.07] pt-4">
        {step === "setup" && (
          <Button
            type="button"
            variant="ghost"
            onClick={onBack}
            disabled={busy}
            className="mr-auto"
          >
            <ArrowLeft className="console-nav-icon" aria-hidden />
            {t("back")}
          </Button>
        )}
        {onCancel && (
          <Button type="button" variant="ghost" onClick={onCancel} disabled={busy}>
            {t("cancel")}
          </Button>
        )}
        {step === "type" ? (
          <Button type="submit" disabled={!typesReady}>
            {t("setupContinue")}
            <ArrowRight className="console-nav-icon" aria-hidden />
          </Button>
        ) : (
          <Button type="submit" aria-disabled={busy || undefined}>
            {busy ? (
              <Loader2 className="console-nav-icon animate-spin" aria-hidden />
            ) : (
              <Plus className="console-nav-icon" aria-hidden />
            )}
            {busy ? t("createLibraryBusy") : t("createLibrary")}
          </Button>
        )}
      </div>
    </form>
  );
}

function TypeIcon({ icon: Icon, active }: { icon: LucideIcon; active?: boolean }) {
  return (
    <span
      className={cn(
        "flex size-10 shrink-0 items-center justify-center rounded-lg border transition-colors",
        active
          ? "border-primary/40 bg-primary/15 text-primary"
          : "border-[var(--border-subtle)] bg-[var(--bg-raised)] text-muted-foreground",
      )}
    >
      <Icon aria-hidden className="size-5" />
    </span>
  );
}

function TypeCard({
  groupName,
  idPrefix,
  choice,
  checked,
  invalid,
  onSelect,
  onConfirm,
}: {
  groupName: string;
  idPrefix: string;
  choice: TypeChoice;
  checked: boolean;
  invalid: boolean;
  onSelect: () => void;
  onConfirm: () => void;
}) {
  const labelID = `${idPrefix}-label`;
  const descriptionID = `${idPrefix}-description`;
  return (
    <label
      onDoubleClick={onConfirm}
      className={cn(
        "group relative flex cursor-pointer items-start gap-3 rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-surface)] p-3 transition-colors hover:border-foreground/20 hover:bg-[var(--bg-raised)]",
        "has-[:focus-visible]:ring-2 has-[:focus-visible]:ring-ring",
        checked &&
          "border-primary/70 bg-primary/[0.07] hover:border-primary/70 hover:bg-primary/10",
      )}
    >
      <input
        type="radio"
        name={groupName}
        value={choice.key}
        checked={checked}
        onChange={onSelect}
        aria-labelledby={labelID}
        aria-describedby={descriptionID}
        aria-invalid={invalid || undefined}
        className="sr-only"
      />
      <TypeIcon icon={choice.icon} active={checked} />
      <span className="min-w-0 flex-1 pr-5">
        <span id={labelID} className="block break-words text-sm font-medium">
          {choice.label}
        </span>
        <span
          id={descriptionID}
          className="mt-0.5 block text-xs leading-snug text-muted-foreground"
        >
          {choice.description}
        </span>
      </span>
      <span
        aria-hidden
        className={cn(
          "absolute right-3 top-3 flex size-4 items-center justify-center rounded-full border transition-colors",
          checked
            ? "border-primary bg-primary text-primary-foreground"
            : "border-foreground/25 bg-transparent",
        )}
      >
        {checked && <Check className="size-3" strokeWidth={3} />}
      </span>
    </label>
  );
}

function MissingTypeCard({ type }: { type: MissingLibraryType }) {
  const t = useT();
  return (
    <div className="flex items-start gap-3 rounded-lg border border-dashed border-[var(--border-subtle)] p-3">
      <span className="opacity-60">
        <TypeIcon icon={type.icon} />
      </span>
      <span className="min-w-0 flex-1">
        <span className="block break-words text-sm font-medium text-muted-foreground">
          {type.label}
        </span>
        <span className="mt-0.5 block text-xs leading-snug text-muted-foreground/80">
          {type.description}
        </span>
        <span className="mt-1.5 flex flex-wrap items-center gap-x-1.5 text-xs">
          <span className="text-muted-foreground">{t("libraryNotInstalled")}</span>
          <span aria-hidden className="text-muted-foreground">
            ·
          </span>
          <Link
            to="/console/plugins"
            aria-label={t("libraryGetPluginLabel", { name: type.label })}
            className="font-medium text-primary underline-offset-2 hover:underline"
          >
            {t("libraryGetPlugin")}
          </Link>
        </span>
      </span>
    </div>
  );
}

function ChosenType({
  choice,
  disabled,
  onChange,
}: {
  choice: TypeChoice;
  disabled: boolean;
  onChange: () => void;
}) {
  const t = useT();
  return (
    <div className="flex items-center gap-3 rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-raised)] p-3">
      <TypeIcon icon={choice.icon} active />
      <div className="min-w-0 flex-1">
        <p className="m-0 break-words text-sm font-medium">{choice.label}</p>
        <p className="m-0 text-xs text-muted-foreground">{choice.description}</p>
      </div>
      <Button type="button" variant="ghost" size="sm" disabled={disabled} onClick={onChange}>
        {t("libraryChangeType")}
      </Button>
    </div>
  );
}
