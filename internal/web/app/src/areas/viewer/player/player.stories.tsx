import type { Meta, StoryObj } from "@storybook/react-vite";
import { ChevronRight } from "lucide-react";
import { useEffect, useRef, useState } from "react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import type { MediaCredit } from "@/lib/graphql/types";
import { createBackdropSvgDataUri, createSquareArtSvgDataUri } from "@/storybook/fixtures";
import { SUBTITLE_APPEARANCE_DEFAULTS, type SubtitleAppearance } from "../lib/subtitleAppearance";
import type { ChapterEntry } from "../lib/transport";
import type { PlayQueueItem } from "../lib/watchQueue";
import { AudioStage } from "./AudioStage";
import { AudioSyncPanel } from "./AudioSyncPanel";
import { ChapterList } from "./ChapterList";
import { MiniPlayer } from "./MiniPlayer";
import { NextInSequenceCard } from "./NextInSequenceCard";
import { NowPlayingDetails } from "./NowPlayingDetails";
import { PlayerCustomizerPanel } from "./PlayerCustomizerPanel";
import { PlayingNextCard } from "./PlayingNextCard";
import {
  PLAYER_LOOK_PRESETS,
  type PlayerLookConfig,
  type PlayerLookPatch,
  type PlayerLookPresetId,
} from "./playerLook";
import { ShortcutHelpOverlay } from "./ShortcutHelpOverlay";
import { SkippedOverlay } from "./SkippedOverlay";
import { SubtitleStylePanel } from "./SubtitleStylePanel";
import { UpNextDrawer } from "./UpNextDrawer";
import { VisualControls } from "./VisualControls";

const meta: Meta = {
  title: "Viewer/Player & Audio",
  tags: ["autodocs"],
};

export default meta;

type Story = StoryObj;

function buildQueue(count: number): PlayQueueItem[] {
  const titles = [
    "Overture for Sodium Lamps",
    "Platform Nine at Dusk",
    "Signal Box 14",
    "Rain on the Overpass",
    "Last Freight East",
    "Amber Glass",
    "Telemetry Waltz",
    "Harbour Foghorn",
    "Substation Hum",
    "Night Ferry to Bergen",
    "Morning Static",
  ];
  return Array.from({ length: count }, (_, index) => ({
    id: `q-trk-${index + 1}`,
    title:
      titles[index % titles.length] +
      (index >= titles.length ? ` (Take ${Math.floor(index / titles.length) + 1})` : ""),
    mediaClass: "audio",
  }));
}

const QUEUE_11 = buildQueue(11);
const QUEUE_46 = buildQueue(46);

const AUDIO_CREDITS: MediaCredit[] = [
  {
    entityID: "artist-clara",
    title: "Clara Vance",
    kind: "artist",
    archetype: "person",
    relation: "artist",
  },
  {
    entityID: "album-trains",
    title: "Tape Loops for Late Trains",
    kind: "album",
    archetype: "container",
    relation: "album",
  },
];

const AUDIO_ART_TRAINS = createSquareArtSvgDataUri(
  "Tape Loops for Late Trains",
  "Clara Vance · 24-bit / 96 kHz",
  "player-audio-trains",
);
const AUDIO_ART_NOCTURNES = createSquareArtSvgDataUri(
  "Nocturnes in Brass & Static",
  "Clara Vance · Vinyl Master",
  "player-audio-nocturnes",
);
const AUDIO_ART_OVERPASS = createSquareArtSvgDataUri(
  "Rain on the Overpass",
  "Clara Vance · Up Next",
  "player-audio-overpass",
);
const AUDIO_ART_MERIDIAN = createSquareArtSvgDataUri(
  "The Winter Meridian",
  "Northern Archive · Book 3",
  "player-audio-meridian",
);

export const AudioStageStudio: Story = {
  render: () => {
    const [index, setIndex] = useState(3);
    const current = QUEUE_11[index] ?? QUEUE_11[0];
    const upNext = QUEUE_11.slice(index + 1).map((item) => ({ id: item.id, title: item.title }));

    return (
      <div className="relative min-h-[720px] overflow-hidden rounded-[var(--radius-surface)] border border-[var(--border-hairline)] bg-[var(--bg-root)]">
        <AudioStage
          title={current.title}
          artworkURL={AUDIO_ART_TRAINS}
          credits={AUDIO_CREDITS}
          mediaID={current.id}
          trackKey={current.id}
          queuePosition={`${index + 1} of ${QUEUE_11.length}`}
          queueIndex={index}
          queueTotal={QUEUE_11.length}
          queueItems={QUEUE_11}
          onPickQueueItem={(picked) => {
            const nextIdx = QUEUE_11.findIndex((item) => item.id === picked.id);
            if (nextIdx >= 0) setIndex(nextIdx);
          }}
          look={PLAYER_LOOK_PRESETS.studio}
          words="none"
        >
          <NowPlayingDetails
            quality={{
              codec: "flac",
              sampleRate: 96000,
              bitDepth: 24,
              lossless: true,
              delivery: "direct",
            }}
            upNext={upNext}
            look={PLAYER_LOOK_PRESETS.studio}
            onPlay={(item) => {
              const nextIdx = QUEUE_11.findIndex((q) => q.id === item.id);
              if (nextIdx >= 0) setIndex(nextIdx);
            }}
            onSeeAll={() => {}}
          />
        </AudioStage>
      </div>
    );
  },
};

const CENTERED_VINYL_LOOK: PlayerLookConfig = {
  ...PLAYER_LOOK_PRESETS.centered,
  artworkShape: "vinyl",
  artworkSize: "lg",
  accent: "gold",
};

export const AudioStageCenteredVinyl: Story = {
  render: () => {
    const currentIndex = 17;
    const current = QUEUE_46[currentIndex] ?? QUEUE_46[0];
    const upNext = QUEUE_46.slice(currentIndex + 1, currentIndex + 4).map((item) => ({
      id: item.id,
      title: item.title,
    }));

    return (
      <div className="relative min-h-[960px] overflow-hidden rounded-[var(--radius-surface)] border border-[var(--border-hairline)] bg-[var(--bg-root)]">
        <AudioStage
          title={current.title}
          artworkURL={AUDIO_ART_NOCTURNES}
          credits={AUDIO_CREDITS}
          mediaID={current.id}
          trackKey={current.id}
          queuePosition={`${currentIndex + 1} of ${QUEUE_46.length}`}
          queueIndex={currentIndex}
          queueTotal={QUEUE_46.length}
          queueItems={QUEUE_46}
          look={CENTERED_VINYL_LOOK}
          words="none"
        >
          <NowPlayingDetails
            quality={{
              codec: "alac",
              sampleRate: 48000,
              bitDepth: 24,
              lossless: true,
              delivery: "direct",
            }}
            upNext={upNext}
            look={CENTERED_VINYL_LOOK}
          />
        </AudioStage>
      </div>
    );
  },
};

export const PlaylistDrawer: Story = {
  render: () => {
    const [currentID, setCurrentID] = useState(QUEUE_11[3].id);
    const [pinned, setPinned] = useState(true);
    const [skippedIDs, setSkippedIDs] = useState<Set<string>>(() => new Set([QUEUE_11[5].id]));

    return (
      <div className="space-y-3">
        <div className="flex flex-wrap items-center gap-3">
          <Badge variant="secondary" role="status">
            Mode: {pinned ? "Pinned" : "Floating"} · Skipped: {skippedIDs.size}
          </Badge>
        </div>
        <div className="relative min-h-[620px] overflow-hidden rounded-[var(--radius-surface)] border border-[var(--border-hairline)] bg-[var(--bg-root)]">
          <AudioStage
            title={QUEUE_11.find((item) => item.id === currentID)?.title ?? QUEUE_11[0].title}
            artworkURL={AUDIO_ART_TRAINS}
            credits={AUDIO_CREDITS}
            mediaID={currentID}
            playlistPinned={pinned}
            look={PLAYER_LOOK_PRESETS.studio}
            words="none"
          />
          <UpNextDrawer
            items={QUEUE_11}
            currentID={currentID}
            pinned={pinned}
            skippedIDs={skippedIDs}
            onPinToggle={() => setPinned((prev) => !prev)}
            onToggleSkip={(item) =>
              setSkippedIDs((prev) => {
                const next = new Set(prev);
                if (next.has(item.id)) next.delete(item.id);
                else next.add(item.id);
                return next;
              })
            }
            onPick={(item) => setCurrentID(item.id)}
            onClose={() => setPinned(false)}
          />
        </div>
      </div>
    );
  },
};

export const PlayingNextOverlay: Story = {
  render: () => {
    const [status, setStatus] = useState("Ready");

    return (
      <div className="grid gap-6 lg:grid-cols-2">
        <div className="relative min-h-[320px] overflow-hidden rounded-[var(--radius-surface)] border border-[var(--border-hairline)] bg-[var(--bg-root)] p-4 lg:col-span-2">
          <span className="text-dense text-[var(--text-muted)]">
            PlayingNextCard (countdown ring) · {status}
          </span>
          <PlayingNextCard
            title="Rain on the Overpass"
            artist="Clara Vance"
            artworkURL={AUDIO_ART_OVERPASS}
            remaining={7}
            onPlay={() => setStatus("Playing next track")}
            onDismiss={() => setStatus("Dismissed PlayingNextCard")}
          />
        </div>

        <div className="relative min-h-[220px] overflow-hidden rounded-[var(--radius-surface)] border border-[var(--border-hairline)] bg-[var(--bg-root)] p-4">
          <span className="text-dense text-[var(--text-muted)]">NextInSequenceCard</span>
          <NextInSequenceCard
            next={{
              container: {
                id: "series-northern",
                title: "Northern Archive Chronicles",
                sequence: "2",
              },
              item: {
                id: "book-3",
                kind: "media",
                mediaClass: "audio",
                title: "The Winter Meridian",
                artwork: { poster: AUDIO_ART_MERIDIAN },
              },
              sequence: "3",
            }}
            identity="story-profile"
            onDismiss={() => setStatus("Dismissed NextInSequenceCard")}
          />
        </div>

        <div className="relative min-h-[260px] overflow-hidden rounded-[var(--radius-surface)] border border-[var(--border-hairline)] bg-[var(--bg-root)] p-4">
          <span className="text-dense text-[var(--text-muted)]">
            Floating Skip Prompts &amp; SkippedOverlay · {status}
          </span>
          <div className="bf-transport has-skip-segment relative mt-4 min-h-[180px] rounded-[var(--radius-card)] bg-[var(--scrim)] p-4">
            <div className="flex flex-col items-end gap-2">
              <button
                type="button"
                data-segment-kind="recap"
                className="bf-control is-skip-segment"
                onClick={() => setStatus("Skipped Recap")}
              >
                <span>Skip Recap</span>
                <kbd className="bf-skip-segment-kbd" aria-hidden="true">
                  S
                </kbd>
                <ChevronRight aria-hidden="true" />
              </button>
              <button
                type="button"
                data-segment-kind="intro"
                className="bf-control is-skip-segment"
                onClick={() => setStatus("Skipped Intro")}
              >
                <span>Skip Intro</span>
                <kbd className="bf-skip-segment-kbd" aria-hidden="true">
                  S
                </kbd>
                <ChevronRight aria-hidden="true" />
              </button>
              <button
                type="button"
                data-segment-kind="credits"
                className="bf-control is-skip-segment"
                onClick={() => setStatus("Skipped Credits")}
              >
                <span>Skip Credits</span>
                <kbd className="bf-skip-segment-kbd" aria-hidden="true">
                  S
                </kbd>
                <ChevronRight aria-hidden="true" />
              </button>
            </div>
          </div>
          <SkippedOverlay
            segment={{
              segmentKind: "recap",
              startSeconds: 0,
              endSeconds: 42,
              title: "Previously On",
            }}
            onUndo={() => setStatus("Undid recap skip")}
            onDismiss={() => {}}
          />
        </div>
      </div>
    );
  },
};

export const PlayerCustomizer: Story = {
  render: () => {
    const [open, setOpen] = useState(true);
    const [look, setLook] = useState<PlayerLookConfig>(PLAYER_LOOK_PRESETS.studio);
    const isCustomized = JSON.stringify(look) !== JSON.stringify(PLAYER_LOOK_PRESETS.studio);

    function handleUpdate(patch: PlayerLookPatch) {
      setLook((prev) => ({ ...prev, ...patch, preset: "custom" }));
    }

    function handleApplyPreset(preset: PlayerLookPresetId) {
      setLook(PLAYER_LOOK_PRESETS[preset]);
    }

    return (
      <div className="space-y-3">
        <div className="flex items-center gap-3">
          <Button size="sm" variant="outline" onClick={() => setOpen((prev) => !prev)}>
            {open ? "Hide Customizer" : "Open Customizer"}
          </Button>
          <Badge variant="secondary" role="status">
            Preset: {look.preset} · Layout: {look.layout}
          </Badge>
        </div>
        <div className="relative min-h-[820px] overflow-hidden rounded-[var(--radius-surface)] border border-[var(--border-hairline)] bg-[var(--bg-root)]">
          <AudioStage
            title="Signal Box 14"
            artworkURL={AUDIO_ART_TRAINS}
            credits={AUDIO_CREDITS}
            mediaID="q-trk-3"
            queuePosition="3 of 11"
            queueIndex={2}
            queueTotal={11}
            queueItems={QUEUE_11}
            playlistPinned={open}
            look={look}
            words="none"
          >
            <NowPlayingDetails
              quality={{
                codec: "flac",
                sampleRate: 96000,
                bitDepth: 24,
                lossless: true,
                delivery: "direct",
              }}
              upNext={QUEUE_11.slice(3, 6).map((item) => ({ id: item.id, title: item.title }))}
              look={look}
            />
          </AudioStage>
          <PlayerCustomizerPanel
            open={open}
            onClose={() => setOpen(false)}
            libraryType="music"
            hasAudioStage
            look={look}
            hasLyrics
            hasQueue
            isCustomized={isCustomized}
            onUpdate={handleUpdate}
            onApplyPreset={handleApplyPreset}
            onReset={() => setLook(PLAYER_LOOK_PRESETS.studio)}
          />
        </div>
      </div>
    );
  },
};

export const SubtitleStyling: Story = {
  render: () => {
    const [open, setOpen] = useState(false);
    const [appearance, setAppearance] = useState<SubtitleAppearance>(SUBTITLE_APPEARANCE_DEFAULTS);
    const [syncOffset, setSyncOffset] = useState(0.2);

    useEffect(() => {
      setOpen(true);
    }, []);

    return (
      <div className="relative flex min-h-[720px] items-end justify-end rounded-[var(--radius-surface)] border border-[var(--border-hairline)] bg-[var(--bg-root)] p-6 pb-4">
        <div className="w-72">
          <SubtitleStylePanel
            open={open}
            onOpenChange={setOpen}
            appearance={appearance}
            onAppearanceChange={(field, value) =>
              setAppearance((prev) => ({ ...prev, [field]: value }))
            }
            syncOffset={syncOffset}
            nudgeSync={(delta) =>
              setSyncOffset((prev) =>
                Math.max(-10, Math.min(10, Number((prev + delta).toFixed(1)))),
              )
            }
            resetSync={() => setSyncOffset(0)}
            reset={() => {
              setAppearance(SUBTITLE_APPEARANCE_DEFAULTS);
              setSyncOffset(0);
            }}
            syncSupported
          />
        </div>
      </div>
    );
  },
};

const CHAPTERS: ChapterEntry[] = [
  {
    startSeconds: 0,
    title: "Prologue: Cold Orbit",
    thumbnailURL: createBackdropSvgDataUri("Prologue: Cold Orbit", "00:00", "chapter-prologue"),
    current: false,
  },
  {
    startSeconds: 312,
    title: "Station Four",
    thumbnailURL: createBackdropSvgDataUri("Station Four", "05:12", "chapter-station-four"),
    current: true,
  },
  { startSeconds: 945, title: "Solar Storm", thumbnailURL: null, current: false },
  { startSeconds: 1680, title: "Analog Recovery", thumbnailURL: null, current: false },
];

export const ChapterAndSyncControls: Story = {
  render: () => {
    const stageRef = useRef<HTMLDivElement | null>(null);
    const [syncOpen, setSyncOpen] = useState(false);
    const [shortcutOpen, setShortcutOpen] = useState(false);
    const [audioDelay, setAudioDelay] = useState(0.3);
    const [lastSeek, setLastSeek] = useState<number | null>(null);

    useEffect(() => {
      setShortcutOpen(true);
    }, []);

    return (
      <div className="space-y-6">
        <div className="flex flex-wrap items-center justify-between gap-4 rounded-[var(--radius-surface)] border border-[var(--border-hairline)] bg-[var(--bg-surface)] p-4">
          <div className="flex items-center gap-3">
            <ChapterList
              chapters={CHAPTERS}
              trickplay={null}
              trickplayBaseURL=""
              container={stageRef}
              onSeek={setLastSeek}
            />
            <VisualControls />
            <Button size="sm" variant="outline" onClick={() => setShortcutOpen((prev) => !prev)}>
              {shortcutOpen ? "Hide shortcuts" : "Show shortcuts (?)"}
            </Button>
            {lastSeek !== null && (
              <Badge variant="secondary" role="status">
                Seeked to {lastSeek}s
              </Badge>
            )}
          </div>

          <div className="w-64">
            <AudioSyncPanel
              open={syncOpen}
              onOpenChange={setSyncOpen}
              audioDelay={audioDelay}
              nudgeAudioDelay={(delta) =>
                setAudioDelay((prev) => Math.max(0, Math.min(5, Number((prev + delta).toFixed(1)))))
              }
              resetAudioDelay={() => setAudioDelay(0)}
              supported
            />
          </div>
        </div>

        <div
          ref={stageRef}
          className="relative min-h-[640px] overflow-hidden rounded-[var(--radius-surface)] border border-[var(--border-hairline)] bg-[var(--bg-root)] p-4"
        >
          <span className="text-dense text-[var(--text-muted)]">
            Stage overlay portal target (chapters menu &amp; shortcut sheet)
          </span>
          <ShortcutHelpOverlay
            open={shortcutOpen}
            onOpenChange={setShortcutOpen}
            container={stageRef}
            skipBack={10}
            skipForward={30}
          />
        </div>
      </div>
    );
  },
};

export const DockedMiniPlayer: Story = {
  render: () => {
    const videoRef = useRef<HTMLVideoElement | null>(null);
    return (
      <div className="relative min-h-[160px] rounded-[var(--radius-surface)] border border-[var(--border-hairline)] bg-[var(--bg-root)] p-4">
        <video ref={videoRef} className="hidden" />
        <p className="text-sm text-[var(--text-secondary)]">
          Docked bottom audio bar with seamless 1-click maximize to the full player.
        </p>
        <MiniPlayer
          videoRef={videoRef}
          title="Platform Nine at Dusk"
          credits={AUDIO_CREDITS}
          artworkURL={AUDIO_ART_TRAINS}
          mediaID="q-trk-2"
          songScale={1}
          durationSeconds={242}
          nextTitle="Signal Box 14"
          onNext={() => {}}
          onOpen={() => {}}
          onStop={() => {}}
        />
      </div>
    );
  },
};
