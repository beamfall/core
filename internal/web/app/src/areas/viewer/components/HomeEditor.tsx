import {
  ChevronDown,
  ChevronUp,
  Copy,
  GripVertical,
  Pencil,
  Plus,
  Sparkles,
  Trash2,
} from "lucide-react";
import { type KeyboardEvent, useEffect, useState } from "react";
import { HOME_SORTS } from "@/areas/viewer/lib/homeShelfLabels";
import { Button } from "@/components/ui/button";
import { Segmented } from "@/components/ui/segmented";
import { NativeSelect } from "@/components/ui/select";
import { Switch } from "@/components/ui/switch";
import type {
  HomeConfigInfo,
  HomeFilterSchemaInfo,
  HomeShelf,
  SmartRuleGroup,
} from "@/lib/graphql/types";
import {
  fetchHomeConfig,
  fetchHomeFilterSchema,
  resetDefaultHomeTemplate,
  resetHomeConfig,
  saveDefaultHomeTemplate,
  saveHomeConfig,
} from "@/lib/graphql/viewer";
import { useT } from "@/lib/i18n";
import { HomeAddShelfDialog } from "./HomeAddShelfDialog";
import { HomeShelfInspector } from "./HomeShelfInspector";

interface HomeEditorProps {
  /**
   * Called after a save or reset lands, so the caller can re-read the Home it
   * shows. Use the in-epoch manifest refresh, not a session reload, which
   * would unmount the player.
   */
  onSaved: () => void;
  onClose: () => void;
}

const EMPTY_SCHEMA: HomeFilterSchemaInfo = {
  libraries: [],
  fields: [],
  pinnables: { collections: [], smartCollections: [], savedFilters: [] },
};

const SOURCE_BADGES = {
  rules: "homeStudioBadgeSmart",
  collection: "homeStudioBadgePinned",
  playlist: "homeStudioBadgePinned",
  "saved-filter": "homeStudioBadgeFilter",
  library: "homeStudioBadgeLibrary",
  entity: "homeStudioBadgeTag",
} as const;

function countRules(group?: SmartRuleGroup): number {
  if (!group) return 0;
  let count = 0;
  for (const cond of group.conditions) {
    if (cond.group) count += countRules(cond.group);
    else count += 1;
  }
  return count;
}

function summarizeShelf(
  shelf: HomeShelf,
  schema: HomeFilterSchemaInfo,
  t: ReturnType<typeof useT>,
): string {
  const parts: string[] = [];
  const libs = shelf.source.libraryIDs ?? [];
  parts.push(
    libs.length === 0
      ? t("homeStudioAllLibraries")
      : libs.map((id) => schema.libraries.find((l) => l.id === id)?.title ?? id).join(", "),
  );
  const ruleCount = countRules(shelf.source.rules);
  if (ruleCount > 0) parts.push(t("homeStudioRuleCount", { count: ruleCount }));
  const sortBy = shelf.source.sort?.by;
  if (sortBy) {
    const sort = HOME_SORTS.find((option) => option.value === sortBy);
    parts.push(t("homeStudioSortedBy", { field: sort ? t(sort.label) : sortBy }));
  }
  parts.push(
    t(
      shelf.display.style === "shelf"
        ? "homeShelfStyleRail"
        : shelf.display.style === "grid"
          ? "homeShelfStyleGrid"
          : "homeShelfStyleList",
    ),
    t("homeStudioItemLimit", { count: shelf.display.limit }),
  );
  return parts.join(" · ");
}

export function HomeEditor({ onSaved, onClose }: HomeEditorProps) {
  const t = useT();
  const [templateMode, setTemplateMode] = useState(false);
  const [config, setConfig] = useState<HomeConfigInfo | null>(null);
  const [schema, setSchema] = useState<HomeFilterSchemaInfo>(EMPTY_SCHEMA);
  const [dragging, setDragging] = useState<string | null>(null);
  const [editingShelfID, setEditingShelfID] = useState<string | null>(null);
  const [showAddDialog, setShowAddDialog] = useState(false);
  const [saving, setSaving] = useState(false);
  const [failed, setFailed] = useState(false);

  useEffect(() => {
    const controller = new AbortController();
    setConfig(null);
    setFailed(false);
    Promise.all([
      fetchHomeConfig(templateMode, controller.signal),
      fetchHomeFilterSchema(undefined, controller.signal).catch(() => EMPTY_SCHEMA),
    ]).then(
      ([cfg, sch]) => {
        if (controller.signal.aborted) return;
        setConfig(cfg);
        setSchema(sch);
      },
      () => {
        if (!controller.signal.aborted) setFailed(true);
      },
    );
    return () => controller.abort();
  }, [templateMode]);

  const shelves = config?.shelves ?? null;

  function updateShelves(next: HomeShelf[]) {
    if (!config) return;
    setConfig({ ...config, shelves: next });
  }

  function move(from: number, to: number) {
    if (!shelves || saving || to < 0 || to >= shelves.length || from === to) return;
    const next = [...shelves];
    const [shelf] = next.splice(from, 1);
    next.splice(to, 0, shelf);
    updateShelves(next);
  }

  function toggle(id: string, visible: boolean) {
    if (!shelves || saving) return;
    updateShelves(shelves.map((s) => (s.id === id ? { ...s, hidden: !visible } : s)));
  }

  function duplicateShelf(shelf: HomeShelf) {
    if (!shelves || saving) return;
    const copy: HomeShelf = {
      ...structuredClone(shelf),
      id: "hs_" + Math.random().toString(16).slice(2, 14),
      title: t("homeStudioCopyName", { name: shelf.title }),
    };
    const idx = shelves.findIndex((s) => s.id === shelf.id);
    const next = [...shelves];
    next.splice(idx + 1, 0, copy);
    updateShelves(next);
  }

  function removeShelf(id: string) {
    if (!shelves || saving) return;
    updateShelves(shelves.filter((s) => s.id !== id));
  }

  async function commit(write: () => Promise<unknown>) {
    setSaving(true);
    setFailed(false);
    try {
      await write();
      onSaved();
      onClose();
    } catch {
      setFailed(true);
    } finally {
      setSaving(false);
    }
  }

  function save() {
    if (!config) return;
    const payload = { version: 1, hero: config.hero, shelves: config.shelves };
    void commit(() => (templateMode ? saveDefaultHomeTemplate(payload) : saveHomeConfig(payload)));
  }

  function reset() {
    void commit(() => (templateMode ? resetDefaultHomeTemplate() : resetHomeConfig()));
  }

  function onRowKeyDown(event: KeyboardEvent, index: number) {
    if (!event.altKey) return;
    if (event.key === "ArrowUp") {
      event.preventDefault();
      move(index, index - 1);
    } else if (event.key === "ArrowDown") {
      event.preventDefault();
      move(index, index + 1);
    }
  }

  const editingShelf =
    editingShelfID === "__hero__" && config
      ? {
          id: "__hero__",
          title: t("homeHeroTitle"),
          hidden: false,
          hideWhenEmpty: false,
          display: { style: "shelf" as const, artworkSlot: "landscape" as const, limit: 4 },
          source: config.hero.source ?? { type: "builtin" as const, builtinKind: "recently-added" },
        }
      : (shelves?.find((s) => s.id === editingShelfID) ?? null);

  return (
    <section aria-labelledby="home-editor-title" className="flex max-w-3xl flex-col gap-6">
      <div className="flex flex-wrap items-start justify-between gap-4">
        <div className="space-y-1">
          <h2 id="home-editor-title" className="text-xl font-semibold tracking-tight">
            {t("homeStudioTitle")}
          </h2>
          <p className="text-sm text-[var(--text-secondary)]">{t("homeStudioHelp")}</p>
        </div>

        {config?.canEditTemplate && (
          <Segmented
            label={t("homeStudioScope")}
            value={templateMode ? "template" : "mine"}
            options={[
              { value: "mine", label: t("homeScopeMine") },
              { value: "template", label: t("homeScopeTemplate") },
            ]}
            onChange={(scope) => setTemplateMode(scope === "template")}
            disabled={saving}
          />
        )}
      </div>

      {failed && (
        <p role="alert" className="text-sm text-destructive">
          {t("homeEditFailed")}
        </p>
      )}

      {config === null ? (
        !failed && <p aria-busy="true">{t("loading")}</p>
      ) : (
        <div className="flex flex-col gap-5">
          {/* Hero Banner Card */}
          <div className="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-[var(--border-hairline)] bg-[var(--bg-surface)] px-4 py-3.5">
            <div className="flex items-center gap-3">
              <div className="rounded-lg bg-primary/10 p-2 text-primary">
                <Sparkles className="size-4" aria-hidden />
              </div>
              <div>
                <div className="text-sm font-medium">{t("homeHeroTitle")}</div>
                <div className="text-xs text-[var(--text-muted)]">
                  {!config.hero.enabled
                    ? t("homeStudioHidden")
                    : config.hero.mode === "shelf"
                      ? t("homeHeroModeShelf")
                      : t("homeHeroModeAuto")}
                </div>
              </div>
            </div>
            <div className="flex flex-wrap items-center gap-2.5">
              {config.hero.enabled && (
                <>
                  <NativeSelect
                    aria-label={t("homeHeroModeLabel")}
                    size="sm"
                    value={config.hero.mode}
                    disabled={saving}
                    onChange={(e) => {
                      const mode = e.target.value as "auto" | "shelf";
                      setConfig({
                        ...config,
                        hero: {
                          ...config.hero,
                          mode,
                          source:
                            mode === "shelf"
                              ? (config.hero.source ?? {
                                  type: "builtin",
                                  builtinKind: "recently-added",
                                })
                              : config.hero.source,
                        },
                      });
                    }}
                    className="rounded-lg px-2.5 text-xs"
                  >
                    <option value="auto">{t("homeHeroModeAuto")}</option>
                    <option value="shelf">{t("homeHeroModeShelf")}</option>
                  </NativeSelect>
                  {config.hero.mode === "shelf" && (
                    <Button
                      type="button"
                      variant="outline"
                      size="sm"
                      disabled={saving}
                      onClick={() => setEditingShelfID("__hero__")}
                    >
                      <Pencil className="mr-1.5 size-3.5" aria-hidden />
                      {t("homeHeroEditSource")}
                    </Button>
                  )}
                </>
              )}
              <Switch
                checked={config.hero.enabled}
                disabled={saving}
                aria-label={t("homeHeroShow")}
                onCheckedChange={(enabled) =>
                  setConfig({
                    ...config,
                    hero: { ...config.hero, enabled },
                  })
                }
              />
            </div>
          </div>

          {/* Shelves Section */}
          <div className="flex flex-col gap-2.5">
            <div className="flex items-center justify-between px-1">
              <span className="text-xs font-medium uppercase tracking-wider text-[var(--text-muted)]">
                {t("homeStudioShelfCount", { count: config.shelves.length })}
              </span>
              <Button
                type="button"
                variant="outline"
                size="sm"
                disabled={saving}
                onClick={() => setShowAddDialog(true)}
              >
                <Plus className="mr-1.5 size-3.5" aria-hidden />
                {t("homeAddShelf")}
              </Button>
            </div>

            <ul className="flex flex-col gap-2">
              {config.shelves.map((shelf, index) => {
                const name = shelf.title || shelf.id;
                const badge =
                  shelf.source.type in SOURCE_BADGES
                    ? SOURCE_BADGES[shelf.source.type as keyof typeof SOURCE_BADGES]
                    : null;
                return (
                  <li
                    key={shelf.id}
                    data-section-id={shelf.id}
                    className={
                      "flex flex-wrap items-center gap-x-3 gap-y-2 rounded-xl border border-[var(--border-hairline)] bg-[var(--bg-surface)] px-3.5 py-3 transition-colors hover:bg-[var(--bg-raised)]" +
                      (shelf.hidden ? " opacity-50" : "") +
                      (dragging === shelf.id ? " ring-2 ring-primary" : "")
                    }
                    draggable={!saving}
                    onDragStart={(event) => {
                      setDragging(shelf.id);
                      event.dataTransfer?.setData("text/plain", shelf.id);
                      if (event.dataTransfer) event.dataTransfer.effectAllowed = "move";
                    }}
                    onDragOver={(event) => {
                      if (dragging) event.preventDefault();
                    }}
                    onDrop={(event) => {
                      event.preventDefault();
                      if (dragging)
                        move(
                          config.shelves.findIndex((s) => s.id === dragging),
                          index,
                        );
                      setDragging(null);
                    }}
                    onDragEnd={() => setDragging(null)}
                    onKeyDown={(event) => onRowKeyDown(event, index)}
                  >
                    <GripVertical
                      aria-hidden
                      className="size-4 shrink-0 cursor-grab text-[var(--text-muted)]"
                    />
                    <div className="min-w-[12rem] flex-1">
                      <div className="flex items-center gap-2">
                        <span className="truncate text-sm font-medium" title={name}>
                          {name}
                        </span>
                        {badge && (
                          <span className="shrink-0 rounded-md bg-primary/10 px-1.5 py-0.5 text-xs font-medium text-primary">
                            {t(badge)}
                          </span>
                        )}
                      </div>
                      <p className="break-words text-xs text-[var(--text-muted)]">
                        {summarizeShelf(shelf, schema, t)}
                      </p>
                    </div>
                    <Switch
                      checked={!shelf.hidden}
                      disabled={saving}
                      aria-label={t("homeEditVisible", { name })}
                      onCheckedChange={(visible) => toggle(shelf.id, visible)}
                    />
                    <div className="ms-auto flex items-center gap-0.5 text-[var(--text-muted)]">
                      <Button
                        type="button"
                        variant="ghost"
                        size="icon-sm"
                        aria-label={t("homeEditShelf", { name })}
                        disabled={saving}
                        onClick={() => setEditingShelfID(shelf.id)}
                      >
                        <Pencil aria-hidden />
                      </Button>
                      <Button
                        type="button"
                        variant="ghost"
                        size="icon-sm"
                        aria-label={t("homeDuplicateShelf", { name })}
                        disabled={saving}
                        onClick={() => duplicateShelf(shelf)}
                      >
                        <Copy aria-hidden />
                      </Button>
                      <Button
                        type="button"
                        variant="ghost"
                        size="icon-sm"
                        aria-label={t("homeDeleteShelf", { name })}
                        disabled={saving}
                        onClick={() => removeShelf(shelf.id)}
                      >
                        <Trash2 aria-hidden />
                      </Button>
                      <Button
                        type="button"
                        variant="ghost"
                        size="icon-sm"
                        aria-label={t("homeEditMoveUp", { name })}
                        disabled={saving || index === 0}
                        onClick={() => move(index, index - 1)}
                      >
                        <ChevronUp aria-hidden />
                      </Button>
                      <Button
                        type="button"
                        variant="ghost"
                        size="icon-sm"
                        aria-label={t("homeEditMoveDown", { name })}
                        disabled={saving || index === config.shelves.length - 1}
                        onClick={() => move(index, index + 1)}
                      >
                        <ChevronDown aria-hidden />
                      </Button>
                    </div>
                  </li>
                );
              })}
            </ul>
          </div>
        </div>
      )}

      <div className="flex flex-wrap items-center gap-2 border-t border-[var(--border-hairline)] pt-4">
        <Button disabled={saving || config === null} onClick={save}>
          {t("homeEditSave")}
        </Button>
        <Button variant="outline" disabled={saving} onClick={onClose}>
          {t("homeEditCancel")}
        </Button>
        <Button
          variant="ghost"
          className="ml-auto text-[var(--text-secondary)]"
          disabled={saving}
          onClick={reset}
        >
          {t("homeEditReset")}
        </Button>
      </div>

      {showAddDialog && config && (
        <HomeAddShelfDialog
          schema={schema}
          onClose={() => setShowAddDialog(false)}
          onAddShelves={(added, openInspector) => {
            updateShelves([...config.shelves, ...added]);
            setShowAddDialog(false);
            if (openInspector && added[0]) {
              setEditingShelfID(added[0].id);
            }
          }}
        />
      )}

      {editingShelf && config && (
        <HomeShelfInspector
          shelf={editingShelf}
          schema={schema}
          onCancel={() => setEditingShelfID(null)}
          onApply={(updated) => {
            if (updated.id === "__hero__") {
              setConfig({
                ...config,
                hero: { ...config.hero, mode: "shelf", source: updated.source },
              });
            } else {
              updateShelves(config.shelves.map((s) => (s.id === updated.id ? updated : s)));
            }
            setEditingShelfID(null);
          }}
        />
      )}
    </section>
  );
}
