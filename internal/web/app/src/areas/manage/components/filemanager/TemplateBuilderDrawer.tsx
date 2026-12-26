import { SlidersHorizontal, Sparkles, Wand2, X } from "lucide-react";
import { type ReactNode, useEffect, useMemo, useState } from "react";
import { StatusBadge } from "@/components/beamfall/workbench";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Dialog, DialogContent } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { Switch } from "@/components/ui/switch";
import type {
  FileManagementSpec,
  FileManagementTokenInfo,
  MediaManagerItemInfo,
  ParsedFilenameRowInfo,
  ParseFilenamesPreviewInfo,
} from "@/lib/graphql";
import { useT } from "@/lib/i18n";
import type { StringKey } from "@/strings";
import {
  type CaseTransform,
  DEFAULT_PATTERN,
  MAX_PAD,
  previewRenames,
  RENAME_PRESETS,
  type RenamePattern,
  validatePatternRegex,
} from "../../lib/renamePattern";

export type TemplateDrawerTab = "tag-to-file" | "file-to-tag" | "find-replace";

/** A server preview, and the items it was asked for. */
export type ParsePreview = ParseFilenamesPreviewInfo & { requested: MediaManagerItemInfo[] };

export interface TemplateBuilderDrawerProps {
  open: boolean;
  onClose: () => void;
  initialTab?: TemplateDrawerTab;
  selectedItems: MediaManagerItemInfo[];
  fileManagementSpec?: FileManagementSpec | null;
  parsePreview?: ParsePreview | null;
  busy?: boolean;
  onPreviewOrganize: (opts: {
    template: string;
    organizeSubfolders: boolean;
  }) => void | Promise<void>;
  onPreviewParse?: (mask: string) => void | Promise<void>;
  onApplyParse: (opts: { mask: string; lockOnApply: boolean }) => void | Promise<void>;
  onPreviewFindReplace: (renames: Array<{ path: string; name: string }>) => void | Promise<void>;
  /** A dialog that opens over the drawer: nested here so using it does not dismiss the drawer. */
  children?: ReactNode;
}

const DEFAULT_TOKENS: Array<{ token: string; label: StringKey }> = [
  { token: "{media.title}", label: "templateTokenTitle" },
  { token: "{media.year}", label: "itemMetadataYear" },
  { token: "{media.sortTitle}", label: "templateTokenSortTitle" },
  { token: "{rel.parent.title}", label: "templateTokenParent" },
  { token: "|pad:2", label: "templateTokenPad" },
  { token: "??", label: "templateTokenFallback" },
];

// No "{ignore}": the server has no discard token and would write a field with that name.
const FALLBACK_MASK_TOKENS = ["{media.title}", "{media.year}", "{media.sortTitle}"];

function splitExt(name: string): [string, string] {
  const dot = name.lastIndexOf(".");
  if (dot <= 0) return [name, ""];
  return [name.slice(0, dot), name.slice(dot)];
}

/** Lightweight client-side preview for the 3-item live sample in Tab 1. */
function renderSampleTemplate(template: string, item: MediaManagerItemInfo): string {
  const [, ext] = splitExt(item.fileName || `${item.title}.mkv`);
  let out = template
    .replaceAll("{media.title}", item.title || "Untitled")
    .replaceAll("{title}", item.title || "Untitled")
    .replaceAll("{media.sortTitle}", item.sortTitle || item.title || "Untitled")
    .replaceAll("{sortTitle}", item.sortTitle || item.title || "Untitled")
    .replaceAll("{media.year}", item.year > 0 ? String(item.year) : "")
    .replaceAll("{year}", item.year > 0 ? String(item.year) : "")
    .replaceAll("{media.kind}", item.kind || "media")
    .replaceAll("{kind}", item.kind || "media")
    .replaceAll("{media.mediaClass}", item.mediaClass || "media")
    .replaceAll("{mediaClass}", item.mediaClass || "media");

  // Strip optional brackets whose inner value is empty or whitespace.
  out = out.replace(/\[\s*\(\s*\)\s*\]/g, "").replace(/\[([^\]]*)\]/g, (_, inner: string) => {
    const trimmed = inner.trim();
    return trimmed === "()" || trimmed === "-" || trimmed === "" ? "" : inner;
  });

  out = out.replace(/\s+/g, " ").trim();
  return `${out || item.title || "file"}${ext}`;
}

function escapeRegExp(text: string): string {
  return text.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
}

const MASK_TOKEN = /\{([a-zA-Z0-9_.-]+)(?::([^}]*))?\}/g;

/** Why the server would refuse the mask (compileFilenameMask), or null. Names compare exactly. */
function maskProblem(mask: string): { key: StringKey; token: string } | null {
  const seen = new Set<string>();
  for (const [, name] of mask.matchAll(MASK_TOKEN)) {
    if (seen.has(name)) return { key: "templateReasonRepeatedToken", token: `{${name}}` };
    seen.add(name);
  }
  return seen.size === 0 ? { key: "templateReasonNoToken", token: "" } : null;
}

/**
 * Lightweight client-side reverse mask preview when server preview hasn't arrived yet. Not for
 * masks with "/": the server matches those below the library root, which the client may not know.
 */
function computeLocalParsePreview(
  mask: string,
  items: MediaManagerItemInfo[],
  t: (key: StringKey) => string,
): ParsedFilenameRowInfo[] {
  const tokenNames: string[] = [];
  // The same tokens and digit rules as the server's mask (compileFilenameMask). Only the text
  // between tokens is escaped: a token name may itself contain a dot.
  let patternStr = "";
  let last = 0;
  for (const match of mask.trim().matchAll(MASK_TOKEN)) {
    const [token, name, format = ""] = match;
    patternStr += escapeRegExp(mask.trim().slice(last, match.index));
    last = match.index + token.length;
    tokenNames.push(name);
    const field = name.replace(/^media\./, "").toLowerCase();
    if (field === "year") patternStr += "(\\d{4})";
    else if (field === "sequence" || field === "index" || /\d/.test(format)) patternStr += "(\\d+)";
    else patternStr += "(.+?)";
  }
  patternStr += escapeRegExp(mask.trim().slice(last));

  const regex = new RegExp(`^${patternStr}$`);

  return items.slice(0, 5).map((item) => {
    const [stem] = splitExt(item.fileName || item.title);
    const match = stem.match(regex);
    if (!match) {
      return {
        mediaID: item.id,
        fileName: item.fileName,
        filePath: item.filePath,
        matched: false,
        ambiguous: false,
        reason: t("templateReasonNoMatch"),
        fields: [],
      };
    }
    const fields = tokenNames.map((name, idx) => ({
      field: name,
      value: (match[idx + 1] ?? "").trim(),
    }));
    const ambiguous = fields.some((f) => f.value.includes(" - ") || f.value.length === 0);
    return {
      mediaID: item.id,
      fileName: item.fileName,
      filePath: item.filePath,
      matched: true,
      ambiguous,
      reason: ambiguous ? t("templateReasonAmbiguous") : undefined,
      fields,
    };
  });
}

export function TemplateBuilderDrawer({
  open,
  onClose,
  initialTab = "tag-to-file",
  selectedItems,
  fileManagementSpec,
  parsePreview,
  busy = false,
  onPreviewOrganize,
  onPreviewParse,
  onApplyParse,
  onPreviewFindReplace,
  children,
}: TemplateBuilderDrawerProps) {
  const t = useT();
  const [tab, setTab] = useState<TemplateDrawerTab>(initialTab);

  // Tab 1: Tag -> Filename / Organize
  const presets = fileManagementSpec?.presets ?? [];
  const tokens: FileManagementTokenInfo[] =
    fileManagementSpec?.tokens && fileManagementSpec.tokens.length > 0
      ? fileManagementSpec.tokens
      : DEFAULT_TOKENS.map(({ token, label }) => ({ token, label: t(label) }));
  const [selectedPresetID, setSelectedPresetID] = useState(presets[0]?.id ?? "");
  const [template, setTemplate] = useState(
    presets[0]?.template ?? "{media.title} [({media.year})]",
  );
  const [organizeSubfolders, setOrganizeSubfolders] = useState(
    Boolean(presets[0]?.folderUnit ?? false),
  );
  const previewTemplate = (
    organizeSubfolders ? template : template.slice(template.lastIndexOf("/") + 1)
  ).trim();

  // Tab 2: Filename -> Tag
  const [mask, setMask] = useState("{title} ({year})");
  const [lockOnApply, setLockOnApply] = useState(true);

  // Tab 3: Find / Replace & Sequence
  const [pattern, setPattern] = useState<RenamePattern>(DEFAULT_PATTERN);

  useEffect(() => {
    setTab(initialTab);
  }, [initialTab]);

  const sampleItems = useMemo(() => selectedItems.slice(0, 3), [selectedItems]);

  const serverPreviewed =
    parsePreview?.mask === mask.trim() &&
    parsePreview.requested.length === selectedItems.length &&
    parsePreview.requested.every(
      (item, i) => item.id === selectedItems[i].id && item.filePath === selectedItems[i].filePath,
    );
  const maskError = useMemo(() => maskProblem(mask), [mask]);
  const needsServerPreview = mask.includes("/") && !serverPreviewed;

  const localParseRows = useMemo(() => {
    if (maskError) return [];
    if (serverPreviewed && parsePreview) return parsePreview.rows;
    return needsServerPreview ? [] : computeLocalParsePreview(mask, selectedItems, t);
  }, [maskError, serverPreviewed, needsServerPreview, parsePreview, mask, selectedItems, t]);

  const regexError = useMemo(() => validatePatternRegex(pattern), [pattern]);
  const findReplacePreviews = useMemo(
    () =>
      previewRenames(
        selectedItems.map((it) => ({ path: it.filePath, name: it.fileName })),
        pattern,
      ),
    [selectedItems, pattern],
  );

  const changedFindReplace = useMemo(
    () => findReplacePreviews.filter((r) => r.changed),
    [findReplacePreviews],
  );

  const handlePresetChange = (presetID: string) => {
    setSelectedPresetID(presetID);
    const found = presets.find((p) => p.id === presetID);
    if (found) {
      setTemplate(found.template);
      if (typeof found.folderUnit === "boolean") {
        setOrganizeSubfolders(found.folderUnit);
      }
    }
  };

  return (
    <Dialog
      open={open}
      onOpenChange={(next) => {
        if (!next) onClose();
      }}
    >
      <DialogContent
        data-testid="template-builder-drawer"
        aria-label={t("templateDrawerLabel")}
        showCloseButton={false}
        className="top-0 left-auto end-0 flex h-full max-w-xl translate-x-0 translate-y-0 flex-col gap-0 rounded-none border-0 border-s bg-background p-0 sm:max-w-xl"
      >
        {/* Header */}
        <div className="flex items-center justify-between border-b px-4 py-3">
          <div className="space-y-0.5">
            <h2 className="text-sm font-semibold">{t("templateDrawerTitle")}</h2>
            <p className="text-xs text-muted-foreground">
              {t("templateSelected", { count: selectedItems.length })}
            </p>
          </div>
          <Button
            type="button"
            variant="ghost"
            size="icon-sm"
            aria-label={t("templateClose")}
            onClick={onClose}
          >
            <X className="h-4 w-4" />
          </Button>
        </div>

        {/* Tab Bar */}
        <div className="flex flex-wrap gap-1 border-b px-4 py-2" role="tablist">
          <Button
            type="button"
            role="tab"
            size="sm"
            aria-selected={tab === "tag-to-file"}
            variant={tab === "tag-to-file" ? "default" : "outline"}
            onClick={() => setTab("tag-to-file")}
          >
            <Sparkles className="mr-1 h-3.5 w-3.5" />
            {t("templateTabOrganize")}
          </Button>
          <Button
            type="button"
            role="tab"
            size="sm"
            aria-selected={tab === "file-to-tag"}
            variant={tab === "file-to-tag" ? "default" : "outline"}
            onClick={() => setTab("file-to-tag")}
          >
            <Wand2 className="mr-1 h-3.5 w-3.5" />
            {t("templateTabParse")}
          </Button>
          <Button
            type="button"
            role="tab"
            size="sm"
            aria-selected={tab === "find-replace"}
            variant={tab === "find-replace" ? "default" : "outline"}
            onClick={() => setTab("find-replace")}
          >
            <SlidersHorizontal className="mr-1 h-3.5 w-3.5" />
            {t("templateTabReplace")}
          </Button>
        </div>

        {/* Body */}
        <div className="flex-1 space-y-4 overflow-y-auto p-4 text-xs">
          {tab === "tag-to-file" && (
            <div className="space-y-4" data-testid="drawer-tab-tag-to-file">
              {presets.length > 0 && (
                <div className="space-y-1">
                  <Label htmlFor="tpl-preset">{t("templatePreset")}</Label>
                  <Select value={selectedPresetID} onValueChange={handlePresetChange}>
                    <SelectTrigger id="tpl-preset" className="h-8 text-xs">
                      <SelectValue placeholder={t("templatePresetChoose")} />
                    </SelectTrigger>
                    <SelectContent>
                      {presets.map((preset) => (
                        <SelectItem key={preset.id} value={preset.id}>
                          {preset.label}
                        </SelectItem>
                      ))}
                    </SelectContent>
                  </Select>
                </div>
              )}

              <div className="space-y-1">
                <Label htmlFor="tpl-expression">{t("templateExpression")}</Label>
                <Input
                  id="tpl-expression"
                  value={template}
                  onChange={(e) => setTemplate(e.target.value)}
                  className="font-mono text-xs"
                />
              </div>

              <div className="space-y-1.5">
                <span className="font-semibold text-muted-foreground">
                  {t("templateInsertToken")}
                </span>
                <div className="flex flex-wrap gap-1">
                  {tokens.map((tok) => (
                    <Button
                      key={tok.token}
                      type="button"
                      size="sm"
                      variant="outline"
                      data-testid={`token-chip-${tok.token}`}
                      onClick={() => setTemplate((prev) => `${prev}${prev ? " " : ""}${tok.token}`)}
                      className="h-6 px-2 font-mono text-xs"
                    >
                      {tok.label}
                    </Button>
                  ))}
                </div>
              </div>

              <label className="flex items-center justify-between rounded border px-3 py-2">
                <span className="font-medium">
                  {organizeSubfolders ? t("templateSubfolders") : t("templateInPlace")}
                </span>
                <Switch
                  aria-label={t("templateSubfolders")}
                  checked={organizeSubfolders}
                  onCheckedChange={setOrganizeSubfolders}
                />
              </label>

              <div className="space-y-1.5" data-testid="tag-to-file-sample-preview">
                <span className="font-semibold text-muted-foreground">
                  {t("templateSample", { shown: sampleItems.length, total: selectedItems.length })}
                </span>
                {sampleItems.length === 0 ? (
                  <p className="text-muted-foreground">{t("templateSampleEmpty")}</p>
                ) : (
                  <div className="space-y-1.5 rounded border p-2">
                    {sampleItems.map((item) => (
                      <div
                        key={item.id}
                        className="space-y-0.5 border-b pb-1.5 last:border-b-0 last:pb-0"
                      >
                        <div className="break-all font-mono text-muted-foreground">
                          {item.fileName}
                        </div>
                        <div className="break-all font-mono font-medium">
                          → {previewTemplate && renderSampleTemplate(previewTemplate, item)}
                        </div>
                      </div>
                    ))}
                  </div>
                )}
              </div>

              <div className="flex justify-end gap-2 pt-2">
                <Button type="button" variant="outline" size="sm" onClick={onClose}>
                  {t("cancel")}
                </Button>
                <Button
                  type="button"
                  size="sm"
                  disabled={busy || !previewTemplate || selectedItems.length === 0}
                  onClick={() =>
                    void onPreviewOrganize({
                      template: previewTemplate,
                      organizeSubfolders,
                    })
                  }
                >
                  {t("templatePreviewPlan")}
                </Button>
              </div>
            </div>
          )}

          {tab === "file-to-tag" && (
            <div className="space-y-4" data-testid="drawer-tab-file-to-tag">
              <div className="space-y-1">
                <Label htmlFor="parse-mask-input">{t("templateMask")}</Label>
                <div className="flex gap-2">
                  <Input
                    id="parse-mask-input"
                    value={mask}
                    aria-invalid={maskError !== null}
                    aria-describedby={maskError ? "parse-mask-error" : undefined}
                    onChange={(e) => setMask(e.target.value)}
                    className="font-mono text-xs"
                  />
                  {onPreviewParse && (
                    <Button
                      type="button"
                      size="sm"
                      variant="outline"
                      disabled={busy || maskError !== null}
                      onClick={() => void onPreviewParse(mask.trim())}
                    >
                      {t("refresh")}
                    </Button>
                  )}
                </div>
                {maskError && (
                  <p id="parse-mask-error" role="alert" className="text-xs text-destructive">
                    {t(maskError.key, { token: maskError.token })}
                  </p>
                )}
              </div>

              <div className="flex flex-wrap gap-1">
                {(fileManagementSpec?.tokens && fileManagementSpec.tokens.length > 0
                  ? fileManagementSpec.tokens
                      .map((info) => info.token)
                      .filter((token) => token.startsWith("{"))
                  : FALLBACK_MASK_TOKENS
                ).map((tok) => (
                  <Button
                    key={tok}
                    type="button"
                    size="sm"
                    variant="outline"
                    onClick={() => setMask((prev) => `${prev}${prev ? " " : ""}${tok}`)}
                    className="h-6 px-2 font-mono text-xs"
                  >
                    {tok}
                  </Button>
                ))}
              </div>

              <label className="flex items-center gap-2">
                <Checkbox
                  checked={lockOnApply}
                  onCheckedChange={(v) => setLockOnApply(Boolean(v))}
                />
                <span>{t("templateLockParsed")}</span>
              </label>

              <div className="space-y-1.5" data-testid="file-to-tag-preview">
                <span className="font-semibold text-muted-foreground">
                  {t("templateParsedPreview")}
                </span>
                {maskError ? null : needsServerPreview ? (
                  <p className="text-muted-foreground">
                    {t("templateFolderMask", { action: t("refresh") })}
                  </p>
                ) : localParseRows.length === 0 ? (
                  <p className="text-muted-foreground">{t("templateParsedEmpty")}</p>
                ) : (
                  <div className="space-y-1.5">
                    {localParseRows.map((row) => (
                      <div
                        key={row.mediaID}
                        data-testid={`parse-row-${row.mediaID}`}
                        data-status={
                          !row.matched ? "unmatched" : row.ambiguous ? "ambiguous" : "matched"
                        }
                        className={`space-y-1 rounded border p-2 ${
                          !row.matched
                            ? "border-[var(--state-danger)] bg-[var(--state-danger)]/10"
                            : row.ambiguous
                              ? "border-[var(--state-warn)] bg-[var(--state-warn)]/10"
                              : ""
                        }`}
                      >
                        <div className="flex items-center justify-between gap-2">
                          <span className="break-all font-mono">{row.fileName}</span>
                          {!row.matched ? (
                            <StatusBadge state="red">{t("templateUnmatched")}</StatusBadge>
                          ) : row.ambiguous ? (
                            <StatusBadge state="amber">{t("templateAmbiguous")}</StatusBadge>
                          ) : (
                            <StatusBadge state="green">{t("templateMatched")}</StatusBadge>
                          )}
                        </div>
                        {row.reason && (
                          <p className="text-xs text-muted-foreground">{row.reason}</p>
                        )}
                        {row.fields.length > 0 && (
                          <div className="flex flex-wrap gap-1.5">
                            {row.fields.map((f) => (
                              <StatusBadge key={f.field} state="neutral">
                                {f.field}: {f.value}
                              </StatusBadge>
                            ))}
                          </div>
                        )}
                      </div>
                    ))}
                  </div>
                )}
              </div>

              <div className="flex justify-end gap-2 pt-2">
                <Button type="button" variant="outline" size="sm" onClick={onClose}>
                  {t("cancel")}
                </Button>
                <Button
                  type="button"
                  size="sm"
                  disabled={
                    busy || maskError !== null || selectedItems.length === 0 || needsServerPreview
                  }
                  onClick={() => void onApplyParse({ mask: mask.trim(), lockOnApply })}
                >
                  {t("templateApplyParsed")}
                </Button>
              </div>
            </div>
          )}

          {tab === "find-replace" && (
            <div className="space-y-4" data-testid="drawer-tab-find-replace">
              <div className="flex flex-wrap gap-1">
                {RENAME_PRESETS.map((preset) => (
                  <Button
                    key={preset.id}
                    type="button"
                    size="sm"
                    variant="outline"
                    onClick={() => setPattern(preset.pattern)}
                    className="h-6 px-2 text-xs"
                  >
                    {t(preset.labelKey)}
                  </Button>
                ))}
              </div>

              <div className="grid grid-cols-2 gap-2">
                <div className="space-y-1">
                  <Label htmlFor="fr-find">{t("renameFindLabel")}</Label>
                  <Input
                    id="fr-find"
                    aria-invalid={regexError !== null || undefined}
                    aria-describedby={regexError !== null ? "fr-find-error" : undefined}
                    value={pattern.find}
                    onChange={(e) => setPattern((p) => ({ ...p, find: e.target.value }))}
                    className="h-8 text-xs"
                  />
                  {regexError !== null && (
                    <p id="fr-find-error" role="alert" className="text-xs text-destructive">
                      {t("renameInvalidRegex", { error: regexError })}
                    </p>
                  )}
                </div>
                <div className="space-y-1">
                  <Label htmlFor="fr-replace">{t("renameReplaceLabel")}</Label>
                  <Input
                    id="fr-replace"
                    value={pattern.replace}
                    onChange={(e) => setPattern((p) => ({ ...p, replace: e.target.value }))}
                    className="h-8 text-xs"
                  />
                </div>
                <div className="space-y-1">
                  <Label htmlFor="fr-prefix">{t("templatePrefix")}</Label>
                  <Input
                    id="fr-prefix"
                    value={pattern.prefix}
                    placeholder={t("templatePrefixExample", { n: "{n}" })}
                    onChange={(e) => setPattern((p) => ({ ...p, prefix: e.target.value }))}
                    className="h-8 text-xs"
                  />
                </div>
                <div className="space-y-1">
                  <Label htmlFor="fr-suffix">{t("templateSuffix")}</Label>
                  <Input
                    id="fr-suffix"
                    value={pattern.suffix ?? ""}
                    onChange={(e) => setPattern((p) => ({ ...p, suffix: e.target.value }))}
                    className="h-8 text-xs"
                  />
                </div>
                <div className="space-y-1">
                  <Label htmlFor="fr-start">{t("renameStartAtLabel")}</Label>
                  <Input
                    id="fr-start"
                    type="number"
                    min={0}
                    value={pattern.startAt}
                    onChange={(e) => {
                      const parsed = Number.parseInt(e.target.value, 10);
                      const startAt = Number.isFinite(parsed) ? Math.max(0, parsed) : 0;
                      setPattern((p) => ({ ...p, startAt }));
                    }}
                    className="h-8 text-xs"
                  />
                </div>
                <div className="space-y-1">
                  <Label htmlFor="fr-pad">{t("templateZeroPad")}</Label>
                  <Input
                    id="fr-pad"
                    type="number"
                    min={0}
                    max={MAX_PAD}
                    value={pattern.pad}
                    onChange={(e) => {
                      const parsed = Number.parseInt(e.target.value, 10) || 0;
                      setPattern((p) => ({ ...p, pad: Math.min(MAX_PAD, Math.max(0, parsed)) }));
                    }}
                    className="h-8 text-xs"
                  />
                </div>
              </div>

              <div className="flex flex-wrap items-center gap-3">
                <label className="flex items-center gap-1.5">
                  <Checkbox
                    checked={Boolean(pattern.useRegex)}
                    onCheckedChange={(v) => setPattern((p) => ({ ...p, useRegex: Boolean(v) }))}
                  />
                  <span>{t("templateRegex")}</span>
                </label>
                <label className="flex items-center gap-1.5">
                  <Checkbox
                    checked={Boolean(pattern.dotsToSpaces)}
                    onCheckedChange={(v) => setPattern((p) => ({ ...p, dotsToSpaces: Boolean(v) }))}
                  />
                  <span>{t("renameToggleDotsToSpaces")}</span>
                </label>
                <label className="flex items-center gap-1.5">
                  <Checkbox
                    checked={Boolean(pattern.underscoresToSpaces)}
                    onCheckedChange={(v) =>
                      setPattern((p) => ({ ...p, underscoresToSpaces: Boolean(v) }))
                    }
                  />
                  <span>{t("renameToggleUnderscoresToSpaces")}</span>
                </label>
                <Select
                  value={pattern.caseTransform ?? "keep"}
                  onValueChange={(v) =>
                    setPattern((p) => ({ ...p, caseTransform: v as CaseTransform }))
                  }
                >
                  <SelectTrigger className="h-7 w-28 text-xs" aria-label={t("templateCase")}>
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value="keep">{t("renameCaseKeep")}</SelectItem>
                    <SelectItem value="title">{t("renameCaseTitle")}</SelectItem>
                    <SelectItem value="lower">{t("renameCaseLower")}</SelectItem>
                    <SelectItem value="upper">{t("renameCaseUpper")}</SelectItem>
                  </SelectContent>
                </Select>
              </div>

              <div className="space-y-1.5" data-testid="find-replace-preview">
                <span className="font-semibold text-muted-foreground">
                  {t("templatePreviewChanged", { count: changedFindReplace.length })}
                </span>
                <div className="max-h-48 space-y-1 overflow-y-auto rounded border p-2">
                  {findReplacePreviews.map((row) => (
                    <div key={row.path} className="border-b pb-1 last:border-b-0 last:pb-0">
                      <div className="break-all font-mono text-muted-foreground">{row.oldName}</div>
                      <div
                        className={`break-all font-mono ${
                          row.changed ? "font-medium" : "text-muted-foreground"
                        }`}
                      >
                        → {row.newName}
                      </div>
                    </div>
                  ))}
                </div>
              </div>

              <div className="flex justify-end gap-2 pt-2">
                <Button type="button" variant="outline" size="sm" onClick={onClose}>
                  {t("cancel")}
                </Button>
                <Button
                  type="button"
                  size="sm"
                  disabled={busy || regexError !== null || changedFindReplace.length === 0}
                  onClick={() =>
                    void onPreviewFindReplace(
                      changedFindReplace.map((r) => ({ path: r.path, name: r.newName })),
                    )
                  }
                >
                  {t("templatePreviewPlanCount", { count: changedFindReplace.length })}
                </Button>
              </div>
            </div>
          )}
        </div>
      </DialogContent>
      {children}
    </Dialog>
  );
}
