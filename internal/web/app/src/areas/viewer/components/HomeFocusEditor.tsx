import { ArrowDown, ArrowUp, ChevronDown } from "lucide-react";
import { useEffect, useState } from "react";
import { TimeOfDaySelect } from "@/components/beamfall/workbench";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Input } from "@/components/ui/input";
import { NativeSelect } from "@/components/ui/select";
import { displayString } from "@/lib/display";
import { fetchHomeFocus, saveHomeFocus } from "@/lib/graphql/homeFocus";
import type {
  HomeFocusDestination,
  HomeFocusMode,
  HomeFocusSettings,
  HomeFocusWindow,
} from "@/lib/graphql/types";
import { useDisplayLocale, useT } from "@/lib/i18n";
import { requestManifestRefresh } from "@/lib/manifestRefresh";

type DraftWindow = HomeFocusWindow & { key: string };
type Draft = Omit<HomeFocusSettings, "windows"> & { windows: DraftWindow[] };

function newID(): string {
  return Array.from(crypto.getRandomValues(new Uint8Array(16)), (byte) =>
    byte.toString(16).padStart(2, "0"),
  ).join("");
}

function asDraft(settings: HomeFocusSettings): Draft {
  return { ...settings, windows: settings.windows.map((window) => ({ ...window, key: newID() })) };
}

export function HomeFocusEditor() {
  const t = useT();
  const [opened, setOpened] = useState(false);

  return (
    <details
      className="collapsible-card"
      onToggle={(event) => {
        if (event.currentTarget.open) setOpened(true);
      }}
    >
      <summary className="collapsible-card-summary">
        <span className="collapsible-card-text">
          <h2 className="collapsible-card-title">{t("homeFocusTitle")}</h2>
        </span>
        <ChevronDown className="collapsible-card-chevron" aria-hidden />
      </summary>
      {opened && (
        <div className="collapsible-card-body">
          <FocusEditorForm />
        </div>
      )}
    </details>
  );
}

function FocusEditorForm() {
  const t = useT();
  const locale = useDisplayLocale();
  const [draft, setDraft] = useState<Draft>();
  const [selectedID, setSelectedID] = useState("");
  const [attempt, setAttempt] = useState(0);
  const [loadFailed, setLoadFailed] = useState(false);
  const [saving, setSaving] = useState(false);
  const [saveFailed, setSaveFailed] = useState(false);
  const [saved, setSaved] = useState(false);

  useEffect(() => {
    const controller = new AbortController();
    setLoadFailed(false);
    fetchHomeFocus(controller.signal).then(
      (settings) => {
        if (!controller.signal.aborted) setDraft(asDraft(settings));
      },
      () => {
        if (!controller.signal.aborted) setLoadFailed(true);
      },
    );
    return () => controller.abort();
  }, [attempt]);

  if (loadFailed) {
    return (
      <div className="flex flex-wrap items-center gap-3">
        <p role="alert">{t("homeFocusLoadFailed")}</p>
        <Button variant="outline" onClick={() => setAttempt((current) => current + 1)}>
          {t("homeFocusRetry")}
        </Button>
      </div>
    );
  }
  if (!draft) return <p role="status">{t("loading")}</p>;

  const selected = draft.modes.find((mode) => mode.id === selectedID) ?? draft.modes[0];
  const byID = new Map(draft.sections.map((section) => [section.id, section]));
  const sectionOrder = [...new Set([...(selected?.sectionOrder ?? []), ...byID.keys()])].filter(
    (id) => byID.has(id),
  );

  function update(next: Partial<Draft>) {
    setDraft((current) => current && { ...current, ...next });
    setSaved(false);
    setSaveFailed(false);
  }

  function updateMode(partial: Partial<HomeFocusMode>) {
    if (selected)
      update({
        modes: draft?.modes.map((mode) =>
          mode.id === selected.id ? { ...mode, ...partial } : mode,
        ),
      });
  }

  function addMode(destination?: HomeFocusDestination) {
    if (!draft) return;
    const mode: HomeFocusMode = {
      id: newID(),
      name:
        destination === "listen"
          ? t("homeFocusListening")
          : destination === "watch"
            ? t("homeFocusWatching")
            : t("homeFocusNew"),
      ...(destination ? { destination } : {}),
      sectionOrder:
        destination === "listen"
          ? draft.listeningOrder
          : destination === "watch"
            ? draft.watchingOrder
            : [],
    };
    update({ modes: [...draft.modes, mode] });
    setSelectedID(mode.id);
  }

  function moveSection(index: number, offset: number) {
    const order = sectionOrder.slice();
    const target = index + offset;
    [order[index], order[target]] = [order[target], order[index]];
    updateMode({ sectionOrder: order.slice(0, 500) });
  }

  async function save() {
    if (!draft) return;
    setSaving(true);
    setSaveFailed(false);
    setSaved(false);
    try {
      const settings = await saveHomeFocus(
        draft.modes,
        draft.windows.map(({ modeID, days, start, end }) => ({ modeID, days, start, end })),
      );
      setDraft(asDraft(settings));
      setSaved(true);
      requestManifestRefresh();
    } catch {
      setSaveFailed(true);
    } finally {
      setSaving(false);
    }
  }

  const valid =
    draft.modes.every((mode) => mode.name.trim()) &&
    draft.windows.every((window) => window.days.length && window.start !== window.end);
  const weekday = new Intl.DateTimeFormat(locale, { weekday: "short", timeZone: "UTC" });
  const days = Array.from({ length: 7 }, (_, day) => weekday.format(Date.UTC(2024, 0, 7 + day)));

  return (
    <form
      className="flex flex-col gap-5"
      onSubmit={(event) => {
        event.preventDefault();
        void save();
      }}
    >
      <fieldset disabled={saving} className="flex min-w-0 flex-col gap-4">
        <div className="flex flex-wrap gap-2">
          <Button
            type="button"
            variant="outline"
            disabled={draft.modes.length >= 8}
            onClick={() => addMode()}
          >
            {t("homeFocusAdd")}
          </Button>
          <Button
            type="button"
            variant="outline"
            disabled={draft.modes.length >= 8}
            onClick={() => addMode("listen")}
          >
            {t("homeFocusListening")}
          </Button>
          <Button
            type="button"
            variant="outline"
            disabled={draft.modes.length >= 8}
            onClick={() => addMode("watch")}
          >
            {t("homeFocusWatching")}
          </Button>
        </div>
        {selected && (
          <>
            <label className="flex flex-wrap items-center gap-2">
              {t("homeFocusEditMode")}
              <NativeSelect
                size="default"
                value={selected.id}
                onChange={(event) => setSelectedID(event.currentTarget.value)}
              >
                {draft.modes.map((mode) => (
                  <option key={mode.id} value={mode.id}>
                    {mode.name || t("homeFocusNew")}
                  </option>
                ))}
              </NativeSelect>
            </label>
            <label className="grid gap-1">
              {t("homeFocusName")}
              <Input
                required
                maxLength={80}
                value={selected.name}
                onChange={(event) => updateMode({ name: event.currentTarget.value })}
              />
            </label>
            <label className="flex flex-wrap items-center gap-2">
              {t("homeFocusDestination")}
              <NativeSelect
                size="default"
                value={selected.destination ?? ""}
                onChange={(event) => {
                  const value = event.currentTarget.value;
                  updateMode({
                    destination: value === "listen" || value === "watch" ? value : undefined,
                  });
                }}
              >
                <option value="">{t("homeFocusNoDestination")}</option>
                <option value="listen">{t("lensModeListen")}</option>
                <option value="watch">{t("lensModeWatch")}</option>
              </NativeSelect>
            </label>
            <ul className="divide-y divide-border" aria-label={t("homeFocusShelves")}>
              {sectionOrder.map((id, index) => {
                const name = displayString(byID.get(id)?.title, locale);
                const hidden = selected.hiddenSectionIDs ?? [];
                return (
                  <li key={id} className="flex items-center gap-2 py-1">
                    <label className="mr-auto flex items-center gap-2">
                      <Checkbox
                        checked={!hidden.includes(id)}
                        aria-label={t("homeEditVisible", { name })}
                        onCheckedChange={(checked) =>
                          updateMode({
                            hiddenSectionIDs:
                              checked === true
                                ? hidden.filter((entry) => entry !== id)
                                : [...hidden, id],
                          })
                        }
                      />
                      {name}
                    </label>
                    <Button
                      type="button"
                      variant="ghost"
                      size="icon"
                      aria-label={t("homeEditMoveUp", { name })}
                      disabled={index === 0}
                      onClick={() => moveSection(index, -1)}
                    >
                      <ArrowUp aria-hidden />
                    </Button>
                    <Button
                      type="button"
                      variant="ghost"
                      size="icon"
                      aria-label={t("homeEditMoveDown", { name })}
                      disabled={index === sectionOrder.length - 1}
                      onClick={() => moveSection(index, 1)}
                    >
                      <ArrowDown aria-hidden />
                    </Button>
                  </li>
                );
              })}
            </ul>
            <Button
              type="button"
              variant="outline"
              className="self-start"
              onClick={() =>
                update({
                  modes: draft.modes.filter((mode) => mode.id !== selected.id),
                  windows: draft.windows.filter((window) => window.modeID !== selected.id),
                })
              }
            >
              {t("homeFocusDelete")}
            </Button>
          </>
        )}
      </fieldset>

      <fieldset disabled={saving} className="flex min-w-0 flex-col gap-3">
        <legend className="font-semibold">{t("homeFocusSchedule")}</legend>
        <p className="text-sm text-muted-foreground">{t("homeFocusScheduleHelp")}</p>
        {draft.windows.map((window, index) => {
          const updateWindow = (partial: Partial<HomeFocusWindow>) =>
            update({
              windows: draft.windows.map((entry) =>
                entry.key === window.key ? { ...entry, ...partial } : entry,
              ),
            });
          const moveWindow = (offset: number) => {
            const windows = draft.windows.slice();
            [windows[index], windows[index + offset]] = [windows[index + offset], windows[index]];
            update({ windows });
          };
          const name = t("homeFocusWindow", { number: index + 1 });
          return (
            <fieldset
              key={window.key}
              className="grid gap-3 rounded-md border border-border px-3 pb-3"
            >
              <legend className="px-1 text-sm">{name}</legend>
              <label className="flex flex-wrap items-center gap-2">
                {t("homeFocusEditMode")}
                <NativeSelect
                  size="default"
                  value={window.modeID}
                  onChange={(event) => updateWindow({ modeID: event.currentTarget.value })}
                >
                  {draft.modes.map((mode) => (
                    <option key={mode.id} value={mode.id}>
                      {mode.name || t("homeFocusNew")}
                    </option>
                  ))}
                </NativeSelect>
              </label>
              <div className="flex flex-wrap gap-3">
                {days.map((day, number) => (
                  <label key={day} className="flex items-center gap-1">
                    <Checkbox
                      checked={window.days.includes(number)}
                      onCheckedChange={(checked) =>
                        updateWindow({
                          days:
                            checked === true
                              ? [...window.days, number]
                              : window.days.filter((value) => value !== number),
                        })
                      }
                    />
                    {day}
                  </label>
                ))}
              </div>
              <div className="flex flex-wrap gap-3">
                <label className="grid gap-1" htmlFor={`start-${window.key}`}>
                  {t("homeFocusStart")}
                  <TimeOfDaySelect
                    id={`start-${window.key}`}
                    value={window.start}
                    onChange={(start) => updateWindow({ start })}
                  />
                </label>
                <label className="grid gap-1" htmlFor={`end-${window.key}`}>
                  {t("homeFocusEnd")}
                  <TimeOfDaySelect
                    id={`end-${window.key}`}
                    value={window.end}
                    endOfDay
                    onChange={(end) => updateWindow({ end })}
                  />
                </label>
              </div>
              <div className="flex flex-wrap items-center gap-2">
                <Button
                  type="button"
                  variant="outline"
                  onClick={() =>
                    update({ windows: draft.windows.filter((entry) => entry.key !== window.key) })
                  }
                >
                  {t("homeFocusRemoveWindow")}
                </Button>
                <Button
                  type="button"
                  variant="ghost"
                  size="icon"
                  aria-label={t("homeEditMoveUp", { name })}
                  disabled={index === 0}
                  onClick={() => moveWindow(-1)}
                >
                  <ArrowUp aria-hidden />
                </Button>
                <Button
                  type="button"
                  variant="ghost"
                  size="icon"
                  aria-label={t("homeEditMoveDown", { name })}
                  disabled={index === draft.windows.length - 1}
                  onClick={() => moveWindow(1)}
                >
                  <ArrowDown aria-hidden />
                </Button>
              </div>
            </fieldset>
          );
        })}
        <Button
          type="button"
          variant="outline"
          className="self-start"
          disabled={!selected || draft.windows.length >= 64}
          onClick={() =>
            selected &&
            update({
              windows: [
                ...draft.windows,
                { key: newID(), modeID: selected.id, days: [1], start: 480, end: 540 },
              ],
            })
          }
        >
          {t("homeFocusAddWindow")}
        </Button>
      </fieldset>
      <div className="flex flex-wrap items-center gap-3">
        <Button type="submit" disabled={saving || !valid}>
          {t("homeEditSave")}
        </Button>
        {saved && <span role="status">{t("homeFocusSaved")}</span>}
        {saveFailed && <span role="alert">{t("settingsSaveFailed")}</span>}
      </div>
    </form>
  );
}
