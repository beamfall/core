import { ChevronRight, Image as ImageIcon, Loader2, Plus, Search, X } from "lucide-react";
import { type KeyboardEvent, useEffect, useRef, useState } from "react";
import { isHttpsURL } from "@/components/beamfall/MetadataAttributionText";
import { StatusChip, type StatusTone } from "@/components/beamfall/workbench";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Switch } from "@/components/ui/switch";
import { displayString } from "@/lib/display";
import { searchFeeds, validateScraperCredential } from "@/lib/graphql";
import type {
  FeedSearchResult,
  LibrarySetupCredentialInfo,
  LibrarySetupFieldInfo,
  LibrarySetupInfo,
} from "@/lib/graphql/types";
import { useDisplayLocale, useT } from "@/lib/i18n";
import {
  fieldVisible,
  isSecretField,
  listItemProblem,
  looksLikeAddress,
  maxItems,
  type SetupDraft,
  type SetupFieldDraft,
  type SetupProblem,
  type SetupProblems,
  safeArtworkURL,
  setupFields,
} from "@/lib/librarySetup";
import { cn } from "@/lib/utils";
import type { StringKey } from "@/strings";

// The generic setup form of Add a library (CORE-4028, ADR-0248): one renderer
// per declared field type, labels and help from the plugin, errors from the
// client checks or the server's refusals on the field or list item they name.

const SELECT_CLASS =
  "h-10 rounded-[var(--radius-control)] border border-input bg-transparent px-3 text-sm";

const REFUSAL_MESSAGES: Record<string, StringKey> = {
  required: "librarySetupRefusedRequired",
  "invalid-url": "librarySetupRefusedInvalidURL",
  "too-many": "librarySetupRefusedTooMany",
  "too-long": "librarySetupRefusedTooLong",
  duplicate: "librarySetupRefusedDuplicate",
  pattern: "librarySetupRefusedPattern",
  option: "librarySetupRefusedOption",
  shape: "librarySetupRefusedShape",
  pending: "librarySetupRefusedShape",
  rejected: "librarySetupRefusedRejected",
};

/** The message for a refusal code; codes this host does not know read as generic. */
export function refusalMessageKey(code: string): StringKey {
  return REFUSAL_MESSAGES[code] ?? "librarySetupRefusedOther";
}

/** The id of a field's input, or of one list item's control. */
export function setupFieldID(prefix: string, name: string, index = -1): string {
  return index < 0 ? `${prefix}-field-${name}` : `${prefix}-field-${name}-item-${index}`;
}

type Change = (name: string, entry: SetupFieldDraft, problems?: SetupProblem[]) => void;

export function LibrarySetupFields({
  idPrefix,
  setup,
  draft,
  problems,
  disabled,
  typeName,
  onChange,
}: {
  idPrefix: string;
  setup: LibrarySetupInfo;
  draft: SetupDraft;
  problems: SetupProblems;
  disabled: boolean;
  typeName?: string;
  onChange: Change;
}) {
  const t = useT();
  const fields = setupFields(setup);
  const shown = fields.filter((field) => fieldVisible(field, fields, draft));
  const basic = shown.filter((field) => !field.advanced);
  const advanced = shown.filter((field) => field.advanced);
  const advancedProblem = advanced.some((field) => (problems[field.name]?.length ?? 0) > 0);
  const [open, setOpen] = useState(false);
  useEffect(() => {
    if (advancedProblem) setOpen(true);
  }, [advancedProblem]);

  const render = (field: LibrarySetupFieldInfo) => (
    <SetupField
      key={field.name}
      idPrefix={idPrefix}
      field={field}
      entry={draft[field.name] ?? { value: "", items: [], headers: [] }}
      problems={problems[field.name] ?? []}
      disabled={disabled}
      typeName={typeName}
      onChange={onChange}
    />
  );

  if (shown.length === 0) return null;
  return (
    <div className="flex flex-col gap-5">
      {basic.map(render)}
      {advanced.length > 0 && (
        <details
          open={open}
          onToggle={(e) => setOpen(e.currentTarget.open)}
          className="group/advanced"
        >
          <summary className="flex cursor-pointer list-none items-center gap-1.5 text-sm font-medium [&::-webkit-details-marker]:hidden">
            <ChevronRight
              aria-hidden
              className="size-4 transition-transform group-open/advanced:rotate-90"
            />
            {t("librarySetupAdvanced")}
          </summary>
          <div className="mt-4 flex flex-col gap-5">{advanced.map(render)}</div>
        </details>
      )}
    </div>
  );
}

interface FieldProps {
  idPrefix: string;
  field: LibrarySetupFieldInfo;
  entry: SetupFieldDraft;
  problems: SetupProblem[];
  disabled: boolean;
  typeName?: string;
  onChange: Change;
}

function SetupField(props: FieldProps) {
  switch (props.field.type) {
    case "select":
      return <SelectField {...props} />;
    case "toggle":
      return <ToggleField {...props} />;
    case "url-list":
    case "text-list":
      return <ListField {...props} />;
    case "header-list":
      return <HeaderListField {...props} />;
    default:
      // text, url, secret, and any type a newer server adds: a text box.
      return <TextField {...props} />;
  }
}

function useFieldText(field: LibrarySetupFieldInfo) {
  const locale = useDisplayLocale();
  return {
    label: displayString(field.label, locale) || field.name,
    description: displayString(field.description, locale),
    locale,
  };
}

function FieldMessages({
  hintID,
  errorID,
  description,
  problem,
}: {
  hintID: string;
  errorID: string;
  description: string;
  problem?: SetupProblem;
}) {
  const t = useT();
  return (
    <>
      {description && (
        <p id={hintID} className="m-0 text-xs text-muted-foreground">
          {description}
        </p>
      )}
      {problem && (
        <p id={errorID} className="m-0 text-xs text-destructive">
          {t(refusalMessageKey(problem.code))}
        </p>
      )}
    </>
  );
}

function fieldProblem(problems: SetupProblem[]): SetupProblem | undefined {
  return problems.find((problem) => problem.index < 0);
}

function describedBy(description: string, hintID: string, problem: unknown, errorID: string) {
  return cn(description && hintID, problem ? errorID : "") || undefined;
}

function credentialChip(
  credential: LibrarySetupCredentialInfo,
  checkedStatus: string | null,
): { label: StringKey; tone: StatusTone } {
  const status = checkedStatus ?? credential.status;
  if (status === "invalid") return { label: "consoleScraperInvalid", tone: "red" };
  if (checkedStatus ? status === "configured" : credential.configured) {
    return { label: "credentialSet", tone: "green" };
  }
  return { label: "credentialNotSet", tone: "neutral" };
}

function CredentialExtras({
  credential,
  typeName,
  skipped,
  locale,
}: {
  credential: LibrarySetupCredentialInfo;
  typeName?: string;
  skipped: boolean;
  locale: string;
}) {
  const t = useT();
  const signupURL = credential.signupURL;
  const degraded = skipped ? displayString(credential.degraded, locale) : "";
  const showShared = credential.scope === "server" && Boolean(typeName);
  const showSignup = Boolean(signupURL && isHttpsURL(signupURL));
  if (!showShared && !showSignup && !degraded) return null;
  return (
    <div className="space-y-1">
      {showSignup && signupURL && (
        <a
          href={signupURL}
          target="_blank"
          rel="noopener noreferrer"
          className="inline-block text-xs underline underline-offset-2"
        >
          {displayString(credential.signupLabel, locale) || t("credentialSignupDefault")}
        </a>
      )}
      {showShared && typeName && (
        <p className="m-0 text-xs text-muted-foreground">
          {t("credentialSharedNote", { type: typeName })}
        </p>
      )}
      {degraded && (
        <p role="status" className="m-0 text-xs text-muted-foreground">
          {degraded}
        </p>
      )}
    </div>
  );
}

function TextField({ idPrefix, field, entry, problems, disabled, typeName, onChange }: FieldProps) {
  const t = useT();
  const { label, description, locale } = useFieldText(field);
  const id = setupFieldID(idPrefix, field.name);
  const hintID = `${id}-hint`;
  const errorID = `${id}-error`;
  const problem = fieldProblem(problems);
  const secret = isSecretField(field);
  const credential = field.credential ?? null;
  const isServerCredential = credential?.scope === "server";
  const serverConfigured = Boolean(isServerCredential && credential?.configured);
  const showSkip = Boolean(credential && !field.required && !credential.configured);
  const [checkedStatus, setCheckedStatus] = useState<string | null>(null);
  const [checking, setChecking] = useState(false);
  const [skipped, setSkipped] = useState(false);
  const chip = credential && isServerCredential ? credentialChip(credential, checkedStatus) : null;

  async function checkKey() {
    if (!credential) return;
    setChecking(true);
    try {
      const result = await validateScraperCredential(credential.ref);
      setCheckedStatus(result.credentialStatus);
    } catch {
      // Leave the chip as reported when validation cannot reach the server.
    } finally {
      setChecking(false);
    }
  }

  const input = (
    <Input
      id={id}
      type={secret ? "password" : field.type === "url" ? "url" : "text"}
      inputMode={field.type === "url" && !secret ? "url" : undefined}
      value={entry.value}
      disabled={disabled}
      autoComplete="off"
      {...(secret ? NO_PASSWORD_MANAGER : {})}
      spellCheck={false}
      placeholder={credential?.configured ? t("credentialSavedPlaceholder") : undefined}
      required={field.required && !serverConfigured}
      maxLength={field.maxLength || undefined}
      aria-describedby={describedBy(description, hintID, problem, errorID)}
      aria-invalid={problem ? true : undefined}
      onChange={(e) => {
        if (skipped && e.target.value) setSkipped(false);
        onChange(field.name, { ...entry, value: e.target.value });
      }}
      className="sm:max-w-md"
      {...(secret ? { "data-secret": "" } : {})}
    />
  );

  return (
    <div className="space-y-1.5">
      {chip ? (
        <div className="flex flex-wrap items-center gap-2">
          <Label htmlFor={id}>{label}</Label>
          <StatusChip tone={chip.tone}>{t(chip.label)}</StatusChip>
        </div>
      ) : (
        <Label htmlFor={id}>{label}</Label>
      )}
      {serverConfigured || showSkip ? (
        <div className="flex flex-wrap items-center gap-2">
          {input}
          {serverConfigured && (
            <Button
              type="button"
              variant="secondary"
              size="sm"
              disabled={disabled || checking}
              onClick={() => void checkKey()}
            >
              {t("credentialCheck")}
            </Button>
          )}
          {showSkip && (
            <Button
              type="button"
              variant="ghost"
              size="sm"
              disabled={disabled}
              onClick={() => {
                onChange(field.name, { ...entry, value: "" });
                setSkipped(true);
              }}
            >
              {t("credentialSkip")}
            </Button>
          )}
        </div>
      ) : (
        input
      )}
      <FieldMessages
        hintID={hintID}
        errorID={errorID}
        description={description}
        problem={problem}
      />
      {credential && (
        <CredentialExtras
          credential={credential}
          typeName={typeName}
          skipped={skipped}
          locale={locale}
        />
      )}
    </div>
  );
}

function SelectField({ idPrefix, field, entry, problems, disabled, onChange }: FieldProps) {
  const t = useT();
  const { label, description, locale } = useFieldText(field);
  const id = setupFieldID(idPrefix, field.name);
  const hintID = `${id}-hint`;
  const errorID = `${id}-error`;
  const problem = fieldProblem(problems);
  const options = field.options ?? [];
  return (
    <div className="space-y-1.5">
      <Label htmlFor={id}>{label}</Label>
      <select
        id={id}
        value={entry.value}
        disabled={disabled}
        required={field.required}
        aria-describedby={describedBy(description, hintID, problem, errorID)}
        aria-invalid={problem ? true : undefined}
        onChange={(e) => onChange(field.name, { ...entry, value: e.target.value })}
        className={cn(SELECT_CLASS, "w-full sm:max-w-md")}
      >
        {(!field.required || entry.value === "") && (
          <option value="">{t("librarySetupSelect")}</option>
        )}
        {options.map((option) => (
          <option key={option.value} value={option.value}>
            {displayString(option.label, locale) || option.value}
          </option>
        ))}
      </select>
      <FieldMessages
        hintID={hintID}
        errorID={errorID}
        description={description}
        problem={problem}
      />
    </div>
  );
}

function ToggleField({ idPrefix, field, entry, problems, disabled, onChange }: FieldProps) {
  const { label, description } = useFieldText(field);
  const id = setupFieldID(idPrefix, field.name);
  const labelID = `${id}-label`;
  const hintID = `${id}-hint`;
  const errorID = `${id}-error`;
  const problem = fieldProblem(problems);
  return (
    <div className="space-y-1.5">
      <div className="flex items-center gap-3">
        <Switch
          id={id}
          checked={entry.value === "true"}
          disabled={disabled}
          aria-labelledby={labelID}
          aria-describedby={describedBy(description, hintID, problem, errorID)}
          aria-invalid={problem ? true : undefined}
          onCheckedChange={(checked) =>
            onChange(field.name, { ...entry, value: checked ? "true" : "false" })
          }
        />
        <Label id={labelID} htmlFor={id}>
          {label}
        </Label>
      </div>
      <FieldMessages
        hintID={hintID}
        errorID={errorID}
        description={description}
        problem={problem}
      />
    </div>
  );
}

/** Secret values are tokens, not account passwords: keep password managers from offering to fill or save them. */
const NO_PASSWORD_MANAGER = { "data-1p-ignore": "", "data-lpignore": "true" } as const;

type SearchState =
  | { state: "idle" }
  | { state: "busy"; query: string }
  | { state: "done"; query: string; results: FeedSearchResult[] }
  | { state: "failed" };

/**
 * A text-list or url-list: Add or Enter appends the typed entry. A url-list
 * that names an importer's search also finds entries by name (CORE-4015's feed
 * search, now generic): text that is not an address is searched for.
 */
function ListField({ idPrefix, field, entry, problems, disabled, onChange }: FieldProps) {
  const t = useT();
  const { label, description } = useFieldText(field);
  const id = setupFieldID(idPrefix, field.name);
  const hintID = `${id}-hint`;
  const errorID = `${id}-error`;
  const limitID = `${id}-limit`;
  const resultsID = `${id}-results`;
  const problem = fieldProblem(problems);
  const limit = maxItems(field);
  const full = entry.items.length >= limit;
  const secret = isSecretField(field);
  // A secret list is typed masked, never searched, and never shown back.
  const searchable = !secret && field.type === "url-list" && Boolean(field.search);
  const text = entry.value.trim();
  const searchMode = searchable && text !== "" && !looksLikeAddress(text);
  const [search, setSearch] = useState<SearchState>({ state: "idle" });
  const searchSeq = useRef(0);
  const searching = search.state === "busy";

  function focusInput() {
    queueMicrotask(() => document.getElementById(id)?.focus());
  }

  /** Items and their problems stay aligned: removing an item drops its problem and shifts later ones. */
  function withoutItem(index: number) {
    const items = entry.items.filter((_, at) => at !== index);
    const kept = problems
      .filter((item) => item.index !== index)
      .map((item) => (item.index > index ? { ...item, index: item.index - 1 } : item));
    onChange(field.name, { ...entry, items }, kept);
  }

  function addItem(value: string, itemLabel: string | undefined, clearText: boolean) {
    const refused = listItemProblem(field, entry.items, value);
    if (refused) {
      onChange(field.name, entry, [
        ...problems.filter((item) => item.index >= 0),
        { index: -1, code: refused },
      ]);
      focusInput();
      return false;
    }
    onChange(
      field.name,
      {
        ...entry,
        value: clearText ? "" : entry.value,
        items: [...entry.items, { value, label: itemLabel }],
      },
      problems.filter((item) => item.index >= 0),
    );
    return true;
  }

  async function addOrSearch() {
    if (!text) return;
    if (!searchMode) {
      if (addItem(text, undefined, true)) setSearch({ state: "idle" });
      return;
    }
    const seq = ++searchSeq.current;
    setSearch({ state: "busy", query: text });
    try {
      const results = await searchFeeds(text);
      if (seq === searchSeq.current) setSearch({ state: "done", query: text, results });
    } catch {
      if (seq === searchSeq.current) setSearch({ state: "failed" });
    }
  }

  function onKeyDown(e: KeyboardEvent<HTMLInputElement>) {
    if (e.key !== "Enter") return;
    // Enter adds or searches here; it must not submit the whole form.
    e.preventDefault();
    void addOrSearch();
  }

  return (
    <fieldset
      className="m-0 flex min-w-0 flex-col gap-2 border-0 p-0"
      disabled={disabled}
      tabIndex={-1}
    >
      <legend className="mb-1 p-0 text-sm font-medium">{label}</legend>
      <Label htmlFor={id} className="sr-only">
        {label}
      </Label>
      <div className="flex gap-2">
        <Input
          id={id}
          type={secret ? "password" : "text"}
          value={entry.value}
          autoComplete="off"
          spellCheck={false}
          inputMode={field.type === "url-list" && !searchable && !secret ? "url" : undefined}
          placeholder={searchable ? t("librarySetupSearchPlaceholder") : undefined}
          disabled={full}
          aria-describedby={
            cn(description && hintID, problem && errorID, full && limitID) || undefined
          }
          aria-invalid={problem ? true : undefined}
          onChange={(e) =>
            onChange(
              field.name,
              { ...entry, value: e.target.value },
              problems.filter((item) => item.index >= 0),
            )
          }
          onKeyDown={onKeyDown}
          className="min-w-0 flex-1"
          {...(secret ? { ...NO_PASSWORD_MANAGER, "data-secret": "" } : {})}
        />
        <Button
          type="button"
          variant="secondary"
          disabled={!text || searching || full}
          onClick={() => void addOrSearch()}
        >
          {searching ? (
            <Loader2 className="console-nav-icon animate-spin" aria-hidden />
          ) : searchMode ? (
            <Search className="console-nav-icon" aria-hidden />
          ) : (
            <Plus className="console-nav-icon" aria-hidden />
          )}
          {searchMode ? t("search") : t("feedAdd")}
        </Button>
      </div>
      <FieldMessages
        hintID={hintID}
        errorID={errorID}
        description={description}
        problem={problem}
      />
      {full && (
        <p id={limitID} className="m-0 text-xs text-muted-foreground">
          {t("librarySetupListFull", { count: limit })}
        </p>
      )}
      {searchable && (
        <div aria-live="polite" className="empty:hidden">
          {searching && <p className="m-0 text-xs text-muted-foreground">{t("feedSearching")}</p>}
          {search.state === "failed" && (
            <p className="m-0 text-xs text-muted-foreground">{t("feedSearchFailed")}</p>
          )}
          {search.state === "done" && search.results.length === 0 && (
            <p className="m-0 text-xs text-muted-foreground">
              {t("feedSearchNone", { query: search.query })}
            </p>
          )}
        </div>
      )}
      {search.state === "done" && search.results.length > 0 && (
        <section aria-labelledby={resultsID} className="space-y-1">
          <h4 id={resultsID} className="m-0 text-xs font-medium text-muted-foreground">
            {t("feedSearchResults", { query: search.query })}
          </h4>
          <ul className="m-0 max-h-56 list-none space-y-1 overflow-y-auto p-0">
            {search.results.map((result) => {
              const added = entry.items.some((item) => item.value === result.feedURL);
              return (
                <li
                  key={result.feedURL}
                  className="flex items-center gap-3 rounded-md border border-[var(--border-subtle)] bg-[var(--bg-surface)] p-2"
                >
                  <ResultArt url={result.artworkURL} />
                  <span className="min-w-0 flex-1 break-words text-sm font-medium">
                    {result.title}
                  </span>
                  <Button
                    type="button"
                    size="sm"
                    variant="ghost"
                    disabled={added || full}
                    aria-label={t("feedAddResult", { title: result.title })}
                    onClick={() => addItem(result.feedURL, result.title, true)}
                  >
                    <Plus className="console-nav-icon" aria-hidden />
                    {t("feedAdd")}
                  </Button>
                </li>
              );
            })}
          </ul>
        </section>
      )}
      {entry.items.length === 0 ? (
        <p className="m-0 rounded-md border border-dashed border-[var(--border-subtle)] px-3 py-2.5 text-xs text-muted-foreground">
          {t("librarySetupListEmpty")}
        </p>
      ) : (
        <ul className="m-0 list-none space-y-1 p-0">
          {entry.items.map((item, index) => {
            const itemProblem = problems.find((p) => p.index === index);
            const itemErrorID = `${setupFieldID(idPrefix, field.name, index)}-error`;
            const shownLabel = secret
              ? t("librarySetupSecretItem", { number: index + 1 })
              : item.label || item.value;
            return (
              <li
                key={item.value}
                className={cn(
                  "rounded-md border px-3 py-1.5",
                  itemProblem
                    ? "border-destructive/50 bg-destructive/5"
                    : "border-primary/30 bg-primary/5",
                )}
              >
                <div className="flex items-center gap-2">
                  <span
                    className="min-w-0 flex-1 break-all text-sm"
                    title={secret ? undefined : item.value}
                  >
                    {shownLabel}
                  </span>
                  <Button
                    id={setupFieldID(idPrefix, field.name, index)}
                    type="button"
                    variant="ghost"
                    size="sm"
                    aria-label={t("feedRemove", { title: shownLabel })}
                    title={t("feedRemove", { title: shownLabel })}
                    aria-describedby={itemProblem ? itemErrorID : undefined}
                    aria-invalid={itemProblem ? true : undefined}
                    onClick={() => withoutItem(index)}
                  >
                    <X aria-hidden className="size-4" />
                  </Button>
                </div>
                {itemProblem && (
                  <p id={itemErrorID} className="m-0 text-xs text-destructive">
                    {t(refusalMessageKey(itemProblem.code))}
                  </p>
                )}
              </li>
            );
          })}
        </ul>
      )}
    </fieldset>
  );
}

// Only artwork this server serves loads: a directory's remote image would
// tell a third party who is browsing.
function ResultArt({ url }: { url?: string | null }) {
  const [broken, setBroken] = useState(false);
  const src = safeArtworkURL(url);
  if (!src || broken) {
    return (
      <span className="flex size-10 shrink-0 items-center justify-center rounded bg-[var(--bg-raised)]">
        <ImageIcon aria-hidden className="size-4 text-muted-foreground" />
      </span>
    );
  }
  return (
    <img
      src={src}
      alt=""
      loading="lazy"
      onError={() => setBroken(true)}
      className="size-10 shrink-0 rounded object-cover"
    />
  );
}

/** Name and value pairs; values are secret, so they are typed blind and never kept. */
function HeaderListField({ idPrefix, field, entry, problems, disabled, onChange }: FieldProps) {
  const t = useT();
  const { label, description } = useFieldText(field);
  const id = setupFieldID(idPrefix, field.name);
  const hintID = `${id}-hint`;
  const errorID = `${id}-error`;
  const problem = fieldProblem(problems);
  const full = entry.headers.length >= maxItems(field);
  const nextKey = useRef(0);

  function setRow(index: number, patch: { name?: string; value?: string }) {
    onChange(
      field.name,
      {
        ...entry,
        headers: entry.headers.map((row, at) => (at === index ? { ...row, ...patch } : row)),
      },
      problems.filter((item) => item.index !== index && item.index >= 0),
    );
  }

  function addRow() {
    const key = Math.max(nextKey.current, ...entry.headers.map((row) => row.key + 1));
    nextKey.current = key + 1;
    onChange(
      field.name,
      { ...entry, headers: [...entry.headers, { key, name: "", value: "" }] },
      problems.filter((item) => item.index >= 0),
    );
    const index = entry.headers.length;
    queueMicrotask(() =>
      document.getElementById(setupFieldID(idPrefix, field.name, index))?.focus(),
    );
  }

  function removeRow(index: number) {
    const kept = problems
      .filter((item) => item.index !== index)
      .map((item) => (item.index > index ? { ...item, index: item.index - 1 } : item));
    onChange(
      field.name,
      { ...entry, headers: entry.headers.filter((_, at) => at !== index) },
      kept,
    );
  }

  return (
    <fieldset
      className="m-0 flex min-w-0 flex-col gap-2 border-0 p-0"
      id={id}
      tabIndex={-1}
      disabled={disabled}
      aria-describedby={describedBy(description, hintID, problem, errorID)}
    >
      <legend className="mb-1 p-0 text-sm font-medium">{label}</legend>
      {entry.headers.map((row, index) => {
        const rowID = setupFieldID(idPrefix, field.name, index);
        const rowProblem = problems.find((p) => p.index === index);
        const rowErrorID = `${rowID}-error`;
        const number = index + 1;
        return (
          <div key={row.key} className="space-y-1">
            <div className="flex items-center gap-2">
              <Input
                id={rowID}
                value={row.name}
                autoComplete="off"
                spellCheck={false}
                aria-label={t("liveSourceHeaderName", { number })}
                aria-describedby={rowProblem ? rowErrorID : undefined}
                aria-invalid={rowProblem ? true : undefined}
                onChange={(e) => setRow(index, { name: e.target.value })}
                className="min-w-0 flex-1 font-mono"
              />
              <Input
                type="password"
                value={row.value}
                autoComplete="off"
                {...NO_PASSWORD_MANAGER}
                spellCheck={false}
                aria-label={t("liveSourceHeaderValue", { number })}
                aria-describedby={rowProblem ? rowErrorID : undefined}
                aria-invalid={rowProblem ? true : undefined}
                onChange={(e) => setRow(index, { value: e.target.value })}
                className="min-w-0 flex-1"
                data-secret=""
              />
              <Button
                type="button"
                variant="ghost"
                size="sm"
                aria-label={t("removeLiveSourceHeader", { number })}
                title={t("removeLiveSourceHeader", { number })}
                onClick={() => removeRow(index)}
              >
                <X aria-hidden className="size-4" />
              </Button>
            </div>
            {rowProblem && (
              <p id={rowErrorID} className="m-0 text-xs text-destructive">
                {t(refusalMessageKey(rowProblem.code))}
              </p>
            )}
          </div>
        );
      })}
      <FieldMessages
        hintID={hintID}
        errorID={errorID}
        description={description}
        problem={problem}
      />
      <div>
        <Button type="button" variant="ghost" size="sm" disabled={full} onClick={addRow}>
          <Plus className="console-nav-icon" aria-hidden />
          {t("addLiveSourceHeader")}
        </Button>
      </div>
    </fieldset>
  );
}
