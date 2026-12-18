import {
  ArrowLeft,
  ArrowRight,
  Blocks,
  Check,
  Loader2,
  type LucideIcon,
  Plus,
  RotateCw,
  X,
} from "lucide-react";
import { type FormEvent, useEffect, useId, useLayoutEffect, useRef, useState } from "react";
import { Link } from "react-router";
import { PathPickerField } from "@/components/beamfall/workbench";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Skeleton } from "@/components/ui/skeleton";
import { displayString } from "@/lib/display";
import {
  createTypedLibrary,
  fetchLibraryTypes,
  followFeed,
  librarySetupRefusals,
} from "@/lib/graphql";
import type { CreatedLibraryInfo, LibrarySetupRefusal, LibraryTypeInfo } from "@/lib/graphql/types";
import { useDisplayLocale, useT } from "@/lib/i18n";
import { libraryIcon } from "@/lib/libraryIcons";
import {
  checkSetupDraft,
  commitPendingItems,
  FOLDERS_FIELD,
  fieldVisible,
  initialSetupDraft,
  problemsFromRefusals,
  type SetupDraft,
  type SetupProblems,
  setupFields,
  setupValues,
  withoutSecrets,
} from "@/lib/librarySetup";
import { isRemoteType } from "@/lib/libraryTypes";
import { requestManifestRefresh } from "@/lib/manifestRefresh";
import { cn } from "@/lib/utils";
import type { StringKey } from "@/strings";
import { getAdminEpochSignal } from "../adminEpoch";
import { type AsyncState, useAsync } from "../useAsync";
import { MutationFailure } from "./DeletedLibraries";
import { LibrarySetupFields, refusalMessageKey, setupFieldID } from "./LibrarySetupFields";
import { CARD } from "./libraryStyles";

// Add a library (CORE-1156, CORE-4015, CORE-4028) in two steps: what kind of
// media, then only what that kind needs. Both steps are read from the server's
// library types (ADR-0248): each type's name, description, icon and group, and
// its declared setup form. This host keeps only the lead line per setup kind.
//
// The Library and its setup values go in one createLibrary call, so input the
// server refuses leaves nothing made. Values a new Library kept but could not
// apply (a feed that could not be followed) come back with it; they can be
// retried against that Library, which is never made a second time.

interface FolderField {
  key: number;
  path: string;
}

interface TypeChoice {
  key: string;
  info: LibraryTypeInfo;
  label: string;
  description: string;
  icon: LucideIcon;
}

/** A Library that was made, with the setup values it could not apply. */
interface PartialSetup {
  choice: TypeChoice;
  library: CreatedLibraryInfo;
  draft: SetupDraft;
  refused: LibrarySetupRefusal[];
}

const GROUPS: readonly {
  local: boolean;
  heading: "libraryGroupFiles" | "libraryGroupInternet";
}[] = [
  { local: true, heading: "libraryGroupFiles" },
  { local: false, heading: "libraryGroupInternet" },
];

// The setup step's lead line says what that kind of library needs.
const KIND_LEADS: Record<string, StringKey> = {
  folder: "taskAddLibraryLead",
  feed: "addLibraryLeadFeed",
  provider: "addLibraryLeadProvider",
};

function typeChoices(types: readonly LibraryTypeInfo[], locale: string): TypeChoice[] {
  return types.map((info) => ({
    key: `${info.pluginID}/${info.id}`,
    info,
    label: displayString(info.displayName, locale) || info.id,
    description: displayString(info.description, locale),
    icon: libraryIcon(info.icon ?? "") ?? Blocks,
  }));
}

interface AddLibraryProps {
  onCreated: (
    library: {
      id: string;
      title: string;
      roots: string[];
      live?: boolean;
    },
    stillOpen: boolean,
  ) => Promise<void>;
  onCancel?: () => void;
}

export function AddLibrary(props: AddLibraryProps) {
  const types = useAsync(fetchLibraryTypes);
  return <LibrarySetup {...props} types={types} />;
}

export function LibrarySetup({
  onCreated,
  onCancel,
  types,
  group,
}: AddLibraryProps & {
  types: AsyncState<LibraryTypeInfo[]>;
  group?: "local" | "remote";
}) {
  const t = useT();
  const locale = useDisplayLocale();
  const ids = useId();
  // Back can restore a history key while mounting a different setup form.
  // Only the form that started a save can ask its parent to dismiss it.
  const mounted = useRef(false);
  useLayoutEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
    };
  }, []);
  const choices = typeChoices(
    (types.data ?? []).filter((type) => !group || isRemoteType(type) === (group === "remote")),
    locale,
  );

  const [step, setStep] = useState<"type" | "setup">("type");
  const [typeKey, setTypeKey] = useState("");
  const [title, setTitle] = useState("");
  const [folders, setFolders] = useState<FolderField[]>([{ key: 0, path: "" }]);
  const nextKey = useRef(1);
  const [typeError, setTypeError] = useState(false);
  const [folderError, setFolderError] = useState<string | null>(null);
  const [draft, setDraft] = useState<SetupDraft>({});
  const [problems, setProblems] = useState<SetupProblems>({});
  const [busy, setBusy] = useState(false);
  // null: the server has not refused. Otherwise its reason, which may be empty.
  const [failure, setFailure] = useState<string | null>(null);
  const [partial, setPartial] = useState<PartialSetup | null>(null);
  const typeGroupRef = useRef<HTMLFieldSetElement>(null);

  const selected = choices.find((choice) => choice.key === typeKey);
  const setup = selected?.info.setup;
  const fields = setup ? setupFields(setup) : [];
  const minFolders = setup?.folders.min ?? 0;
  const maxFolders = setup?.folders.max ?? 0;
  const noFolders = minFolders === 0 && maxFolders === 0;
  const typesReady = !types.loading || types.data !== null;
  const canContinue = typesReady && !types.failed && choices.length > 0;
  const folderID = (index: number) => `${ids}-folder-${index}`;
  const nameID = `${ids}-title`;
  const fieldPrefix = `${ids}-setup`;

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
    if (!canContinue) return;
    setTypeError(!selected);
    if (!selected) {
      focusChosenType();
      return;
    }
    setDraft(initialSetupDraft(selected.info.setup));
    setProblems({});
    setFolderError(null);
    setFolders([{ key: 0, path: "" }]);
    setStep("setup");
    queueMicrotask(() => document.getElementById(nameID)?.focus());
  }

  function onBack() {
    setStep("type");
    setFailure(null);
    focusChosenType();
  }

  function setFolderPath(key: number, path: string) {
    setFolders((list) => list.map((item) => (item.key === key ? { ...item, path } : item)));
    if (path.trim()) setFolderError(null);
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

  // Focus waits for the render that shows the problems and re-enables the
  // form: a refused create answers while every field is still disabled.
  const pendingFocus = useRef<(() => void) | null>(null);
  useEffect(() => {
    if (busy || !pendingFocus.current) return;
    const focus = pendingFocus.current;
    pendingFocus.current = null;
    focus();
  });

  /** Focuses the first field with a problem, in the order the form shows them. */
  function focusFirstProblem(found: SetupProblems, folderProblem: boolean) {
    pendingFocus.current = () => {
      if (folderProblem) {
        document.getElementById(folderID(0))?.focus();
        return;
      }
      for (const field of fields) {
        const first = found[field.name]?.[0];
        if (!first) continue;
        const target =
          document.getElementById(setupFieldID(fieldPrefix, field.name, first.index)) ??
          document.getElementById(setupFieldID(fieldPrefix, field.name));
        // A full list's box is disabled and takes no focus: its fieldset does.
        if (target instanceof HTMLInputElement && target.disabled) {
          target.closest("fieldset")?.focus();
        } else {
          target?.focus();
        }
        return;
      }
    };
  }

  async function onSubmit(e: FormEvent) {
    e.preventDefault();
    if (busy || partial) return;
    if (step === "type" || !selected) {
      onContinue();
      return;
    }
    await submit(selected);
  }

  async function submit(choice: TypeChoice) {
    // An admin identity change aborts this signal; nothing more is sent after it.
    const epoch = getAdminEpochSignal();
    if (epoch?.aborted) return;
    const typeSetup = choice.info.setup;
    const roots = noFolders
      ? []
      : [...new Set(folders.map((item) => item.path.trim()).filter(Boolean))];
    const folderProblem =
      roots.length < typeSetup.folders.min
        ? "required"
        : typeSetup.folders.max > 0 && roots.length > typeSetup.folders.max
          ? "too-many"
          : null;
    const committed = commitPendingItems(typeSetup, draft);
    const found: SetupProblems = { ...checkSetupDraft(typeSetup, committed.draft) };
    for (const [name, list] of Object.entries(committed.problems)) found[name] = list;
    setDraft(committed.draft);
    setProblems(found);
    setFolderError(folderProblem);
    if (folderProblem || Object.keys(found).length > 0) {
      focusFirstProblem(found, Boolean(folderProblem));
      return;
    }

    const name = title.trim() || choice.label;
    const values = setupValues(typeSetup, committed.draft);
    // Secret values go in this one request and are not kept for another.
    const kept = withoutSecrets(typeSetup, committed.draft);
    setDraft(kept);
    setBusy(true);
    setFailure(null);
    try {
      const library = await createTypedLibrary(
        {
          title: name,
          pluginID: choice.info.pluginID,
          libraryType: choice.info.id,
          familyScope: choice.info.familyScope,
          roots,
          setup: values,
        },
        epoch,
      );
      if (epoch?.aborted) return;
      requestManifestRefresh();
      const refused = library.setupRefused ?? [];
      if (refused.length > 0) {
        setPartial({ choice, library, draft: kept, refused });
        return;
      }
      await finish(choice, library, roots);
    } catch (err) {
      if (epoch?.aborted) return;
      const refusals = librarySetupRefusals(err);
      if (!refusals) {
        setFailure(err instanceof Error ? err.message : "");
        return;
      }
      showRefusals(refusals, err instanceof Error ? err.message : "", committed.draft);
    } finally {
      setBusy(false);
    }
  }

  function showRefusals(refusals: LibrarySetupRefusal[], message: string, sent: SetupDraft) {
    // Only fields the form shows can hold a refusal; the rest go to the failure line.
    const known = new Set(
      fields.filter((field) => fieldVisible(field, fields, sent)).map((field) => field.name),
    );
    const onFields = refusals.filter((refusal) => known.has(refusal.field));
    const onFolders = refusals.find((refusal) => refusal.field === FOLDERS_FIELD);
    const found = problemsFromRefusals(onFields);
    setProblems(found);
    setFolderError(onFolders ? (onFolders.code === "folders-max" ? "too-many" : "required") : null);
    // A refusal on no field this form shows has nowhere else to go.
    if (onFields.length + (onFolders ? 1 : 0) < refusals.length) setFailure(message);
    focusFirstProblem(found, Boolean(onFolders));
  }

  async function finish(choice: TypeChoice, library: CreatedLibraryInfo, roots: string[]) {
    await onCreated(
      {
        id: library.id,
        title: library.title || title.trim() || choice.label,
        roots: library.roots ?? roots,
        live: choice.info.setup.kind === "provider" || undefined,
      },
      mounted.current,
    );
  }

  const retryable = (state: PartialSetup) =>
    state.choice.info.setup.kind === "feed"
      ? state.refused.filter((refusal) => {
          const field = setupFields(state.choice.info.setup).find((f) => f.name === refusal.field);
          return field?.type === "url-list" && refusal.index >= 0;
        })
      : [];

  /** Follows the refused addresses again, on the Library already made. */
  async function retryFailed(state: PartialSetup) {
    const epoch = getAdminEpochSignal();
    if (epoch?.aborted) return;
    const attempts = retryable(state);
    const stillRefused = state.refused.filter((refusal) => !attempts.includes(refusal));
    setBusy(true);
    try {
      for (const refusal of attempts) {
        if (epoch?.aborted) return;
        const address = state.draft[refusal.field]?.items[refusal.index]?.value;
        if (!address) continue;
        try {
          await followFeed(address, { libraryID: state.library.id });
        } catch {
          stillRefused.push(refusal);
        }
      }
      if (epoch?.aborted) return;
      if (stillRefused.length === 0) {
        setPartial(null);
        await finish(state.choice, state.library, state.library.roots ?? []);
        return;
      }
      setPartial({ ...state, refused: stillRefused });
    } finally {
      setBusy(false);
    }
  }

  const typeErrorID = `${ids}-type-error`;
  const nameHintID = `${ids}-name-hint`;
  const folderHintID = `${ids}-folder-hint`;
  const folderErrorID = `${ids}-folder-error`;
  const folderLabel = displayString(setup?.folderLabel, locale);
  const folderHelp =
    displayString(setup?.folderHelp, locale) ||
    (minFolders === 0
      ? setup?.kind === "feed"
        ? t("libraryFolderOptionalFeed")
        : t("libraryFolderOptional")
      : t("libraryFolderHint"));
  const canAddFolder = maxFolders === 0 || folders.length < maxFolders;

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
          {t(group === "remote" ? "addLibrarySource" : "taskAddLibrary")}
        </h3>
        <p className="m-0 text-xs text-muted-foreground">
          {step === "type"
            ? t("addLibraryChooseType")
            : t(KIND_LEADS[setup?.kind ?? ""] ?? "taskAddLibraryLead")}
        </p>
      </div>

      {partial ? (
        <PartialResult
          state={partial}
          fieldPrefix={fieldPrefix}
          busy={busy}
          canRetry={retryable(partial).length > 0}
          onRetry={() => void retryFailed(partial)}
        />
      ) : step === "type" ? (
        <fieldset
          ref={typeGroupRef}
          aria-describedby={typeError ? typeErrorID : undefined}
          className="m-0 min-w-0 space-y-4 border-0 p-0"
          disabled={busy}
        >
          <legend className="sr-only">{t("libraryKind")}</legend>
          {!typesReady ? (
            <div className="grid gap-2 sm:grid-cols-2" data-testid="library-types-loading">
              <Skeleton className="h-[72px] w-full" />
              <Skeleton className="h-[72px] w-full" />
              <Skeleton className="h-[72px] w-full" />
              <Skeleton className="h-[72px] w-full" />
            </div>
          ) : types.failed ? (
            <div role="alert" className="flex flex-wrap items-center gap-2">
              <p className="m-0 text-sm text-muted-foreground">{t("libraryTypesFailed")}</p>
              <Button
                type="button"
                variant="secondary"
                size="sm"
                disabled={types.loading}
                onClick={() => void types.refresh()}
              >
                <RotateCw
                  className={cn("console-nav-icon", types.loading && "animate-spin")}
                  aria-hidden
                />
                {t("tryAgain")}
              </Button>
            </div>
          ) : choices.length === 0 ? (
            <p className="m-0 text-sm text-muted-foreground">
              {t("libraryKindsNone")}{" "}
              <Link
                to="/console/plugins"
                className="text-primary underline-offset-2 hover:underline"
              >
                {t("openPlugins")}
              </Link>
            </p>
          ) : (
            GROUPS.map((group) => {
              const groupChoices = choices.filter(
                (choice) => isRemoteType(choice.info) !== group.local,
              );
              if (groupChoices.length === 0) return null;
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
                    {groupChoices.map((choice, index) => (
                      <TypeCard
                        key={choice.key}
                        groupName={`${ids}-type`}
                        idPrefix={`${ids}-type-${group.heading}-${index}`}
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
                  </div>
                </div>
              );
            })
          )}
          {typesReady && !types.failed && choices.length > 0 && (
            <p className="m-0 text-xs text-muted-foreground">
              {t("libraryKindsMore")}{" "}
              <Link
                to="/console/plugins"
                className="text-primary underline-offset-2 hover:underline"
              >
                {t("openPlugins")}
              </Link>
            </p>
          )}
          {typeError && (
            <p id={typeErrorID} className="m-0 text-xs text-destructive">
              {t("libraryKindRequired")}
            </p>
          )}
        </fieldset>
      ) : (
        selected &&
        setup && (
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

            {!noFolders && (
              <div className="space-y-2">
                {folders.map((folder, index) => (
                  <div key={folder.key} className="flex items-end gap-2">
                    <PathPickerField
                      id={folderID(index)}
                      label={
                        folders.length > 1
                          ? folderLabel
                            ? `${folderLabel} ${index + 1}`
                            : t("libraryFolderNumbered", { number: index + 1 })
                          : folderLabel || t("libraryFolder")
                      }
                      role="libraryRoot"
                      value={folder.path}
                      placeholder="/media"
                      disabled={busy}
                      describedBy={
                        index === 0 ? cn(folderHintID, folderError && folderErrorID) : undefined
                      }
                      invalid={index === 0 && folderError !== null}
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
                  {folderHelp}
                </p>
                {folderError && (
                  <p id={folderErrorID} className="m-0 text-xs text-destructive">
                    {folderError === "required"
                      ? t("libraryFolderRequired")
                      : t(refusalMessageKey(folderError))}
                  </p>
                )}
                {canAddFolder && (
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
                )}
              </div>
            )}

            <LibrarySetupFields
              idPrefix={fieldPrefix}
              setup={setup}
              draft={draft}
              problems={problems}
              disabled={busy}
              typeName={displayString(selected.info.displayName, locale)}
              onChange={(fieldName, entry, fieldProblems = []) => {
                setDraft((current) => ({ ...current, [fieldName]: entry }));
                setProblems(({ [fieldName]: _cleared, ...rest }) =>
                  fieldProblems.length > 0 ? { ...rest, [fieldName]: fieldProblems } : rest,
                );
              }}
            />
          </>
        )
      )}

      {!partial && <MutationFailure title={t("couldNotCreateLibrary")} reason={failure} />}

      <div className="flex flex-wrap items-center justify-end gap-2 border-t border-foreground/[0.07] pt-4">
        {partial ? (
          <Button
            type="button"
            disabled={busy}
            onClick={async () => {
              const state = partial;
              setBusy(true);
              try {
                await finish(state.choice, state.library, state.library.roots ?? []);
                setPartial(null);
              } finally {
                setBusy(false);
              }
            }}
          >
            <Check className="console-nav-icon" aria-hidden />
            {t("librarySetupFinish")}
          </Button>
        ) : (
          <>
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
              <Button type="submit" disabled={!canContinue}>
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
                {busy
                  ? t("createLibraryBusy")
                  : t(group === "remote" ? "addLibrarySource" : "createLibrary")}
              </Button>
            )}
          </>
        )}
      </div>
    </form>
  );
}

/**
 * The made Library, read-only, and the values it could not apply. Nothing
 * here edits the setup: a retry re-sends only what was refused, to this
 * Library.
 */
function PartialResult({
  state,
  fieldPrefix,
  busy,
  canRetry,
  onRetry,
}: {
  state: PartialSetup;
  fieldPrefix: string;
  busy: boolean;
  canRetry: boolean;
  onRetry: () => void;
}) {
  const t = useT();
  const locale = useDisplayLocale();
  const fields = setupFields(state.choice.info.setup);
  const roots = state.library.roots ?? [];
  return (
    <div className="space-y-4">
      <ChosenType choice={state.choice} disabled />
      <div role="status" className="space-y-1">
        <p className="m-0 text-sm font-medium">
          {t("librarySetupPartialTitle", { name: state.library.title })}
        </p>
        <p className="m-0 text-xs text-muted-foreground">{t("librarySetupPartialHint")}</p>
      </div>
      <dl className="m-0 grid gap-x-4 gap-y-1 text-sm sm:grid-cols-[max-content_1fr]">
        <dt className="text-muted-foreground">{t("libraryName")}</dt>
        <dd className="m-0 break-words">{state.library.title}</dd>
        {roots.length > 0 && (
          <>
            <dt className="text-muted-foreground">{t("libraryFolder")}</dt>
            <dd className="m-0 break-all font-mono">{roots.join(", ")}</dd>
          </>
        )}
      </dl>
      <ul className="m-0 list-none space-y-1 p-0">
        {state.refused.map((refusal) => {
          const field = fields.find((f) => f.name === refusal.field);
          const item =
            refusal.index >= 0 ? state.draft[refusal.field]?.items[refusal.index] : undefined;
          const shown =
            item?.label || item?.value || displayString(field?.label, locale) || refusal.field;
          const id = setupFieldID(`${fieldPrefix}-refused`, refusal.field, refusal.index);
          return (
            <li
              key={`${refusal.field}:${refusal.index}`}
              id={id}
              aria-describedby={`${id}-error`}
              className="rounded-md border border-destructive/50 bg-destructive/5 px-3 py-1.5"
            >
              <span className="block break-all text-sm" title={item?.value}>
                {shown}
              </span>
              <span id={`${id}-error`} className="block text-xs text-destructive">
                {t(refusalMessageKey(refusal.code))}
              </span>
            </li>
          );
        })}
      </ul>
      {canRetry && (
        <Button type="button" variant="secondary" disabled={busy} onClick={onRetry}>
          {busy ? (
            <Loader2 className="console-nav-icon animate-spin" aria-hidden />
          ) : (
            <RotateCw className="console-nav-icon" aria-hidden />
          )}
          {busy ? t("librarySetupRetryBusy") : t("librarySetupRetryFailed")}
        </Button>
      )}
    </div>
  );
}

function TypeIcon({ icon: Icon, active }: { icon: LucideIcon; active?: boolean }) {
  return (
    <span
      className={cn(
        "flex size-10 shrink-0 items-center justify-center rounded-lg border transition-colors",
        active
          ? "border-primary/40 bg-primary/15 text-primary"
          : "border-[var(--border-hairline)] bg-[var(--bg-raised)] text-muted-foreground",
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
        "group relative flex cursor-pointer items-start gap-3 rounded-lg border border-[var(--border-hairline)] bg-[var(--bg-surface)] p-3 transition-colors hover:border-foreground/20 hover:bg-[var(--bg-raised)]",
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
        aria-describedby={choice.description ? descriptionID : undefined}
        aria-invalid={invalid || undefined}
        className="sr-only"
      />
      <TypeIcon icon={choice.icon} active={checked} />
      <span className="min-w-0 flex-1 pr-5">
        <span id={labelID} className="block break-words text-sm font-medium">
          {choice.label}
        </span>
        {choice.description && (
          <span
            id={descriptionID}
            className="mt-0.5 block text-xs leading-snug text-muted-foreground"
          >
            {choice.description}
          </span>
        )}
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

function ChosenType({
  choice,
  disabled,
  onChange,
}: {
  choice: TypeChoice;
  disabled: boolean;
  onChange?: () => void;
}) {
  const t = useT();
  return (
    <div className="flex items-center gap-3 rounded-lg border border-[var(--border-hairline)] bg-[var(--bg-raised)] p-3">
      <TypeIcon icon={choice.icon} active />
      <div className="min-w-0 flex-1">
        <p className="m-0 break-words text-sm font-medium">{choice.label}</p>
        {choice.description && (
          <p className="m-0 text-xs text-muted-foreground">{choice.description}</p>
        )}
      </div>
      {onChange && (
        <Button type="button" variant="ghost" size="sm" disabled={disabled} onClick={onChange}>
          {t("libraryChangeType")}
        </Button>
      )}
    </div>
  );
}
