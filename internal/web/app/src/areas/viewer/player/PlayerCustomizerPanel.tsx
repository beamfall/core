import { Check, RotateCcw, SlidersHorizontal, X } from "lucide-react";
import { useEffect, useId, useMemo, useRef, useState } from "react";
import { Switch } from "@/components/ui/switch";
import { useT } from "@/lib/i18n";
import type { PlayerSpec } from "../lib/playerSpec";
import {
  clampPlayerLook,
  PLAYER_LOOK_ACCENTS,
  PLAYER_LOOK_ARTWORK_SHAPES,
  PLAYER_LOOK_ARTWORK_SIZES,
  PLAYER_LOOK_BACKDROPS,
  PLAYER_LOOK_CHROME_BEHAVIORS,
  PLAYER_LOOK_CHROME_STYLES,
  PLAYER_LOOK_FIELD_ORDERS,
  PLAYER_LOOK_LAYOUTS,
  PLAYER_LOOK_PRESET_IDS,
  PLAYER_LOOK_SCRUBBER_STYLES,
  PLAYER_LOOK_TEXT_ALIGNS,
  PLAYER_LOOK_TITLE_SCALES,
  PLAYER_LOOK_TRANSPORT_ALIGNS,
  PLAYER_LOOK_VERTICAL_ALIGNS,
  type PlayerLibraryType,
  type PlayerLookAccent,
  type PlayerLookArtworkShape,
  type PlayerLookArtworkSize,
  type PlayerLookBackdrop,
  type PlayerLookCapabilities,
  type PlayerLookChromeBehavior,
  type PlayerLookChromeStyle,
  type PlayerLookConfig,
  type PlayerLookFieldOrder,
  type PlayerLookLayout,
  type PlayerLookPatch,
  type PlayerLookPresetId,
  type PlayerLookScrubberStyle,
  type PlayerLookTextAlign,
  type PlayerLookTitleScale,
  type PlayerLookTransportAlign,
  type PlayerLookVerticalAlign,
  resolvePlayerLookCapabilities,
} from "./playerLook";

type StringKey = Parameters<ReturnType<typeof useT>>[0];
type CustomizerTab = "presets" | "layout" | "elements" | "style";

const LIBRARY_SCOPE_KEYS: Record<PlayerLibraryType, StringKey> = {
  music: "playerLookScopeMusic",
  audiobooks: "playerLookScopeAudiobooks",
  podcasts: "playerLookScopePodcasts",
  movies: "playerLookScopeMovies",
  tv: "playerLookScopeTv",
  karaoke: "playerLookScopeKaraoke",
  live: "playerLookScopeLive",
  archive: "playerLookScopeArchive",
  default: "playerLookScopeDefault",
};

const TAB_LABELS: Record<CustomizerTab, StringKey> = {
  presets: "playerLookTabPresets",
  layout: "playerLookTabLayout",
  elements: "playerLookTabElements",
  style: "playerLookTabStyle",
};

const PRESET_META: Record<PlayerLookPresetId, { label: StringKey; desc: StringKey }> = {
  studio: { label: "playerLookPresetStudio", desc: "playerLookPresetStudioDesc" },
  minimal: { label: "playerLookPresetMinimal", desc: "playerLookPresetMinimalDesc" },
  centered: { label: "playerLookPresetCentered", desc: "playerLookPresetCenteredDesc" },
  vinyl: { label: "playerLookPresetVinyl", desc: "playerLookPresetVinylDesc" },
  cinema: { label: "playerLookPresetCinema", desc: "playerLookPresetCinemaDesc" },
};

const LAYOUT_LABELS: Record<PlayerLookLayout, StringKey> = {
  "side-by-side": "playerLookLayoutSideBySide",
  "artwork-right": "playerLookLayoutArtworkRight",
  centered: "playerLookLayoutCentered",
  compact: "playerLookLayoutCompact",
};

const FIELD_ORDER_LABELS: Record<PlayerLookFieldOrder, StringKey> = {
  "artist-album-title": "playerLookOrderArtistAlbumTitle",
  "title-artist-album": "playerLookOrderTitleArtistAlbum",
  "album-artist-title": "playerLookOrderAlbumArtistTitle",
};

const VALIGN_LABELS: Record<PlayerLookVerticalAlign, StringKey> = {
  top: "playerLookValignTop",
  center: "playerLookValignCenter",
  bottom: "playerLookValignBottom",
};

const TEXT_ALIGN_LABELS: Record<PlayerLookTextAlign, StringKey> = {
  left: "playerLookAlignLeft",
  center: "playerLookAlignCenter",
  right: "playerLookAlignRight",
};

const ART_SIZE_LABELS: Record<PlayerLookArtworkSize, StringKey> = {
  sm: "playerLookSizeSm",
  md: "playerLookSizeMd",
  lg: "playerLookSizeLg",
};

const ART_SHAPE_LABELS: Record<PlayerLookArtworkShape, StringKey> = {
  rounded: "playerLookShapeRounded",
  sharp: "playerLookShapeSharp",
  vinyl: "playerLookShapeVinyl",
};

const SCRUBBER_LABELS: Record<PlayerLookScrubberStyle, StringKey> = {
  waveform: "playerLookScrubberWaveform",
  bar: "playerLookScrubberBar",
  minimal: "playerLookScrubberMinimal",
};

const TRANSPORT_ALIGN_LABELS: Record<PlayerLookTransportAlign, StringKey> = {
  spread: "playerLookTransportSpread",
  centered: "playerLookTransportCentered",
  compact: "playerLookTransportCompact",
};

const CHROME_STYLE_LABELS: Record<PlayerLookChromeStyle, StringKey> = {
  bar: "playerLookChromeBar",
  floating: "playerLookChromeFloating",
};

const CHROME_BEHAVIOR_LABELS: Record<PlayerLookChromeBehavior, StringKey> = {
  "auto-hide": "playerLookChromeAutoHide",
  "always-visible": "playerLookChromeAlwaysVisible",
};

const ACCENT_LABELS: Record<PlayerLookAccent, StringKey> = {
  theme: "playerLookAccentTheme",
  gold: "playerLookAccentGold",
  ice: "playerLookAccentIce",
  emerald: "playerLookAccentEmerald",
  rose: "playerLookAccentRose",
  violet: "playerLookAccentViolet",
  mono: "playerLookAccentMono",
};

const BACKDROP_LABELS: Record<PlayerLookBackdrop, StringKey> = {
  ambient: "playerLookBackdropAmbient",
  solid: "playerLookBackdropSolid",
  oled: "playerLookBackdropOled",
};

const TITLE_SCALE_LABELS: Record<PlayerLookTitleScale, StringKey> = {
  compact: "playerLookScaleCompact",
  normal: "playerLookScaleNormal",
  large: "playerLookScaleLarge",
};

type BooleanLookKey =
  | "showArtwork"
  | "showQueueProgress"
  | "showArtist"
  | "showAlbum"
  | "showQualityBadge"
  | "showUpNextGlance"
  | "showSkipButtons"
  | "showQueueControls"
  | "showShuttleControls"
  | "showVisualizerStrip"
  | "showSleepTimer"
  | "showLyricsButton"
  | "showPlaylistButton"
  | "showCastButton"
  | "showWatchPartyButton"
  | "showPiPButton"
  | "showFloatingUpNext";

interface ElementToggleDef {
  key: BooleanLookKey;
  label: StringKey;
  cap: keyof PlayerLookCapabilities;
  group: "stage" | "transport" | "actions";
}

const ELEMENT_TOGGLES: readonly ElementToggleDef[] = [
  { key: "showArtwork", label: "playerLookShowArtwork", cap: "supportsArtwork", group: "stage" },
  {
    key: "showQueueProgress",
    label: "playerLookShowQueueProgress",
    cap: "supportsQueueProgress",
    group: "stage",
  },
  { key: "showArtist", label: "playerLookShowArtist", cap: "supportsArtist", group: "stage" },
  { key: "showAlbum", label: "playerLookShowAlbum", cap: "supportsAlbum", group: "stage" },
  {
    key: "showQualityBadge",
    label: "playerLookShowQualityBadge",
    cap: "supportsQualityBadge",
    group: "stage",
  },
  {
    key: "showUpNextGlance",
    label: "playerLookShowUpNextGlance",
    cap: "supportsUpNextGlance",
    group: "stage",
  },
  {
    key: "showSkipButtons",
    label: "playerLookShowSkipButtons",
    cap: "supportsSkipButtons",
    group: "transport",
  },
  {
    key: "showQueueControls",
    label: "playerLookShowQueueControls",
    cap: "supportsQueueControls",
    group: "transport",
  },
  {
    key: "showShuttleControls",
    label: "playerLookShowShuttleControls",
    cap: "supportsShuttleControls",
    group: "transport",
  },
  {
    key: "showVisualizerStrip",
    label: "playerLookShowVisualizerStrip",
    cap: "supportsVisualizer",
    group: "transport",
  },
  {
    key: "showSleepTimer",
    label: "playerLookShowSleepTimer",
    cap: "supportsSleepTimer",
    group: "actions",
  },
  {
    key: "showLyricsButton",
    label: "playerLookShowLyricsButton",
    cap: "supportsLyricsButton",
    group: "actions",
  },
  {
    key: "showPlaylistButton",
    label: "playerLookShowPlaylistButton",
    cap: "supportsPlaylistButton",
    group: "actions",
  },
  {
    key: "showCastButton",
    label: "playerLookShowCastButton",
    cap: "supportsCastButton",
    group: "actions",
  },
  {
    key: "showWatchPartyButton",
    label: "playerLookShowWatchPartyButton",
    cap: "supportsWatchPartyButton",
    group: "actions",
  },
  {
    key: "showPiPButton",
    label: "playerLookShowPiPButton",
    cap: "supportsPiPButton",
    group: "actions",
  },
  {
    key: "showFloatingUpNext",
    label: "playerLookShowFloatingUpNext",
    cap: "supportsFloatingUpNext",
    group: "actions",
  },
];

function presetSupported(preset: PlayerLookPresetId, caps: PlayerLookCapabilities): boolean {
  switch (preset) {
    case "studio":
    case "minimal":
      return true;
    case "centered":
      return caps.supportsStageLayout;
    case "vinyl":
      return caps.supportsArtwork;
    case "cinema":
      return caps.supportsStageLayout || caps.supportsSkipButtons;
  }
}

export interface PlayerCustomizerPanelProps {
  open: boolean;
  onClose: () => void;
  libraryType: PlayerLibraryType;
  hasAudioStage: boolean;
  look: PlayerLookConfig;
  capabilities?: PlayerLookCapabilities;
  playerSpec?: PlayerSpec | null;
  hasLyrics?: boolean;
  hasQueue?: boolean;
  isCustomized: boolean;
  onUpdate: (patch: PlayerLookPatch) => void;
  onApplyPreset: (preset: PlayerLookPresetId) => void;
  onReset: () => void;
}

export function PlayerCustomizerPanel({
  open,
  onClose,
  libraryType,
  hasAudioStage,
  look,
  capabilities: capabilitiesProp,
  playerSpec,
  hasLyrics,
  hasQueue,
  isCustomized,
  onUpdate,
  onApplyPreset,
  onReset,
}: PlayerCustomizerPanelProps) {
  const t = useT();
  const baseId = useId();
  const panelRef = useRef<HTMLElement | null>(null);
  const [activeTab, setActiveTab] = useState<CustomizerTab>("presets");

  const capabilities = useMemo(
    () =>
      capabilitiesProp ??
      resolvePlayerLookCapabilities({
        libraryType,
        hasAudioStage,
        playerSpec,
        hasLyrics,
        hasQueue,
      }),
    [capabilitiesProp, libraryType, hasAudioStage, playerSpec, hasLyrics, hasQueue],
  );
  const effectiveLook = useMemo(() => clampPlayerLook(look, capabilities), [look, capabilities]);

  const availablePresets = useMemo(
    () => PLAYER_LOOK_PRESET_IDS.filter((id) => presetSupported(id, capabilities)),
    [capabilities],
  );

  const stageToggles = useMemo(
    () => ELEMENT_TOGGLES.filter((item) => item.group === "stage" && capabilities[item.cap]),
    [capabilities],
  );
  const transportToggles = useMemo(
    () => ELEMENT_TOGGLES.filter((item) => item.group === "transport" && capabilities[item.cap]),
    [capabilities],
  );
  const actionToggles = useMemo(
    () => ELEMENT_TOGGLES.filter((item) => item.group === "actions" && capabilities[item.cap]),
    [capabilities],
  );

  const availableTabs = useMemo<CustomizerTab[]>(() => {
    const tabs: CustomizerTab[] = ["presets", "layout"];
    if (stageToggles.length > 0 || transportToggles.length > 0 || actionToggles.length > 0) {
      tabs.push("elements");
    }
    tabs.push("style");
    return tabs;
  }, [stageToggles.length, transportToggles.length, actionToggles.length]);

  useEffect(() => {
    if (!availableTabs.includes(activeTab)) {
      setActiveTab(availableTabs[0] ?? "presets");
    }
  }, [availableTabs, activeTab]);

  useEffect(() => {
    if (!open) return;
    panelRef.current?.focus();
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key !== "Escape") return;
      event.preventDefault();
      event.stopPropagation();
      onClose();
    };
    const onPointerDown = (event: PointerEvent) => {
      const target = event.target;
      if (!(target instanceof Node)) return;
      if (panelRef.current?.contains(target)) return;
      if (target instanceof Element && target.closest(".bf-transport")) return;
      onClose();
    };
    document.addEventListener("keydown", onKeyDown, true);
    document.addEventListener("pointerdown", onPointerDown);
    return () => {
      document.removeEventListener("keydown", onKeyDown, true);
      document.removeEventListener("pointerdown", onPointerDown);
    };
  }, [open, onClose]);

  if (!open) return null;

  const scrubberOptions = PLAYER_LOOK_SCRUBBER_STYLES.filter(
    (style) => style !== "waveform" || capabilities.supportsWaveform,
  );
  const showScrubberControl =
    capabilities.supportsWaveform ||
    capabilities.supportsSkipButtons ||
    capabilities.supportsShuttleControls;
  const showFieldOrderControl =
    capabilities.supportsStageLayout && (capabilities.supportsArtist || capabilities.supportsAlbum);

  return (
    <aside
      ref={panelRef}
      role="dialog"
      aria-label={t("playerCustomizerTitle")}
      tabIndex={-1}
      className="bf-customizer-panel"
    >
      <div className="bf-customizer-head">
        <div className="bf-customizer-title-wrap">
          <SlidersHorizontal aria-hidden="true" className="bf-customizer-head-icon" />
          <h3 className="bf-customizer-title">{t("playerCustomizerTitle")}</h3>
          <span className="bf-customizer-scope" data-testid="player-customizer-scope">
            {t(LIBRARY_SCOPE_KEYS[libraryType])}
          </span>
        </div>
        <div className="bf-customizer-head-actions">
          <button
            type="button"
            className="bf-customizer-reset"
            onClick={onReset}
            disabled={!isCustomized}
          >
            <RotateCcw aria-hidden="true" />
            <span>{t("playerCustomizerReset")}</span>
          </button>
          <button
            type="button"
            className="bf-control is-icon bf-customizer-close"
            onClick={onClose}
            aria-label={t("playerCustomizerClose")}
          >
            <X aria-hidden="true" />
          </button>
        </div>
      </div>

      <div role="tablist" aria-label={t("playerCustomizerTitle")} className="bf-customizer-tabs">
        {availableTabs.map((tab) => {
          const selected = activeTab === tab;
          return (
            <button
              key={tab}
              id={`${baseId}-tab-${tab}`}
              type="button"
              role="tab"
              aria-selected={selected}
              aria-controls={`${baseId}-panel-${tab}`}
              className={`bf-customizer-tab${selected ? " is-active" : ""}`}
              onClick={() => setActiveTab(tab)}
            >
              {t(TAB_LABELS[tab])}
            </button>
          );
        })}
      </div>

      <div
        id={`${baseId}-panel-${activeTab}`}
        role="tabpanel"
        aria-labelledby={`${baseId}-tab-${activeTab}`}
        className="bf-customizer-body"
      >
        {activeTab === "presets" && (
          <div className="bf-customizer-presets">
            {availablePresets.map((presetId) => {
              const active = effectiveLook.preset === presetId;
              const meta = PRESET_META[presetId];
              return (
                <button
                  key={presetId}
                  type="button"
                  aria-pressed={active}
                  className={`bf-customizer-preset${active ? " is-active" : ""}`}
                  onClick={() => onApplyPreset(presetId)}
                >
                  <span className="bf-customizer-preset-top">
                    <span className="bf-customizer-preset-name">{t(meta.label)}</span>
                    {active && <Check aria-hidden="true" className="bf-customizer-preset-check" />}
                  </span>
                  <span className="bf-customizer-preset-desc">{t(meta.desc)}</span>
                </button>
              );
            })}
          </div>
        )}

        {activeTab === "layout" && (
          <div className="bf-customizer-sections">
            {capabilities.supportsStageLayout && (
              <SegmentedGroup
                label={t("playerLookSectionStageLayout")}
                value={effectiveLook.layout}
                options={PLAYER_LOOK_LAYOUTS.map((value) => ({
                  value,
                  label: t(LAYOUT_LABELS[value]),
                }))}
                onChange={(layout) => onUpdate({ layout })}
              />
            )}

            {showFieldOrderControl && (
              <SegmentedGroup
                label={t("playerLookSectionFieldOrder")}
                value={effectiveLook.fieldOrder}
                columns={1}
                options={PLAYER_LOOK_FIELD_ORDERS.map((value) => ({
                  value,
                  label: t(FIELD_ORDER_LABELS[value]),
                }))}
                onChange={(fieldOrder) => onUpdate({ fieldOrder })}
              />
            )}

            {capabilities.supportsStageLayout && (
              <SegmentedGroup
                label={t("playerLookSectionVerticalAlign")}
                value={effectiveLook.verticalAlign}
                options={PLAYER_LOOK_VERTICAL_ALIGNS.map((value) => ({
                  value,
                  label: t(VALIGN_LABELS[value]),
                }))}
                onChange={(verticalAlign) => onUpdate({ verticalAlign })}
              />
            )}

            {capabilities.supportsStageLayout && (
              <SegmentedGroup
                label={t("playerLookSectionTextAlign")}
                value={effectiveLook.textAlign}
                options={PLAYER_LOOK_TEXT_ALIGNS.map((value) => ({
                  value,
                  label: t(TEXT_ALIGN_LABELS[value]),
                }))}
                onChange={(textAlign) => onUpdate({ textAlign })}
              />
            )}

            {capabilities.supportsArtwork && (
              <SegmentedGroup
                label={t("playerLookSectionArtworkSize")}
                value={effectiveLook.artworkSize}
                options={PLAYER_LOOK_ARTWORK_SIZES.map((value) => ({
                  value,
                  label: t(ART_SIZE_LABELS[value]),
                }))}
                onChange={(artworkSize) => onUpdate({ artworkSize })}
              />
            )}

            {capabilities.supportsArtwork && (
              <SegmentedGroup
                label={t("playerLookSectionArtworkShape")}
                value={effectiveLook.artworkShape}
                options={PLAYER_LOOK_ARTWORK_SHAPES.map((value) => ({
                  value,
                  label: t(ART_SHAPE_LABELS[value]),
                }))}
                onChange={(artworkShape) => onUpdate({ artworkShape })}
              />
            )}

            {showScrubberControl && (
              <SegmentedGroup
                label={t("playerLookSectionScrubber")}
                value={effectiveLook.scrubberStyle}
                options={scrubberOptions.map((value) => ({
                  value,
                  label: t(SCRUBBER_LABELS[value]),
                }))}
                onChange={(scrubberStyle) => onUpdate({ scrubberStyle })}
              />
            )}

            <SegmentedGroup
              label={t("playerLookSectionTransportAlign")}
              value={effectiveLook.transportAlign}
              options={PLAYER_LOOK_TRANSPORT_ALIGNS.map((value) => ({
                value,
                label: t(TRANSPORT_ALIGN_LABELS[value]),
              }))}
              onChange={(transportAlign) => onUpdate({ transportAlign })}
            />

            <SegmentedGroup
              label={t("playerLookSectionChromeStyle")}
              value={effectiveLook.chromeStyle}
              options={PLAYER_LOOK_CHROME_STYLES.map((value) => ({
                value,
                label: t(CHROME_STYLE_LABELS[value]),
              }))}
              onChange={(chromeStyle) => onUpdate({ chromeStyle })}
            />

            <SegmentedGroup
              label={t("playerLookSectionChromeBehavior")}
              value={effectiveLook.chromeBehavior}
              options={PLAYER_LOOK_CHROME_BEHAVIORS.map((value) => ({
                value,
                label: t(CHROME_BEHAVIOR_LABELS[value]),
              }))}
              onChange={(chromeBehavior) => onUpdate({ chromeBehavior })}
            />
          </div>
        )}

        {activeTab === "elements" && (
          <div className="bf-customizer-sections">
            {stageToggles.length > 0 && (
              <div className="bf-customizer-group">
                <p className="bf-customizer-group-label">{t("playerLookSectionStageElements")}</p>
                <div className="bf-customizer-toggle-list">
                  {stageToggles.map((item) => {
                    const inputId = `${baseId}-${item.key}`;
                    return (
                      <div key={item.key} className="bf-customizer-toggle-row">
                        <label htmlFor={inputId} className="bf-customizer-toggle-label">
                          {t(item.label)}
                        </label>
                        <Switch
                          id={inputId}
                          checked={effectiveLook[item.key]}
                          onCheckedChange={(checked) => onUpdate({ [item.key]: checked })}
                        />
                      </div>
                    );
                  })}
                </div>
              </div>
            )}

            {transportToggles.length > 0 && (
              <div className="bf-customizer-group">
                <p className="bf-customizer-group-label">
                  {t("playerLookSectionTransportElements")}
                </p>
                <div className="bf-customizer-toggle-list">
                  {transportToggles.map((item) => {
                    const inputId = `${baseId}-${item.key}`;
                    return (
                      <div key={item.key} className="bf-customizer-toggle-row">
                        <label htmlFor={inputId} className="bf-customizer-toggle-label">
                          {t(item.label)}
                        </label>
                        <Switch
                          id={inputId}
                          checked={effectiveLook[item.key]}
                          onCheckedChange={(checked) => onUpdate({ [item.key]: checked })}
                        />
                      </div>
                    );
                  })}
                </div>
              </div>
            )}

            {actionToggles.length > 0 && (
              <div className="bf-customizer-group">
                <p className="bf-customizer-group-label">{t("playerLookSectionActionElements")}</p>
                <div className="bf-customizer-toggle-list">
                  {actionToggles.map((item) => {
                    const inputId = `${baseId}-${item.key}`;
                    return (
                      <div key={item.key} className="bf-customizer-toggle-row">
                        <label htmlFor={inputId} className="bf-customizer-toggle-label">
                          {t(item.label)}
                        </label>
                        <Switch
                          id={inputId}
                          checked={effectiveLook[item.key]}
                          onCheckedChange={(checked) => onUpdate({ [item.key]: checked })}
                        />
                      </div>
                    );
                  })}
                </div>
              </div>
            )}
          </div>
        )}

        {activeTab === "style" && (
          <div className="bf-customizer-sections">
            <div className="bf-customizer-group">
              <p className="bf-customizer-group-label">{t("playerLookSectionAccent")}</p>
              <div
                role="group"
                aria-label={t("playerLookSectionAccent")}
                className="bf-customizer-swatches"
              >
                {PLAYER_LOOK_ACCENTS.map((accent) => {
                  const active = effectiveLook.accent === accent;
                  return (
                    <button
                      key={accent}
                      type="button"
                      aria-pressed={active}
                      data-swatch-accent={accent}
                      className={`bf-customizer-swatch${active ? " is-active" : ""}`}
                      onClick={() => onUpdate({ accent })}
                    >
                      <span aria-hidden="true" className="bf-customizer-swatch-dot" />
                      <span>{t(ACCENT_LABELS[accent])}</span>
                    </button>
                  );
                })}
              </div>
            </div>

            {capabilities.supportsStageLayout && (
              <SegmentedGroup
                label={t("playerLookSectionBackdrop")}
                value={effectiveLook.backdrop}
                options={PLAYER_LOOK_BACKDROPS.map((value) => ({
                  value,
                  label: t(BACKDROP_LABELS[value]),
                }))}
                onChange={(backdrop) => onUpdate({ backdrop })}
              />
            )}

            <SegmentedGroup
              label={t("playerLookSectionTitleScale")}
              value={effectiveLook.titleScale}
              options={PLAYER_LOOK_TITLE_SCALES.map((value) => ({
                value,
                label: t(TITLE_SCALE_LABELS[value]),
              }))}
              onChange={(titleScale) => onUpdate({ titleScale })}
            />
          </div>
        )}
      </div>
    </aside>
  );
}

function SegmentedGroup<T extends string>({
  label,
  value,
  options,
  columns,
  onChange,
}: {
  label: string;
  value: T;
  options: readonly { value: T; label: string }[];
  columns?: number;
  onChange: (value: T) => void;
}) {
  return (
    <div className="bf-customizer-group">
      <p className="bf-customizer-group-label">{label}</p>
      <div
        role="group"
        aria-label={label}
        className="bf-customizer-segmented"
        data-columns={columns ? String(columns) : undefined}
      >
        {options.map((option) => {
          const active = option.value === value;
          return (
            <button
              key={option.value}
              type="button"
              aria-pressed={active}
              className={`bf-customizer-seg-btn${active ? " is-active" : ""}`}
              onClick={() => onChange(option.value)}
            >
              {option.label}
            </button>
          );
        })}
      </div>
    </div>
  );
}
