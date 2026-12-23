import { Compass, Radio, Sparkles, Trash2 } from "lucide-react";
import { useCallback, useEffect, useRef, useState } from "react";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { NativeSelect } from "@/components/ui/select";
import { getIdentityEpochSignal } from "@/lib/api";
import { local, type Member } from "@/lib/circleDirectory";
import { useT } from "@/lib/i18n";
import { personalKey, usePersonal } from "../actions/SourceActions";
import { readRemote } from "../lib/catalogIndexes";
import {
  deleteSavedStation,
  fetchSavedStations,
  previewPreset,
  type RadioRules,
  type RadioSeedKind,
  type RadioSeedRef,
  type RadioTuning,
  type SavedStation,
  SMART_STATION_PRESETS,
  useLibraryOffersStations,
} from "../lib/radio";
import { type Copy, copyAllowed } from "../lib/sourceCatalog";
import { useSourceQueue } from "../player/SourceQueue";
import { useStartRadio } from "./StartRadio";

function parseJSONObject<T>(raw: string, fallback: T): T {
  if (!raw) return fallback;
  try {
    return JSON.parse(raw) as T;
  } catch {
    return fallback;
  }
}

/**
 * Zero-setup Auto-Curated Smart Stations shelf for audio-station-capable
 * Libraries, plus the Profile's Saved Stations and an optional Multi-Seed Blend
 * / Sonic Adventure (A -> B) launcher.
 */
export function SmartStationsShelf({
  libraryID,
  members = [],
}: {
  libraryID: string;
  members?: Member[];
}) {
  const t = useT();
  const radio = useStartRadio();
  const offersStations = useLibraryOffersStations(libraryID);
  const queue = useSourceQueue();
  const personal = usePersonal(members[0]?.pluginID);
  const sources = members.filter((m) =>
    m.source === local ? offersStations && m.id === libraryID : m.stations && m.mode !== "browse",
  );
  const mixed = !!queue && sources.some((m) => m.source !== local);
  const [request, status] = useState<"pending" | "failed">();
  const controller = useRef<AbortController | null>(null);
  const scope = JSON.stringify(sources);
  useEffect(() => {
    status(undefined);
    return () => controller.current?.abort();
  }, [scope]);
  async function station(preset: string) {
    if (!mixed || !queue) return;
    controller.current?.abort();
    const abort = new AbortController();
    controller.current = abort;
    const epoch = getIdentityEpochSignal();
    const signal = epoch ? AbortSignal.any([epoch, abort.signal]) : abort.signal;
    status("pending");
    try {
      const hour = preset === "time-of-day" ? new Date().getHours() : undefined;
      const batches = await Promise.all(
        sources.map(async (m) => {
          const items: Copy["item"][] =
            m.source === local
              ? (await previewPreset(m.id, preset, hour)).candidates.map((c) => ({
                  id: c.mediaID,
                  libraryID: c.libraryID,
                  title: c.title,
                  mediaClass: "audio",
                }))
              : (
                  await readRemote(m, "preset", signal, {
                    value: preset,
                    ...(hour === undefined ? {} : { hour: String(hour) }),
                  })
                ).items;
          return items
            .filter(
              (item) =>
                item.libraryID === m.id &&
                item.mediaClass === "audio" &&
                !item.playsAlone &&
                item.id,
            )
            .map((item) => ({ item, source: m.source, mode: m.mode, libraryTitle: m.title }));
        }),
      );
      signal.throwIfAborted();
      const tracks = await stationTracks(sources, batches, personal);
      signal.throwIfAborted();
      if (!tracks.length) throw Error();
      queue.start(tracks);
      status(undefined);
    } catch {
      if (!signal.aborted) status("failed");
    }
  }
  const [saved, setSaved] = useState<SavedStation[]>([]);
  const [mixerOpen, setMixerOpen] = useState(false);
  const [blendInput, setBlendInput] = useState("");
  const [adventureDest, setAdventureDest] = useState("");
  const [presetBase, setPresetBase] = useState<string>("heavy-rotation");

  const reloadSaved = useCallback(async () => {
    if (!offersStations || !libraryID) {
      setSaved([]);
      return;
    }
    try {
      const list = await fetchSavedStations(libraryID);
      setSaved(list);
    } catch {
      setSaved([]);
    }
  }, [libraryID, offersStations]);

  useEffect(() => {
    void reloadSaved();
  }, [reloadSaved]);

  if (!mixed && (!offersStations || !radio.available)) return null;

  const startPreset = (presetID: string) => {
    const extraSeeds: RadioSeedRef[] = blendInput
      .split(",")
      .map((s) => s.trim())
      .filter(Boolean)
      .slice(0, 3)
      .map((id) => ({ kind: "entity", id }));
    const destinationSeed: RadioSeedRef | undefined = adventureDest.trim()
      ? { kind: "entity", id: adventureDest.trim() }
      : undefined;
    const tuning: RadioTuning = {
      ...(presetID === "time-of-day" ? { hourOfDay: new Date().getHours() } : {}),
      ...(extraSeeds.length > 0 ? { extraSeeds } : {}),
      ...(destinationSeed ? { destinationSeed } : {}),
    };
    void radio.start({
      seedKind: "preset",
      seedID: presetID,
      libraryID,
      rules: { libraryID },
      tuning,
    });
  };

  const startSaved = (station: SavedStation) => {
    const parsedSeed = parseJSONObject<{ kind?: RadioSeedKind; id?: string }>(station.seedJSON, {});
    const seedKind: RadioSeedKind = parsedSeed.kind ?? "entity";
    const seedID = parsedSeed.id ?? "";
    if (!seedID) return;
    const rules = parseJSONObject<RadioRules>(station.rulesJSON, {});
    const tuning = parseJSONObject<RadioTuning>(station.tuningJSON, {});
    void radio.start({
      seedKind,
      seedID,
      libraryID: station.libraryID,
      rules: { ...rules, libraryID: rules.libraryID ?? station.libraryID },
      tuning,
    });
  };

  const handleDeleteSaved = async (id: string) => {
    try {
      await deleteSavedStation(id);
      setSaved((prev) => prev.filter((item) => item.id !== id));
    } catch {
      // Leave list intact on transient failure.
    }
  };

  return (
    <section className="mb-5 flex flex-col gap-2" aria-labelledby="smart-stations-heading">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h2 id="smart-stations-heading" className="text-lg font-semibold">
          {t("radioSmartStationsTitle")}
        </h2>
        {offersStations && radio.available && (
          <Button
            type="button"
            size="sm"
            variant="outline"
            onClick={() => setMixerOpen((open) => !open)}
          >
            <Compass aria-hidden size={14} />
            {t("radioBlendSeeds")}
          </Button>
        )}
      </div>
      {request === "failed" && <p role="status">{t("itemActionFailed")}</p>}
      {offersStations && mixerOpen && (
        <div className="flex flex-wrap items-center gap-2 rounded-[var(--radius-card)] border border-border bg-card p-3">
          <NativeSelect
            aria-label={t("radioSmartStationsTitle")}
            className="h-9 rounded-[var(--radius-control)] border border-input bg-transparent px-2 text-sm"
            value={presetBase}
            onChange={(event) => setPresetBase(event.target.value)}
          >
            {SMART_STATION_PRESETS.map((preset) => (
              <option key={preset.id} value={preset.id}>
                {t(preset.titleKey)}
              </option>
            ))}
          </NativeSelect>
          <Input
            type="text"
            className="h-9 w-auto min-w-[14rem] bg-transparent px-3 text-sm"
            aria-label={t("radioBlendSeeds")}
            placeholder={t("radioBlendPlaceholder")}
            value={blendInput}
            onChange={(event) => setBlendInput(event.target.value)}
          />
          <Input
            type="text"
            className="h-9 w-auto min-w-[12rem] bg-transparent px-3 text-sm"
            aria-label={t("radioAdventureTo")}
            placeholder={t("radioAdventurePlaceholder")}
            value={adventureDest}
            onChange={(event) => setAdventureDest(event.target.value)}
          />
          <Button
            type="button"
            size="sm"
            disabled={radio.pending}
            onClick={() => startPreset(presetBase)}
          >
            <Sparkles aria-hidden size={14} />
            {t("radioStartCustomMix")}
          </Button>
        </div>
      )}

      <div className="bf-station-picker">
        {SMART_STATION_PRESETS.map((preset) => (
          <Button
            key={preset.id}
            type="button"
            variant="outline"
            disabled={radio.pending || request === "pending"}
            onClick={() => (mixed ? void station(preset.id) : startPreset(preset.id))}
            className="h-auto flex-col items-start justify-start gap-1 whitespace-normal rounded-[var(--radius-card)] bg-card p-3 text-left font-normal"
          >
            <span className="flex items-center gap-1.5 font-medium">
              <Radio aria-hidden size={14} />
              {t(preset.titleKey)}
            </span>
            <span className="text-xs text-[var(--text-muted)]">{t(preset.descriptionKey)}</span>
          </Button>
        ))}
      </div>

      {saved.length > 0 && (
        <div className="flex flex-col gap-2">
          <h3 className="text-sm font-medium text-[var(--text-muted)]">
            {t("radioSavedStationsTitle")}
          </h3>
          <div className="flex flex-wrap gap-2">
            {saved.map((station) => (
              <div
                key={station.id}
                className="flex items-center gap-1 rounded-[var(--radius-control)] border border-border bg-card px-2 py-1"
              >
                <Button
                  type="button"
                  size="sm"
                  variant="ghost"
                  disabled={radio.pending}
                  onClick={() => startSaved(station)}
                >
                  <Radio aria-hidden size={14} />
                  {station.name}
                </Button>
                <Button
                  type="button"
                  size="icon-sm"
                  variant="ghost"
                  aria-label={t("radioDeleteSaved")}
                  className="size-6 rounded-sm p-1 text-[var(--text-muted)] hover:text-[var(--state-danger)]"
                  onClick={() => void handleDeleteSaved(station.id)}
                >
                  <Trash2 aria-hidden size={14} />
                </Button>
              </div>
            ))}
          </div>
        </div>
      )}

      {radio.element}
    </section>
  );
}

export async function stationTracks(
  sources: Member[],
  batches: Copy[][],
  personal?: ReturnType<typeof usePersonal>,
) {
  await personal?.load(batches.flat().filter((track) => track.source !== local));
  const admitted: Copy[] = [];
  const seen = new Set<string>();
  for (let i = 0; i < Math.max(0, ...batches.map((batch) => batch.length)); i++) {
    for (const batch of batches) {
      const track = batch[i];
      if (!track || !copyAllowed(track, sources) || personal?.get(track).hidden) continue;
      const key = personalKey(sources[0].pluginID ?? "", track);
      if (seen.has(key)) continue;
      seen.add(key);
      admitted.push(track);
    }
  }
  return admitted;
}
