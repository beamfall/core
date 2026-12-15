import {
  Bookmark,
  ChevronDown,
  ListPlus,
  Radio,
  Shuffle,
  Sparkles,
  ThumbsDown,
  ThumbsUp,
} from "lucide-react";
import { useCallback, useState } from "react";
import { useNavigate } from "react-router";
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
import { Button, buttonVariants } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { NativeSelect } from "@/components/ui/select";
import { getExpectedProfile } from "@/lib/api";
import type { MediaCredit } from "@/lib/graphql/types";
import { useT } from "@/lib/i18n";
import { useViewerIdentity } from "@/lib/session";
import { mediaPath } from "../lib/mediaAddress";
import { MUSIC_QUEUE_PARAM } from "../lib/musicQueue";
import {
  keepDiscoveryTrack,
  type RadioEnergy,
  type RadioFamiliarity,
  type RadioGuestDJ,
  type RadioRules,
  type RadioSeedKind,
  type RadioShuffleMode,
  type RadioSpread,
  type RadioStation,
  type RadioTuning,
  saveStation,
  saveStationPlaylist,
  startRadio,
  steerActiveRadio,
  stopRadio,
  swapDiscoveryTrack,
} from "../lib/radio";
import { nextShuffleMode } from "../player/nowPlaying";

interface Seed {
  seedKind: RadioSeedKind;
  seedID: string;
  libraryID?: string;
  rules?: RadioRules;
  tuning?: RadioTuning;
  ruleTitles?: Record<string, string>;
}

/**
 * Starts radio from one item (CORE-2772) and opens the player on the
 * Profile's Play Queue. A queue holding the listener's own items is replaced
 * only after they confirm. `element` renders the confirmation and any failure
 * and must be mounted by the caller.
 */
export function useStartRadio() {
  const t = useT();
  const navigate = useNavigate();
  const identity = useViewerIdentity();
  const [pending, setPending] = useState(false);
  const [confirming, setConfirming] = useState<Seed | null>(null);
  const [message, setMessage] = useState("");

  const start = useCallback(
    async (seed: Seed, confirmReplace = false) => {
      const profileID = getExpectedProfile();
      if (!profileID) return;
      setPending(true);
      setMessage("");
      try {
        const result = await startRadio({ ...seed, profileID, confirmReplace });
        if (result.status === "cancelled") return;
        if (result.status === "needs-confirm") setConfirming(seed);
        else if (result.status === "empty") setMessage(result.message || t("radioFailed"));
        else {
          const query = new URLSearchParams({ [MUSIC_QUEUE_PARAM]: profileID });
          void navigate(`${mediaPath("watch", result.firstMediaID)}?${query}`);
        }
      } catch {
        setMessage(t("radioFailed"));
      } finally {
        setPending(false);
      }
    },
    [navigate, t],
  );

  const element = (
    <>
      {message && (
        <span role="status" className="bf-card-action-error">
          {message}
        </span>
      )}
      <AlertDialog open={confirming !== null} onOpenChange={(open) => !open && setConfirming(null)}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>{t("radioReplaceTitle")}</AlertDialogTitle>
            <AlertDialogDescription>{t("radioReplaceBody")}</AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>{t("cancel")}</AlertDialogCancel>
            <AlertDialogAction
              onClick={() => {
                const seed = confirming;
                setConfirming(null);
                if (seed) void start(seed, true);
              }}
            >
              {t("radioReplaceConfirm")}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </>
  );

  return { start, pending, available: !!identity, element };
}

/** The Start radio action on an Entity's detail page. */
export function StartRadioButton({ entityID }: { entityID: string }) {
  const t = useT();
  const radio = useStartRadio();
  if (!radio.available) return null;
  return (
    <>
      <button
        type="button"
        className={`${buttonVariants({ variant: "ghost", size: "lg" })} bf-detail-secondary`}
        disabled={radio.pending}
        onClick={() => void radio.start({ seedKind: "entity", seedID: entityID })}
      >
        <Radio aria-hidden />
        {radio.pending ? t("radioStarting") : t("radioStart")}
      </button>
      {radio.element}
    </>
  );
}

const DECADES = [1950, 1960, 1970, 1980, 1990, 2000, 2010, 2020];
const GUEST_DJS: readonly RadioGuestDJ[] = ["", "stretch", "twin", "era", "deep-cut", "twofer"];
const FAMILIARITY_OPTIONS: readonly RadioFamiliarity[] = ["familiar", "balanced", "discovery"];
const ENERGY_OPTIONS: readonly RadioEnergy[] = ["chill", "balanced", "energetic"];
const SPREAD_OPTIONS: readonly RadioSpread[] = ["tight", "balanced", "wild"];

function guestDJLabelKey(mode: RadioGuestDJ) {
  switch (mode) {
    case "stretch":
      return "radioGuestDJStretch" as const;
    case "twin":
      return "radioGuestDJTwin" as const;
    case "era":
      return "radioGuestDJEra" as const;
    case "deep-cut":
      return "radioGuestDJDeepCut" as const;
    case "twofer":
      return "radioGuestDJTwofer" as const;
    default:
      return "radioGuestDJOff" as const;
  }
}

function shuffleModeLabelKey(mode: RadioShuffleMode) {
  switch (mode) {
    case "smart":
      return "radioShuffleSmart" as const;
    case "discovery":
      return "radioShuffleDiscovery" as const;
    default:
      return "radioShuffleOff" as const;
  }
}

/**
 * Station controls in the player while radio plays: decade/category hard rules,
 * Live Vibe Tuner pills, Guest DJ pill, 3-state Discovery Shuffle + Keep/Swap,
 * live "More/Less like this" steering without interrupting current playback, and
 * Save Station / Save as Playlist actions.
 */
export function RadioTuning({
  station,
  credits,
  currentMediaID = "",
  upcomingMediaIDs = [],
  onQueueSteered,
}: {
  station: RadioStation;
  credits: readonly MediaCredit[];
  currentMediaID?: string;
  upcomingMediaIDs?: readonly string[];
  onQueueSteered?: () => void;
}) {
  const t = useT();
  const radio = useStartRadio();
  const [steering, setSteering] = useState(false);
  const [saveOpen, setSaveOpen] = useState(false);
  const [stationName, setStationName] = useState("");
  const [saveStatus, setSaveStatus] = useState("");
  const decade = station.rules.decades?.[0];
  const only = station.rules.anyEntityIDs?.[0] ?? "";
  const categories = credits.filter((c) => c.archetype === "category" && c.entityID);
  const options =
    categories.some((c) => c.entityID === only) || !only
      ? categories
      : [...categories, { entityID: only, title: station.ruleTitles?.[only] ?? only }];

  const tuning = station.tuning ?? {};
  const familiarity: RadioFamiliarity = tuning.familiarity ?? "balanced";
  const energy: RadioEnergy = tuning.energy ?? "balanced";
  const spread: RadioSpread = tuning.spread ?? "balanced";
  const guestDJ: RadioGuestDJ = tuning.guestDJ ?? "";
  const shuffleMode: RadioShuffleMode = tuning.shuffleMode ?? "off";
  const isDiscoveryTrack =
    Boolean(currentMediaID) &&
    (station.discoveryIDs?.includes(currentMediaID) ?? shuffleMode === "discovery");

  const restart = (rules: RadioRules, titles?: Record<string, string>) =>
    void radio.start({
      seedKind: station.seedKind,
      seedID: station.seedID,
      libraryID: station.libraryID,
      rules,
      tuning: station.tuning,
      ruleTitles: titles,
    });

  const steer = async (patch: Partial<RadioTuning>) => {
    if (steering) return;
    setSteering(true);
    setSaveStatus("");
    try {
      const ok = await steerActiveRadio(station, patch, upcomingMediaIDs, currentMediaID);
      if (ok) onQueueSteered?.();
    } finally {
      setSteering(false);
    }
  };

  const nextGuestDJ = GUEST_DJS[(GUEST_DJS.indexOf(guestDJ) + 1) % GUEST_DJS.length] ?? "";
  const nextShuffle = nextShuffleMode(shuffleMode);
  const libraryID = station.libraryID ?? station.rules.libraryID ?? "";

  const handleSaveStation = async () => {
    const name = stationName.trim() || `${station.seedKind}:${station.seedID}`;
    if (!libraryID) {
      setSaveStatus(t("radioSaveFailed"));
      return;
    }
    try {
      await saveStation({
        libraryID,
        name,
        seedKind: station.seedKind,
        seedID: station.seedID,
        rules: station.rules,
        tuning: station.tuning,
      });
      setSaveOpen(false);
      setStationName("");
      setSaveStatus(t("radioStationSaved"));
    } catch {
      setSaveStatus(t("radioSaveFailed"));
    }
  };

  const handleSavePlaylist = async () => {
    const name = stationName.trim() || `${station.seedKind}:${station.seedID}`;
    const ids = [currentMediaID, ...upcomingMediaIDs].filter(Boolean);
    if (!libraryID || ids.length === 0) {
      setSaveStatus(t("radioSaveFailed"));
      return;
    }
    try {
      await saveStationPlaylist(libraryID, name, ids);
      setSaveOpen(false);
      setStationName("");
      setSaveStatus(t("radioPlaylistSaved"));
    } catch {
      setSaveStatus(t("radioSaveFailed"));
    }
  };

  return (
    <div className="bf-radio-tuning flex flex-wrap items-center gap-2">
      <Radio aria-hidden size={14} />
      <label>
        <span className="sr-only">{t("radioDecade")}</span>
        <NativeSelect
          value={decade ? String(decade) : ""}
          disabled={radio.pending || steering}
          onChange={(event) => {
            const value = Number(event.target.value);
            restart({ ...station.rules, decades: value ? [value] : undefined }, station.ruleTitles);
          }}
        >
          <option value="">{t("radioDecadeAny")}</option>
          {DECADES.map((d) => (
            <option key={d} value={d}>
              {t("radioDecadeValue", { decade: d })}
            </option>
          ))}
        </NativeSelect>
        <ChevronDown aria-hidden />
      </label>
      {options.length > 0 && (
        <label>
          <span className="sr-only">{t("radioOnly")}</span>
          <NativeSelect
            value={only}
            disabled={radio.pending || steering}
            onChange={(event) => {
              const id = event.target.value;
              const title = options.find((c) => c.entityID === id)?.title ?? "";
              restart(
                { ...station.rules, anyEntityIDs: id ? [id] : undefined },
                id ? { [id]: title } : undefined,
              );
            }}
          >
            <option value="">{t("radioOnlyAny")}</option>
            {options.map((c) => (
              <option key={c.entityID} value={c.entityID}>
                {c.title}
              </option>
            ))}
          </NativeSelect>
          <ChevronDown aria-hidden />
        </label>
      )}

      {/* Live Vibe Tuner pills */}
      <div
        className="flex flex-wrap items-center gap-1"
        role="group"
        aria-label={t("radioFamiliarityLabel")}
      >
        {FAMILIARITY_OPTIONS.map((mode) => (
          <Button
            key={mode}
            type="button"
            size="sm"
            variant={familiarity === mode ? "default" : "ghost"}
            aria-pressed={familiarity === mode}
            disabled={steering}
            onClick={() => void steer({ familiarity: mode })}
          >
            {mode === "familiar"
              ? t("radioFamiliarityFamiliar")
              : mode === "discovery"
                ? t("radioFamiliarityDiscovery")
                : t("radioFamiliarityBalanced")}
          </Button>
        ))}
      </div>

      <div
        className="flex flex-wrap items-center gap-1"
        role="group"
        aria-label={t("radioEnergyLabel")}
      >
        {ENERGY_OPTIONS.map((mode) => (
          <Button
            key={mode}
            type="button"
            size="sm"
            variant={energy === mode ? "default" : "ghost"}
            aria-pressed={energy === mode}
            disabled={steering}
            onClick={() => void steer({ energy: mode })}
          >
            {mode === "chill"
              ? t("radioEnergyChill")
              : mode === "energetic"
                ? t("radioEnergyEnergetic")
                : t("radioEnergyBalanced")}
          </Button>
        ))}
      </div>

      <div
        className="flex flex-wrap items-center gap-1"
        role="group"
        aria-label={t("radioSpreadLabel")}
      >
        {SPREAD_OPTIONS.map((mode) => (
          <Button
            key={mode}
            type="button"
            size="sm"
            variant={spread === mode ? "default" : "ghost"}
            aria-pressed={spread === mode}
            disabled={steering}
            onClick={() => void steer({ spread: mode })}
          >
            {mode === "tight"
              ? t("radioSpreadTight")
              : mode === "wild"
                ? t("radioSpreadWild")
                : t("radioSpreadBalanced")}
          </Button>
        ))}
      </div>

      {/* Guest DJ one-tap pill */}
      <Button
        type="button"
        size="sm"
        variant={guestDJ ? "default" : "outline"}
        aria-pressed={Boolean(guestDJ)}
        disabled={steering}
        onClick={() => void steer({ guestDJ: nextGuestDJ })}
      >
        <Sparkles aria-hidden size={14} />
        {t(guestDJLabelKey(guestDJ))}
      </Button>

      {/* 3-State Discovery Shuffle pill */}
      <Button
        type="button"
        size="sm"
        variant={shuffleMode !== "off" ? "default" : "outline"}
        aria-pressed={shuffleMode !== "off"}
        disabled={steering}
        onClick={() => void steer({ shuffleMode: nextShuffle })}
      >
        <Shuffle aria-hidden size={14} />
        {t(shuffleModeLabelKey(shuffleMode))}
      </Button>

      {/* Live More/Less like this steering */}
      {currentMediaID && (
        <div className="flex items-center gap-1">
          <Button
            type="button"
            size="sm"
            variant="ghost"
            aria-label={t("radioMoreLikeThis")}
            disabled={steering}
            onClick={() => {
              const preferMediaIDs = [
                ...(tuning.preferMediaIDs ?? []).filter((id) => id !== currentMediaID),
                currentMediaID,
              ].slice(-20);
              void steer({ preferMediaIDs });
            }}
          >
            <ThumbsUp aria-hidden size={14} />
            {t("radioMoreLikeThis")}
          </Button>
          <Button
            type="button"
            size="sm"
            variant="ghost"
            aria-label={t("radioLessLikeThis")}
            disabled={steering}
            onClick={() => {
              const avoidMediaIDs = [
                ...(tuning.avoidMediaIDs ?? []).filter((id) => id !== currentMediaID),
                currentMediaID,
              ].slice(-20);
              void steer({ avoidMediaIDs });
            }}
          >
            <ThumbsDown aria-hidden size={14} />
            {t("radioLessLikeThis")}
          </Button>
        </div>
      )}

      {/* Discovery Shuffle + Keep / - Swap controls */}
      {isDiscoveryTrack && currentMediaID && (
        <div className="flex items-center gap-1">
          <Button
            type="button"
            size="sm"
            variant="outline"
            disabled={steering}
            onClick={() => keepDiscoveryTrack(station, currentMediaID)}
          >
            {t("radioDiscoveryKeep")}
          </Button>
          <Button
            type="button"
            size="sm"
            variant="outline"
            disabled={steering}
            onClick={() => {
              setSteering(true);
              void swapDiscoveryTrack(station, currentMediaID, upcomingMediaIDs, currentMediaID)
                .then((ok) => {
                  if (ok) onQueueSteered?.();
                })
                .finally(() => setSteering(false));
            }}
          >
            {t("radioDiscoverySwap")}
          </Button>
        </div>
      )}

      {/* Save Station / Save as Playlist */}
      {libraryID && (
        <div className="flex items-center gap-1">
          <Button
            type="button"
            size="sm"
            variant="ghost"
            onClick={() => {
              setSaveOpen((open) => !open);
              setSaveStatus("");
            }}
          >
            <Bookmark aria-hidden size={14} />
            {t("radioSaveStation")}
          </Button>
          {saveOpen && (
            <div className="flex items-center gap-1">
              <Input
                type="text"
                className="h-8 w-auto px-2 text-xs"
                aria-label={t("radioSaveStationPlaceholder")}
                placeholder={t("radioSaveStationPlaceholder")}
                value={stationName}
                onChange={(event) => setStationName(event.target.value)}
              />
              <Button type="button" size="sm" onClick={() => void handleSaveStation()}>
                {t("radioSaveStation")}
              </Button>
              <Button
                type="button"
                size="sm"
                variant="outline"
                onClick={() => void handleSavePlaylist()}
              >
                <ListPlus aria-hidden size={14} />
                {t("radioSaveAsPlaylist")}
              </Button>
            </div>
          )}
        </div>
      )}

      {saveStatus && (
        <span role="status" className="text-xs text-[var(--text-muted)]">
          {saveStatus}
        </span>
      )}

      <button
        type="button"
        className={buttonVariants({ variant: "ghost", size: "sm" })}
        onClick={stopRadio}
      >
        {t("radioStop")}
      </button>
      {radio.element}
    </div>
  );
}
