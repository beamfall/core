// Theme Studio (ADR-0231 D8, CORE-1185): author the Profile's themes from seeds and bounded
// knobs, see the draft live in both schemes before saving, and read every contrast repair the
// resolver makes. Saves go through core's themes API, which validates with the same resolver
// (internal/graph/graph_theme.go). The only inputs are the seed colours, the theme name and the
// closed knob vocabularies: there is no free-form CSS and no font upload.

import { ArrowLeft, Palette } from "lucide-react";
import { type ReactNode, useCallback, useEffect, useId, useMemo, useState } from "react";
import { Link } from "react-router";
import {
  CollapsibleCard,
  ControlRow,
  ErrorLine,
  ErrorState,
  IconHeading,
  StatusChip,
} from "@/components/beamfall/workbench";
import { AppShell } from "@/components/chrome/AppShell";
import { PageContainer } from "@/components/layout";
import { Button } from "@/components/ui/button";
import { ConfirmButton } from "@/components/ui/confirm-button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { NativeSelect } from "@/components/ui/select";
import { Switch } from "@/components/ui/switch";
import { ApiError } from "@/lib/api";
import {
  deleteTheme,
  fetchServerDefaultTheme,
  fetchThemes,
  type ServerThemeInfo,
  saveTheme,
  setClientPref,
  type ThemeInfo,
} from "@/lib/graphql";
import { useT } from "@/lib/i18n";
import { useRegister } from "@/lib/register";
import {
  isThemeRejection,
  type ResolvedTheme,
  THEME_SCHEMES,
  type ThemeRepair,
} from "@/lib/theme/resolver";
import { isPluginSkinId, THEME_PREF_KEYS } from "@/lib/theme/runtime";
import {
  clampName,
  isEditable,
  isSeedColor,
  MOODS,
  type Mood,
  newThemeDocument,
  parseThemeDocument,
  resolveDraft,
  STUDIO_KNOBS,
  type StudioKnob,
  serializeThemeDocument,
  serverLayers,
  type ThemeDocument,
  withKnob,
  withMood,
  withName,
  withSeedColor,
} from "@/lib/theme/studio";
import { THEME_DEFAULT_ACCENT } from "@/lib/theme/theme.generated";
import type { StringKey } from "@/strings";
import { ThemePreview } from "../components/ThemePreview";

const KNOB_LABELS: Record<StudioKnob, StringKey> = {
  shape: "themeStudioKnobShape",
  density: "themeStudioKnobDensity",
  type_scale: "themeStudioKnobTypeScale",
  typeface: "themeStudioKnobTypeface",
  motion: "themeStudioKnobMotion",
  material: "themeStudioKnobMaterial",
  artwork_tint: "themeStudioKnobArtworkTint",
};

const VALUE_LABELS: Record<string, StringKey> = {
  standard: "themeStudioValueStandard",
  sharp: "themeStudioValueSharp",
  round: "themeStudioValueRound",
  compact: "themeStudioValueCompact",
  comfortable: "themeStudioValueComfortable",
  small: "themeStudioValueSmall",
  large: "themeStudioValueLarge",
  larger: "themeStudioValueLarger",
  house: "themeStudioValueHouse",
  system: "themeStudioValueSystem",
  full: "themeStudioValueFull",
  reduced: "themeStudioValueReduced",
  none: "themeStudioValueNone",
  glass: "themeStudioValueGlass",
  solid: "themeStudioValueSolid",
  on: "themeStudioValueOn",
  off: "themeStudioValueOff",
};

const MOOD_LABELS: Record<Mood, StringKey> = {
  muted: "themeStudioMoodMuted",
  balanced: "themeStudioMoodBalanced",
  vivid: "themeStudioMoodVivid",
};

const NO_SERVER_LAYER: ServerThemeInfo = { document: "", accentColor: "" };

function isPluginSkin(themeID?: string): boolean {
  return isPluginSkinId(themeID);
}

/** The draft being edited: a stored theme (`themeID`) or a new one not yet saved. */
interface Draft {
  themeID?: string;
  doc: ThemeDocument;
  /** The document as last saved, to tell whether the draft has unsaved changes. */
  saved: string;
}

function draftOf(theme: ThemeInfo): Draft | null {
  const doc = parseThemeDocument(theme.document);
  return doc ? { themeID: theme.themeID, doc, saved: serializeThemeDocument(doc) } : null;
}

function themeName(doc: ThemeDocument | null, fallback: string): string {
  return typeof doc?.name === "string" && doc.name.trim() !== "" ? doc.name : fallback;
}

function errorText(err: unknown): string {
  return err instanceof ApiError || err instanceof Error ? err.message : String(err);
}

export function ThemeStudioPage() {
  const t = useT();
  const { setPreset, setSavedTheme } = useRegister();
  const [themes, setThemes] = useState<ThemeInfo[] | null>(null);
  const [server, setServer] = useState<ServerThemeInfo>(NO_SERVER_LAYER);
  const [loadFailed, setLoadFailed] = useState(false);
  const [draft, setDraft] = useState<Draft | null>(null);
  const [busy, setBusy] = useState(false);
  const [status, setStatus] = useState("");
  const [error, setError] = useState("");

  const load = useCallback(async () => {
    setLoadFailed(false);
    try {
      const [list, serverLayer] = await Promise.all([
        fetchThemes(),
        // The server layer only shapes the preview; without it the draft resolves over the base.
        fetchServerDefaultTheme().catch(() => NO_SERVER_LAYER),
      ]);
      setThemes(list);
      setServer(serverLayer);
      setDraft((current) => current ?? (list[0] ? draftOf(list[0]) : null));
    } catch {
      setLoadFailed(true);
    }
  }, []);

  useEffect(() => {
    void load();
  }, [load]);

  const layers = useMemo(() => serverLayers(server), [server]);
  const resolved = useMemo(() => (draft ? resolveDraft(layers, draft.doc) : null), [layers, draft]);
  const pluginSkin = isPluginSkin(draft?.themeID);
  const editable = draft !== null && !pluginSkin && isEditable(draft.doc);
  const dirty = draft !== null && !pluginSkin && serializeThemeDocument(draft.doc) !== draft.saved;
  const rejection = resolved && isThemeRejection(resolved) ? resolved.error : null;
  const selectedPluginSkin =
    pluginSkin && Boolean(themes?.find((theme) => theme.themeID === draft?.themeID)?.selected);

  const edit = (next: ThemeDocument) => {
    setDraft((current) => (current ? { ...current, doc: next } : current));
    setStatus("");
    setError("");
  };

  const startNew = () => {
    setDraft({ doc: newThemeDocument(t("themeStudioUntitled")), saved: "" });
    setStatus("");
    setError("");
  };

  const duplicate = () => {
    if (!draft) return;
    const name = themeName(draft.doc, t("themeStudioUntitled"));
    setDraft({
      doc: withName(draft.doc, clampName(t("themeStudioCopyName", { name }))),
      saved: "",
    });
    setStatus("");
    setError("");
  };

  const open = (theme: ThemeInfo) => {
    setDraft(draftOf(theme));
    setStatus("");
    setError("");
  };

  const applyPluginSkin = async () => {
    const themeID = draft?.themeID;
    if (!themeID || !isPluginSkin(themeID)) return;
    const skin = themes?.find((theme) => theme.themeID === themeID);
    setBusy(true);
    setError("");
    try {
      await setClientPref(THEME_PREF_KEYS.preset, themeID);
      await setClientPref(THEME_PREF_KEYS.selected, "");
      if (skin) {
        setPreset(themeID);
        setSavedTheme({ id: themeID, document: skin.document });
      }
      setThemes((list) =>
        (list ?? []).map((theme) => ({
          ...theme,
          selected: theme.themeID === themeID,
        })),
      );
      setStatus(t("themeStudioApplied"));
    } catch (err) {
      setError(errorText(err));
    } finally {
      setBusy(false);
    }
  };

  const save = async () => {
    if (!draft || pluginSkin || rejection) return;
    setBusy(true);
    setError("");
    try {
      const stored = await saveTheme(serializeThemeDocument(draft.doc), draft.themeID);
      setThemes((list) => {
        const rest = (list ?? []).filter((theme) => theme.themeID !== stored.themeID);
        return draft.themeID
          ? (list ?? []).map((theme) => (theme.themeID === stored.themeID ? stored : theme))
          : [...rest, stored];
      });
      setDraft(draftOf(stored));
      setStatus(t("themeStudioSaved"));
    } catch (err) {
      setError(errorText(err));
    } finally {
      setBusy(false);
    }
  };

  const remove = async () => {
    const themeID = draft?.themeID;
    if (!themeID || isPluginSkin(themeID)) return;
    setBusy(true);
    setError("");
    try {
      await deleteTheme(themeID);
      const rest = (themes ?? []).filter((theme) => theme.themeID !== themeID);
      setThemes(rest);
      setDraft(rest[0] ? draftOf(rest[0]) : null);
      setStatus(t("themeStudioDeleted"));
    } catch (err) {
      setError(errorText(err));
    } finally {
      setBusy(false);
    }
  };

  if (loadFailed) {
    return (
      <AppShell>
        <ErrorState message="themeStudioLoadError" onRetry={() => void load()} />
      </AppShell>
    );
  }

  return (
    <AppShell>
      <PageContainer width="wide" className="max-w-6xl gap-4">
        <Link
          to="/settings"
          className="inline-flex w-fit items-center gap-1 text-sm text-muted-foreground hover:text-foreground"
        >
          <ArrowLeft className="size-4" aria-hidden />
          {t("themeStudioBack")}
        </Link>
        <IconHeading icon={Palette} title={t("themeStudioTitle")} lead={t("themeStudioLead")} />
        <p role="status" aria-live="polite" className="sr-only">
          {status}
        </p>

        <div className="grid gap-4 lg:grid-cols-[16rem_minmax(0,1fr)]">
          <ThemeList
            themes={themes}
            current={draft}
            onOpen={open}
            onNew={startNew}
            disabled={busy}
          />

          {draft ? (
            <div className="flex min-w-0 flex-col gap-4">
              <section
                aria-label={t("themeStudioEditorHeading")}
                className="flex flex-wrap items-center gap-2"
              >
                {pluginSkin ? (
                  <>
                    <Button
                      onClick={() => void applyPluginSkin()}
                      disabled={busy || selectedPluginSkin || !!rejection}
                    >
                      {busy ? t("themeStudioApplying") : t("themeStudioApplySkin")}
                    </Button>
                    <StatusChip dot={false}>{t("themeStudioPluginBadge")}</StatusChip>
                    {selectedPluginSkin && (
                      <StatusChip dot={false}>{t("themeStudioInUse")}</StatusChip>
                    )}
                  </>
                ) : (
                  <>
                    <Button
                      onClick={() => void save()}
                      disabled={busy || !editable || !dirty || !!rejection}
                    >
                      {busy ? t("themeStudioSaving") : t("themeStudioSave")}
                    </Button>
                    {dirty && draft.themeID && (
                      <Button
                        variant="outline"
                        onClick={() => {
                          const stored = themes?.find((theme) => theme.themeID === draft.themeID);
                          if (stored) open(stored);
                        }}
                        disabled={busy}
                      >
                        {t("themeStudioDiscard")}
                      </Button>
                    )}
                    <Button variant="outline" onClick={duplicate} disabled={busy || !editable}>
                      {t("themeStudioDuplicate")}
                    </Button>
                    {draft.themeID && (
                      <ConfirmButton
                        label={t("themeStudioDelete")}
                        confirm="themeStudioDeleteConfirm"
                        onConfirm={remove}
                        variant="outline"
                        disabled={busy}
                      />
                    )}
                    {dirty && <StatusChip tone="amber">{t("themeStudioUnsaved")}</StatusChip>}
                  </>
                )}
              </section>
              {error && <ErrorLine message={t("themeStudioRejected", { reason: error })} />}
              {rejection && (
                <ErrorLine
                  message={t("themeStudioRejected", {
                    reason: `${rejection.code} ${rejection.path}`,
                  })}
                />
              )}

              <div className="grid gap-4 xl:grid-cols-[minmax(0,22rem)_minmax(0,1fr)]">
                {pluginSkin ? (
                  <p className="text-sm text-muted-foreground">{t("themeStudioPluginReadOnly")}</p>
                ) : editable ? (
                  <ThemeEditor doc={draft.doc} onChange={edit} />
                ) : (
                  <p className="text-sm text-muted-foreground">{t("themeStudioLegacy")}</p>
                )}
                {resolved && !isThemeRejection(resolved) && <PreviewPanel theme={resolved} />}
              </div>

              {resolved && !isThemeRejection(resolved) && (
                <ContrastReport repairs={resolved.repairs} />
              )}
            </div>
          ) : (
            themes && <p className="text-sm text-muted-foreground">{t("themeStudioListEmpty")}</p>
          )}
        </div>
      </PageContainer>
    </AppShell>
  );
}

function ThemeList({
  themes,
  current,
  onOpen,
  onNew,
  disabled,
}: {
  themes: ThemeInfo[] | null;
  current: Draft | null;
  onOpen: (theme: ThemeInfo) => void;
  onNew: () => void;
  disabled: boolean;
}) {
  const t = useT();
  const headingId = useId();
  return (
    <nav aria-labelledby={headingId} className="flex flex-col gap-2">
      <h2 id={headingId} className="text-sm font-semibold">
        {t("themeStudioListHeading")}
      </h2>
      <Button variant="outline" size="sm" onClick={onNew} disabled={disabled} className="w-fit">
        {t("themeStudioNew")}
      </Button>
      <ul className="flex flex-col gap-1">
        {themes?.map((theme) => {
          const active = current?.themeID === theme.themeID;
          const readOnlyPlugin = isPluginSkin(theme.themeID);
          return (
            <li key={theme.themeID}>
              <Button
                variant={active ? "secondary" : "ghost"}
                size="sm"
                className="w-full justify-between gap-2"
                aria-current={active ? "true" : undefined}
                onClick={() => onOpen(theme)}
                disabled={disabled}
              >
                <span className="truncate">
                  {themeName(parseThemeDocument(theme.document), t("themeStudioUntitled"))}
                </span>
                <span className="flex shrink-0 items-center gap-1">
                  {readOnlyPlugin && (
                    <StatusChip dot={false}>{t("themeStudioPluginBadge")}</StatusChip>
                  )}
                  {theme.selected && <StatusChip dot={false}>{t("themeStudioInUse")}</StatusChip>}
                </span>
              </Button>
            </li>
          );
        })}
        {current && !current.themeID && (
          <li>
            <Button
              variant="secondary"
              size="sm"
              className="w-full justify-start"
              aria-current="true"
            >
              <span className="truncate">{themeName(current.doc, t("themeStudioUntitled"))}</span>
            </Button>
          </li>
        )}
      </ul>
    </nav>
  );
}

function ThemeEditor({
  doc,
  onChange,
}: {
  doc: ThemeDocument;
  onChange: (doc: ThemeDocument) => void;
}) {
  const t = useT();
  const nameId = useId();
  const neutral = doc.seeds?.neutral;
  const mood = (MOODS as readonly string[]).includes(doc.seeds?.mood ?? "")
    ? (doc.seeds?.mood as Mood)
    : "balanced";

  return (
    <div className="flex min-w-0 flex-col gap-4">
      <CollapsibleCard title={t("themeStudioSeedsHeading")} defaultOpen>
        <div className="flex flex-col gap-2 py-2">
          <Label htmlFor={nameId}>{t("themeStudioNameLabel")}</Label>
          <Input
            id={nameId}
            value={typeof doc.name === "string" ? doc.name : ""}
            maxLength={128}
            onChange={(event) => onChange(withName(doc, event.currentTarget.value))}
          />
        </div>
        <SeedColorRow
          label="themeStudioAccentLabel"
          help="themeStudioAccentHelp"
          value={doc.seeds?.accent ?? THEME_DEFAULT_ACCENT}
          onChange={(value) => onChange(withSeedColor(doc, "accent", value))}
        />
        <ControlRow
          label="themeStudioNeutralLabel"
          help="themeStudioNeutralHelp"
          control={
            <Switch
              checked={neutral !== undefined}
              aria-label={t("themeStudioNeutralUse")}
              onCheckedChange={(on) =>
                onChange(
                  withSeedColor(
                    doc,
                    "neutral",
                    on ? (doc.seeds?.accent ?? THEME_DEFAULT_ACCENT) : undefined,
                  ),
                )
              }
            />
          }
        />
        {neutral !== undefined && (
          <SeedColorRow
            label="themeStudioNeutralLabel"
            value={neutral}
            onChange={(value) => onChange(withSeedColor(doc, "neutral", value))}
          />
        )}
        <ControlRow
          label="themeStudioMoodLabel"
          control={
            <NativeSelect
              value={mood}
              aria-label={t("themeStudioMoodLabel")}
              onValueChange={(value) => onChange(withMood(doc, value as Mood))}
            >
              {MOODS.map((m) => (
                <option key={m} value={m}>
                  {t(MOOD_LABELS[m])}
                </option>
              ))}
            </NativeSelect>
          }
        />
      </CollapsibleCard>

      <CollapsibleCard title={t("themeStudioKnobsHeading")} defaultOpen>
        {STUDIO_KNOBS.map(([knob, values]) => (
          <ControlRow
            key={knob}
            label={KNOB_LABELS[knob]}
            control={
              <NativeSelect
                value={doc.knobs?.[knob] ?? values[0]}
                aria-label={t(KNOB_LABELS[knob])}
                onValueChange={(value) => onChange(withKnob(doc, knob, value))}
              >
                {values.map((value) => (
                  <option key={value} value={value}>
                    {t(VALUE_LABELS[value])}
                  </option>
                ))}
              </NativeSelect>
            }
          />
        ))}
      </CollapsibleCard>
    </div>
  );
}

/** A seed colour: the native picker beside a hex field that applies only complete values. */
function SeedColorRow({
  label,
  help,
  value,
  onChange,
}: {
  label: StringKey;
  help?: StringKey;
  value: string;
  onChange: (value: string) => void;
}) {
  const t = useT();
  const errorId = useId();
  const [text, setText] = useState(value);
  useEffect(() => setText(value), [value]);
  const invalid = !isSeedColor(text);
  const name = t(label);

  return (
    <ControlRow
      label={label}
      help={help}
      control={
        <div className="flex flex-col items-end gap-1">
          <div className="flex items-center gap-2">
            <input
              type="color"
              className="h-9 w-9 shrink-0 cursor-pointer rounded-md border bg-transparent p-0.5"
              value={isSeedColor(value) ? value : THEME_DEFAULT_ACCENT}
              aria-label={t("themeStudioPickerLabel", { label: name })}
              onChange={(event) => onChange(event.currentTarget.value)}
            />
            <Input
              className="w-28 font-mono"
              value={text}
              spellCheck={false}
              maxLength={7}
              aria-label={t("themeStudioHexLabel", { label: name })}
              aria-invalid={invalid || undefined}
              aria-describedby={invalid ? errorId : undefined}
              onChange={(event) => {
                const next = event.currentTarget.value.trim();
                setText(next);
                if (isSeedColor(next)) onChange(next);
              }}
            />
          </div>
          {invalid && (
            <p id={errorId} role="alert" className="text-xs text-destructive">
              {t("themeStudioHexInvalid")}
            </p>
          )}
        </div>
      }
    />
  );
}

function PreviewPanel({ theme }: { theme: ResolvedTheme }) {
  const t = useT();
  return (
    <CollapsibleCard
      title={t("themeStudioPreviewHeading")}
      lead={t("themeStudioPreviewLead")}
      defaultOpen
    >
      <div className="grid gap-3 py-2 md:grid-cols-2">
        {THEME_SCHEMES.map((scheme) => (
          <ThemePreview key={scheme} theme={theme} scheme={scheme} />
        ))}
      </div>
    </CollapsibleCard>
  );
}

function reasonText(repair: ThemeRepair, t: ReturnType<typeof useT>): string {
  switch (repair.reason) {
    case "contrast":
      return repair.floor !== undefined && repair.against?.length
        ? t("themeStudioReasonContrast", {
            floor: repair.floor,
            against: repair.against.join(", "),
          })
        : t("themeStudioReasonContrastPlain");
    case "surface-opaque":
      return t("themeStudioReasonSurfaceOpaque");
    case "surface-range":
      return t("themeStudioReasonSurfaceRange");
    case "fill-opaque":
      return t("themeStudioReasonFillOpaque");
  }
}

/** Every role the resolver repaired, with the authored (before) and repaired (after) values. */
function ContrastReport({ repairs }: { repairs: ThemeRepair[] }) {
  const t = useT();
  return (
    <CollapsibleCard
      title={t("themeStudioReportHeading")}
      lead={t("themeStudioReportLead")}
      defaultOpen
    >
      {repairs.length === 0 ? (
        <p className="py-2 text-sm text-muted-foreground">{t("themeStudioReportNone")}</p>
      ) : (
        <div className="overflow-x-auto py-2">
          <table className="w-full text-sm">
            <caption className="sr-only">{t("themeStudioReportHeading")}</caption>
            <thead>
              <tr className="text-left text-muted-foreground">
                <th scope="col" className="py-1 pr-3 font-medium">
                  {t("themeStudioReportScheme")}
                </th>
                <th scope="col" className="py-1 pr-3 font-medium">
                  {t("themeStudioReportRole")}
                </th>
                <th scope="col" className="py-1 pr-3 font-medium">
                  {t("themeStudioReportBefore")}
                </th>
                <th scope="col" className="py-1 pr-3 font-medium">
                  {t("themeStudioReportAfter")}
                </th>
                <th scope="col" className="py-1 font-medium">
                  {t("themeStudioReportReason")}
                </th>
              </tr>
            </thead>
            <tbody>
              {repairs.map((repair) => (
                <tr key={`${repair.scheme}:${repair.role}`} className="border-t">
                  <td className="py-1 pr-3">
                    {t(repair.scheme === "dark" ? "settingsSchemeDark" : "settingsSchemeLight")}
                  </td>
                  <td className="py-1 pr-3">
                    <code>{repair.role}</code>
                  </td>
                  <td className="py-1 pr-3">
                    <Swatch color={repair.from} />
                  </td>
                  <td className="py-1 pr-3">
                    <Swatch color={repair.to} />
                  </td>
                  <td className="py-1">{reasonText(repair, t)}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </CollapsibleCard>
  );
}

function Swatch({ color }: { color: string }): ReactNode {
  return (
    <span className="inline-flex items-center gap-2">
      <span className="theme-swatch" style={{ background: color }} aria-hidden />
      <code>{color}</code>
    </span>
  );
}
