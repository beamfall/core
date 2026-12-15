import type { Meta, StoryObj } from "@storybook/react-vite";
import { ListMusic, Pause, Play, Repeat, Shuffle, SkipBack, SkipForward } from "lucide-react";
import { useCallback, useEffect, useMemo, useState } from "react";
import { expect, userEvent, waitFor, within } from "storybook/test";
import { HostGraphs, LiveSessions } from "@/areas/console/sections/Dashboard";
import { Devices } from "@/areas/console/sections/Devices";
import { Health } from "@/areas/console/sections/Health";
import { Plugins } from "@/areas/console/sections/Plugins";
import { LibrariesPage } from "@/areas/manage/pages/LibrariesPage";
import { UnmatchedPage } from "@/areas/manage/pages/UnmatchedPage";
import { ItemActions } from "@/areas/viewer/actions";
import { CastRow } from "@/areas/viewer/components/CastRow";
import { EntityMasterDetailBrowse } from "@/areas/viewer/components/EntityMasterDetailBrowse";
import { PluginSurfaceRenderer } from "@/areas/viewer/components/PluginSurfaceRenderer";
import { ContainerTracks } from "@/areas/viewer/components/TrackList";
import { fetchMedia, fetchMediaDetailFields } from "@/areas/viewer/lib/mediaDetail";
import { audioQueue, type TrackRow } from "@/areas/viewer/lib/trackList";
import { AudioStage } from "@/areas/viewer/player/AudioStage";
import { NowPlayingDetails } from "@/areas/viewer/player/NowPlayingDetails";
import { PLAYER_LOOK_PRESETS } from "@/areas/viewer/player/playerLook";
import { UpNextDrawer } from "@/areas/viewer/player/UpNextDrawer";
import { WaveformBars } from "@/areas/viewer/player/WaveformBars";
import { StatusChip } from "@/components/beamfall/workbench";
import { InlineAlert } from "@/components/layout";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Skeleton } from "@/components/ui/skeleton";
import { Tabs } from "@/components/ui/tabs";
import { fetchEntity, fetchMediaForEntity, fetchSourceItems } from "@/lib/graphql";
import { fetchPluginSurfaces } from "@/lib/graphql/pluginSurfaces";
import type {
  EntityFieldInfo,
  EntityInfo,
  GenericMediaInfo,
  PluginSurfaceDescriptor,
  SourceItem,
} from "@/lib/graphql/types";
import { STORY_TRACK_PEAKS } from "./fixtures";
import type { StoryDataState } from "./mockApi";
import {
  StoryDataDecorator,
  StorySessionProvider,
  useIsStoryDataDecoratorActive,
  useStoryDataState,
} from "./StoryDataDecorator";

function StoryDecoratorBridge({
  dataState,
  children,
}: {
  dataState: StoryDataState;
  children: React.ReactNode;
}) {
  const outerActive = useIsStoryDataDecoratorActive();
  const content = <StorySessionProvider>{children}</StorySessionProvider>;
  if (outerActive) return content;
  return <StoryDataDecorator dataState={dataState}>{content}</StoryDataDecorator>;
}

const meta: Meta = {
  title: "Interactive States/Beamfall App",
  tags: ["autodocs"],
  decorators: [
    (Story, context) => {
      const dataState =
        (context.globals.dataState as StoryDataState | undefined) ??
        (context.parameters.dataState as StoryDataState | undefined) ??
        "populated";
      return (
        <StoryDecoratorBridge dataState={dataState}>
          <Story />
        </StoryDecoratorBridge>
      );
    },
  ],
};

export default meta;

type Story = StoryObj;

function effectivePlayState(context: {
  globals?: Record<string, unknown>;
  parameters?: Record<string, unknown>;
}): StoryDataState {
  const fromGlobals = context.globals?.dataState as StoryDataState | undefined;
  const fromParams = context.parameters?.dataState as StoryDataState | undefined;
  return fromGlobals ?? fromParams ?? "populated";
}

function StateBanner({ area, label }: { area: string; label: string }) {
  const dataState = useStoryDataState();
  const tone =
    dataState === "error"
      ? "red"
      : dataState === "degraded"
        ? "amber"
        : dataState === "empty"
          ? "neutral"
          : dataState === "loading"
            ? "cyan"
            : "green";

  return (
    <div className="mb-4 flex flex-wrap items-center justify-between gap-2 rounded-lg border border-[var(--border-hairline)] bg-[var(--bg-surface)] px-4 py-2.5">
      <div className="flex items-center gap-2">
        <Badge variant="outline">{area}</Badge>
        <h1 className="text-base font-semibold text-[var(--text-primary)]">{label}</h1>
      </div>
      <StatusChip tone={tone}>{`State: ${dataState}`}</StatusChip>
    </div>
  );
}

function StoryErrorPanel({
  title,
  description,
  onRetry,
}: {
  title: string;
  description: string;
  onRetry: () => void;
}) {
  return (
    <div className="space-y-3 rounded-xl border border-[var(--border-hairline)] bg-[var(--bg-surface)] p-4">
      <InlineAlert tone="danger">
        <p className="font-semibold">{title}</p>
        <p className="text-xs opacity-90">{description}</p>
      </InlineAlert>
      <Button size="sm" variant="outline" onClick={onRetry}>
        Retry
      </Button>
    </div>
  );
}

function StoryEmptyPanel({ title, description }: { title: string; description: string }) {
  return (
    <div className="rounded-xl border border-dashed border-[var(--border-hairline)] bg-[var(--bg-surface)] p-6 text-center">
      <p className="text-sm font-medium text-[var(--text-primary)]">{title}</p>
      <p className="mt-1 text-xs text-[var(--text-secondary)]">{description}</p>
    </div>
  );
}

// ---------------------------------------------------------------------------
// 1. Viewer: Library Browse / Entity Master-Detail
// ---------------------------------------------------------------------------

function ViewerMasterDetailInteractive() {
  const dataState = useStoryDataState();
  const [entity, setEntity] = useState<EntityInfo | null>(null);
  const [items, setItems] = useState<SourceItem[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [retryTick, setRetryTick] = useState(0);

  const load = useCallback(async (signal: AbortSignal) => {
    setLoading(true);
    setError(null);
    try {
      const [fetchedEntity, fetchedItems] = await Promise.all([
        fetchEntity("col-arctic-cinema", signal),
        fetchSourceItems(
          {
            kind: "all-items",
            libraryID: "lib-films",
            entityID: "",
            fieldFilters: null,
            entityFilter: null,
            limit: 40,
            offset: 0,
          },
          signal,
        ),
      ]);
      if (signal.aborted) return;
      setEntity(fetchedEntity);
      setItems(fetchedItems);
    } catch (err) {
      if (signal.aborted) return;
      setError(err instanceof Error ? err.message : "Failed to load collection");
    } finally {
      if (!signal.aborted) setLoading(false);
    }
  }, []);

  useEffect(() => {
    const controller = new AbortController();
    void load(controller.signal);
    return () => controller.abort();
  }, [load, retryTick]);

  return (
    <div className="mx-auto max-w-[1680px]">
      <StateBanner area="Viewer" label="Library Browse & Entity Master-Detail" />
      {dataState === "degraded" && !loading && !error && (
        <div className="mb-4">
          <InlineAlert tone="warning">
            <p className="font-semibold">Partial artwork index</p>
            <p>Some upstream poster slots are offline; fallback cards remain browsable.</p>
          </InlineAlert>
        </div>
      )}
      {loading ? (
        <div className="grid gap-4 md:grid-cols-3" aria-busy="true" aria-label="Loading library">
          {["sk-1", "sk-2", "sk-3", "sk-4", "sk-5", "sk-6"].map((key) => (
            <div
              key={key}
              className="space-y-2 rounded-lg border border-[var(--border-hairline)] bg-[var(--bg-surface)] p-3"
            >
              <Skeleton className="h-44 w-full" />
              <Skeleton className="h-4 w-3/4" />
              <Skeleton className="h-3 w-1/2" />
            </div>
          ))}
        </div>
      ) : error ? (
        <StoryErrorPanel
          title="Could not load library catalog"
          description={error}
          onRetry={() => setRetryTick((n) => n + 1)}
        />
      ) : items.length === 0 ? (
        <StoryEmptyPanel
          title="No items in this collection"
          description="Try switching the Data State toolbar back to Populated or add media to this library."
        />
      ) : (
        <EntityMasterDetailBrowse
          entity={entity}
          items={items}
          label="Cinema Collection"
          heading={entity?.title ?? "Cinema"}
          headingCount={items.length}
        />
      )}
    </div>
  );
}

export const ViewerLibraryMasterDetail: Story = {
  render: () => <ViewerMasterDetailInteractive />,
  play: async ({ canvasElement, globals, parameters }) => {
    const mode = effectivePlayState({ globals, parameters });
    const canvas = within(canvasElement);
    if (mode === "loading") {
      await waitFor(() => expect(canvas.getByLabelText("Loading library")).toBeInTheDocument());
      return;
    }
    if (mode === "error") {
      await waitFor(() =>
        expect(canvas.getByRole("button", { name: /retry/i })).toBeInTheDocument(),
      );
      return;
    }
    if (mode === "empty") {
      await waitFor(() =>
        expect(canvas.getByText(/no items in this collection/i)).toBeInTheDocument(),
      );
      return;
    }

    const searchInput = await canvas.findByPlaceholderText(/filter/i);
    await userEvent.clear(searchInput);
    await userEvent.type(searchInput, "Meridian");
    await waitFor(() => {
      expect(canvas.getAllByText("The Meridian Protocol").length).toBeGreaterThan(0);
    });
    await userEvent.clear(searchInput);
  },
};

// ---------------------------------------------------------------------------
// 2. Viewer: Media Detail & Episodes / Lossless Tracks
// ---------------------------------------------------------------------------

function ViewerMediaDetailInteractive() {
  const dataState = useStoryDataState();
  const [viewMode, setViewMode] = useState<"film" | "series" | "album">("film");
  const [media, setMedia] = useState<GenericMediaInfo | null>(null);
  const [fields, setFields] = useState<EntityFieldInfo[]>([]);
  const [showEntity, setShowEntity] = useState<EntityInfo | null>(null);
  const [episodes, setEpisodes] = useState<SourceItem[]>([]);
  const [albumTracks, setAlbumTracks] = useState<SourceItem[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [retryTick, setRetryTick] = useState(0);

  useEffect(() => {
    const controller = new AbortController();
    setLoading(true);
    setError(null);
    (async () => {
      try {
        const [film, filmFields, show, showEpisodes, tracks] = await Promise.all([
          fetchMedia("film-meridian", controller.signal),
          fetchMediaDetailFields("film-meridian", controller.signal),
          fetchEntity("show-northern-array", controller.signal),
          fetchMediaForEntity("show-northern-array", controller.signal),
          fetchMediaForEntity("album-trains", controller.signal),
        ]);
        if (controller.signal.aborted) return;
        setMedia(film);
        setFields(filmFields);
        setShowEntity(show);
        setEpisodes(showEpisodes);
        setAlbumTracks(tracks);
      } catch (err) {
        if (controller.signal.aborted) return;
        setError(err instanceof Error ? err.message : "Failed to load media detail");
      } finally {
        if (!controller.signal.aborted) setLoading(false);
      }
    })();
    return () => controller.abort();
  }, [retryTick]);

  const trackRows = useMemo<TrackRow[]>(
    () => albumTracks.map((item, idx) => ({ item, number: item.index ?? idx + 1 })),
    [albumTracks],
  );

  return (
    <div className="mx-auto max-w-5xl space-y-4">
      <StateBanner area="Viewer" label="Media Detail, Episodes & Lossless Tracks" />
      <Tabs.Root
        value={viewMode}
        onValueChange={(value) => setViewMode(value as "film" | "series" | "album")}
      >
        <Tabs.List
          aria-label="Detail view"
          className="inline-flex flex-wrap gap-1 rounded-[var(--radius-field)] border border-[var(--border-hairline)] bg-[var(--bg-surface)] p-1"
        >
          {(
            [
              ["film", "Film Detail"],
              ["series", "Series & Episodes"],
              ["album", "Lossless FLAC Album"],
            ] as const
          ).map(([value, label]) => (
            <Tabs.Tab
              key={value}
              value={value}
              className="rounded-[calc(var(--radius-field)-3px)] px-3 py-1.5 text-sm font-medium text-[var(--text-muted)] transition-colors hover:text-[var(--text-primary)] data-[selected]:bg-[var(--bg-raised)] data-[selected]:font-semibold data-[selected]:text-[var(--text-primary)] data-[selected]:shadow-[inset_0_1px_0_var(--surface-highlight),var(--elevation-1)]"
            >
              {label}
            </Tabs.Tab>
          ))}
        </Tabs.List>
      </Tabs.Root>

      {dataState === "degraded" && !loading && !error && (
        <InlineAlert tone="warning">
          <p className="font-semibold">Metadata attribution degraded</p>
          <p>Showing locally cached media fields while upstream scraper recovers.</p>
        </InlineAlert>
      )}

      {loading ? (
        <div
          className="space-y-3 rounded-xl border border-[var(--border-hairline)] bg-[var(--bg-surface)] p-5"
          aria-busy="true"
        >
          <Skeleton className="h-7 w-1/3" />
          <Skeleton className="h-4 w-2/3" />
          <Skeleton className="h-32 w-full" />
        </div>
      ) : error ? (
        <StoryErrorPanel
          title="Could not load media details"
          description={error}
          onRetry={() => setRetryTick((n) => n + 1)}
        />
      ) : !media && viewMode === "film" ? (
        <StoryEmptyPanel
          title="Media item not found"
          description="No media metadata was returned for this entry."
        />
      ) : viewMode === "film" && media ? (
        <section className="space-y-6 rounded-xl border border-[var(--border-hairline)] bg-[var(--bg-surface)] p-5">
          <div className="flex flex-col gap-5 md:flex-row">
            {media.artworkSlots?.poster && (
              <img
                src={media.artworkSlots.poster}
                alt={media.title}
                className="h-60 w-40 shrink-0 rounded-lg border border-[var(--border-hairline)] object-cover"
              />
            )}
            <div className="min-w-0 flex-1 space-y-3">
              <div className="flex flex-wrap items-center gap-2">
                <h2 className="text-xl font-semibold text-[var(--text-primary)]">{media.title}</h2>
                {media.year && <Badge variant="secondary">{media.year}</Badge>}
                {media.classLabel && <Badge variant="outline">{String(media.classLabel)}</Badge>}
              </div>
              {media.summary && (
                <p className="text-sm leading-relaxed text-[var(--text-secondary)]">
                  {media.summary}
                </p>
              )}
              <ItemActions target={{ mediaID: media.id }} favorite favorited={media.favorited} />
              {fields.length > 0 && (
                <dl className="grid gap-2 pt-2 sm:grid-cols-2">
                  {fields.map((field) => (
                    <div
                      key={field.name}
                      className="rounded-md border border-[var(--border-hairline)] px-3 py-2"
                    >
                      <dt className="text-xs text-[var(--text-muted)]">
                        {typeof field.label === "string" ? field.label : field.name}
                      </dt>
                      <dd className="text-sm font-medium text-[var(--text-primary)]">
                        {field.value}
                      </dd>
                    </div>
                  ))}
                </dl>
              )}
            </div>
          </div>
          {media.credits && media.credits.length > 0 && (
            <CastRow credits={media.credits} castHeading="Cast & Crew" />
          )}
        </section>
      ) : viewMode === "series" ? (
        <section className="space-y-4 rounded-xl border border-[var(--border-hairline)] bg-[var(--bg-surface)] p-5">
          <h2 className="text-lg font-semibold text-[var(--text-primary)]">
            {showEntity?.title ?? "Northern Array"}
          </h2>
          {episodes.length === 0 ? (
            <StoryEmptyPanel
              title="No episodes available"
              description="No episodes returned for this series."
            />
          ) : (
            <ul className="space-y-3">
              {episodes.map((ep) => (
                <li
                  key={ep.id}
                  className="flex flex-col gap-3 rounded-lg border border-[var(--border-hairline)] bg-[var(--bg-root)] p-3 sm:flex-row sm:items-center"
                >
                  {ep.artwork?.poster && (
                    <img
                      src={ep.artwork.poster}
                      alt={ep.title}
                      className="h-20 w-36 shrink-0 rounded object-cover"
                    />
                  )}
                  <div className="min-w-0 flex-1">
                    <p className="text-xs text-[var(--text-muted)]">
                      {typeof ep.subtitle === "object" && ep.subtitle
                        ? ep.subtitle.en
                        : `Episode ${ep.index ?? ""}`}
                    </p>
                    <h3 className="font-medium text-[var(--text-primary)]">{ep.title}</h3>
                    {ep.summary && (
                      <p className="mt-1 line-clamp-2 text-xs text-[var(--text-secondary)]">
                        {ep.summary}
                      </p>
                    )}
                  </div>
                  <ItemActions target={{ mediaID: ep.id }} favorite />
                </li>
              ))}
            </ul>
          )}
        </section>
      ) : (
        <section className="space-y-4 rounded-xl border border-[var(--border-hairline)] bg-[var(--bg-surface)] p-5">
          {trackRows.length === 0 ? (
            <StoryEmptyPanel title="No tracks found" description="Album track listing is empty." />
          ) : (
            <ContainerTracks
              tracks={trackRows}
              title="Tape Loops for Late Trains (24-bit / 96 kHz FLAC)"
            />
          )}
        </section>
      )}
    </div>
  );
}

export const ViewerMediaDetailAndEpisodes: Story = {
  render: () => <ViewerMediaDetailInteractive />,
  play: async ({ canvasElement, globals, parameters }) => {
    const mode = effectivePlayState({ globals, parameters });
    const canvas = within(canvasElement);
    if (mode === "loading" || mode === "error" || mode === "empty") return;

    await waitFor(() => expect(canvas.getByText("The Meridian Protocol")).toBeInTheDocument());
    await userEvent.click(canvas.getByRole("tab", { name: /series & episodes/i }));
    await waitFor(() => expect(canvas.getByText("Cold Carrier")).toBeInTheDocument());
    await userEvent.click(canvas.getByRole("tab", { name: /lossless flac album/i }));
    await waitFor(() => expect(canvas.getByText("Overture for Sodium Lamps")).toBeInTheDocument());
  },
};

// ---------------------------------------------------------------------------
// 3. Viewer: Interactive Player + UpNext Playlist State
// ---------------------------------------------------------------------------

function formatAudioTime(seconds: number): string {
  const whole = Math.max(0, Math.floor(seconds));
  const mins = Math.floor(whole / 60);
  const secs = String(whole % 60).padStart(2, "0");
  return `${mins}:${secs}`;
}

function ViewerPlayerUpNextInteractive() {
  const dataState = useStoryDataState();
  const [tracks, setTracks] = useState<SourceItem[]>([]);
  const [currentIndex, setCurrentIndex] = useState(0);
  const [playing, setPlaying] = useState(true);
  const [shuffle, setShuffle] = useState(false);
  const [repeat, setRepeat] = useState(false);
  const [drawerOpen, setDrawerOpen] = useState(true);
  const [pinned, setPinned] = useState(true);
  const [skippedIDs, setSkippedIDs] = useState<Set<string>>(() => new Set());
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [retryTick, setRetryTick] = useState(0);

  useEffect(() => {
    const controller = new AbortController();
    setLoading(true);
    setError(null);
    fetchSourceItems(
      {
        kind: "all-items",
        libraryID: "lib-music",
        entityID: "",
        fieldFilters: null,
        entityFilter: null,
        limit: 20,
        offset: 0,
      },
      controller.signal,
    )
      .then((list) => {
        if (controller.signal.aborted) return;
        setTracks(list);
        setCurrentIndex(0);
      })
      .catch((err) => {
        if (controller.signal.aborted) return;
        setError(err instanceof Error ? err.message : "Failed to load playback queue");
      })
      .finally(() => {
        if (!controller.signal.aborted) setLoading(false);
      });
    return () => controller.abort();
  }, [retryTick]);

  const queueItems = useMemo(() => audioQueue(tracks), [tracks]);
  const currentTrack = queueItems[currentIndex] ?? queueItems[0];
  const currentSource = tracks[currentIndex] ?? tracks[0];
  const upNext = useMemo(
    () => queueItems.slice(currentIndex + 1).map((item) => ({ id: item.id, title: item.title })),
    [queueItems, currentIndex],
  );
  const peaks = currentTrack ? (STORY_TRACK_PEAKS[currentTrack.id] ?? null) : null;
  const durationSeconds = currentSource?.durationSeconds ?? 210;
  const elapsedSeconds = Math.round(durationSeconds * 0.38);

  return (
    <div className="mx-auto max-w-[1680px]">
      <StateBanner area="Viewer" label="Audio Stage, Waveform & UpNext Queue" />
      {loading ? (
        <div
          className="space-y-4 rounded-xl border border-[var(--border-hairline)] bg-[var(--bg-surface)] p-6"
          aria-busy="true"
        >
          <div className="flex items-center gap-4">
            <Skeleton className="h-28 w-28 rounded-lg" />
            <div className="flex-1 space-y-2">
              <Skeleton className="h-6 w-1/3" />
              <Skeleton className="h-4 w-1/4" />
            </div>
          </div>
          <Skeleton className="h-12 w-full" />
        </div>
      ) : error ? (
        <StoryErrorPanel
          title="Playback queue unavailable"
          description={error}
          onRetry={() => setRetryTick((n) => n + 1)}
        />
      ) : !currentTrack ? (
        <StoryEmptyPanel
          title="Playback queue is empty"
          description="Select an album or track to begin lossless playback."
        />
      ) : (
        <div
          className={
            drawerOpen ? "grid gap-4 lg:grid-cols-[minmax(0,1fr)_340px]" : "grid gap-4 grid-cols-1"
          }
        >
          <div className="bf-media bf-player-preview-stage overflow-hidden rounded-[var(--radius-surface)] border border-[var(--border-hairline)] bg-[var(--scrim)] text-[var(--on-scrim)] shadow-[var(--elevation-2)]">
            {dataState === "degraded" && (
              <div className="relative z-10 px-4 pt-4">
                <InlineAlert tone="warning">
                  <p className="font-semibold">Transcoded fallback</p>
                  <p>Direct lossless path throttled; streaming AAC 256 kbps fallback.</p>
                </InlineAlert>
              </div>
            )}
            <AudioStage
              title={currentTrack.title}
              artworkURL={currentSource?.artworkSlots?.poster ?? ""}
              credits={[
                {
                  entityID: "person-clara",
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
              ]}
              mediaID={currentTrack.id}
              trackKey={currentTrack.id}
              queuePosition={`${currentIndex + 1} of ${queueItems.length}`}
              queueIndex={currentIndex}
              queueTotal={queueItems.length}
              queueItems={queueItems}
              playlistPinned={pinned}
              look={PLAYER_LOOK_PRESETS.studio}
              onPickQueueItem={(picked) => {
                const idx = queueItems.findIndex((q) => q.id === picked.id);
                if (idx >= 0) setCurrentIndex(idx);
              }}
            >
              <div className="mt-3 w-full max-w-md space-y-2">
                <div className="relative flex h-9 w-full items-center overflow-hidden">
                  <WaveformBars points={peaks} progressPercent={38} playing={playing} />
                </div>
                <div className="flex items-center justify-between text-xs tabular-nums text-[var(--on-scrim-muted)]">
                  <span>{formatAudioTime(elapsedSeconds)}</span>
                  <span>{formatAudioTime(durationSeconds)}</span>
                </div>
              </div>
              <NowPlayingDetails
                quality={
                  dataState === "degraded"
                    ? {
                        codec: "aac",
                        sampleRate: 48000,
                        bitDepth: 16,
                        lossless: false,
                        delivery: "transcode",
                      }
                    : {
                        codec: "flac",
                        sampleRate: 96000,
                        bitDepth: 24,
                        lossless: true,
                        delivery: "direct",
                      }
                }
                upNext={upNext}
                look={PLAYER_LOOK_PRESETS.studio}
                onPlay={(picked) => {
                  const idx = queueItems.findIndex((q) => q.id === picked.id);
                  if (idx >= 0) setCurrentIndex(idx);
                }}
                onSeeAll={() => setDrawerOpen(true)}
              />
            </AudioStage>
            <div className="relative z-10 flex flex-wrap items-center justify-between gap-2 border-t border-[var(--border-hairline)] bg-[var(--scrim-raised)] px-4 py-3">
              <div className="flex items-center gap-1">
                <Button
                  type="button"
                  variant="ghost"
                  size="icon-sm"
                  aria-label="Shuffle"
                  aria-pressed={shuffle}
                  className={shuffle ? "text-[var(--accent)]" : "text-[var(--on-scrim-muted)]"}
                  onClick={() => setShuffle((s) => !s)}
                >
                  <Shuffle aria-hidden />
                </Button>
                <Button
                  type="button"
                  variant="ghost"
                  size="icon-sm"
                  aria-label="Repeat"
                  aria-pressed={repeat}
                  className={repeat ? "text-[var(--accent)]" : "text-[var(--on-scrim-muted)]"}
                  onClick={() => setRepeat((r) => !r)}
                >
                  <Repeat aria-hidden />
                </Button>
              </div>
              <div className="flex items-center gap-2">
                <Button
                  type="button"
                  variant="ghost"
                  size="icon-sm"
                  aria-label="Previous track"
                  disabled={currentIndex === 0}
                  onClick={() => setCurrentIndex((i) => Math.max(0, i - 1))}
                >
                  <SkipBack aria-hidden />
                </Button>
                <Button
                  type="button"
                  size="icon"
                  aria-label={playing ? "Pause" : "Play"}
                  onClick={() => setPlaying((p) => !p)}
                >
                  {playing ? <Pause aria-hidden /> : <Play aria-hidden />}
                </Button>
                <Button
                  type="button"
                  variant="ghost"
                  size="icon-sm"
                  aria-label="Next track"
                  disabled={currentIndex >= queueItems.length - 1}
                  onClick={() => setCurrentIndex((i) => Math.min(queueItems.length - 1, i + 1))}
                >
                  <SkipForward aria-hidden />
                </Button>
              </div>
              <Button
                type="button"
                variant="outline"
                size="sm"
                aria-pressed={drawerOpen}
                onClick={() => setDrawerOpen((open) => !open)}
              >
                <ListMusic aria-hidden />
                Playlist
              </Button>
            </div>
          </div>
          {drawerOpen && (
            <div className="bf-media bf-player-preview-drawer overflow-hidden rounded-[var(--radius-surface)] border border-[var(--border-hairline)] bg-[var(--scrim-raised)] shadow-[var(--elevation-2)]">
              <UpNextDrawer
                items={queueItems}
                currentID={currentTrack.id}
                pinned={pinned}
                skippedIDs={skippedIDs}
                onToggleSkip={(item) => {
                  setSkippedIDs((prev) => {
                    const next = new Set(prev);
                    if (next.has(item.id)) next.delete(item.id);
                    else next.add(item.id);
                    return next;
                  });
                }}
                onPinToggle={() => setPinned((p) => !p)}
                onPick={(picked) => {
                  const idx = queueItems.findIndex((q) => q.id === picked.id);
                  if (idx >= 0) setCurrentIndex(idx);
                }}
                onClose={() => setDrawerOpen(false)}
              />
            </div>
          )}
        </div>
      )}
    </div>
  );
}

export const ViewerPlayerAndUpNext: Story = {
  render: () => <ViewerPlayerUpNextInteractive />,
  play: async ({ canvasElement, globals, parameters }) => {
    const mode = effectivePlayState({ globals, parameters });
    const canvas = within(canvasElement);
    if (mode === "loading" || mode === "error" || mode === "empty") return;

    await waitFor(() =>
      expect(canvas.getAllByText("Overture for Sodium Lamps").length).toBeGreaterThan(0),
    );
    const nextTrackButton = await canvas.findByRole("button", {
      name: /^Play Platform Nine at Dusk$/i,
    });
    await userEvent.click(nextTrackButton);
    await waitFor(() => {
      expect(canvas.getByText(/2 of 8/)).toBeInTheDocument();
    });
  },
};

// ---------------------------------------------------------------------------
// 4. Console: Live Server Health & Overview (Populated vs Degraded vs Error)
// ---------------------------------------------------------------------------

export const ConsoleServerHealthAndOverview: Story = {
  render: () => (
    <div className="mx-auto max-w-6xl space-y-6">
      <StateBanner area="Console" label="Server Health, Live Sessions & Host Metrics" />
      <LiveSessions />
      <HostGraphs />
      <Health />
    </div>
  ),
  play: async ({ canvasElement, globals, parameters }) => {
    const mode = effectivePlayState({ globals, parameters });
    const canvas = within(canvasElement);
    if (mode === "loading") return;
    if (mode === "error") {
      await waitFor(() =>
        expect(canvas.getAllByRole("button", { name: /retry/i }).length).toBeGreaterThan(0),
      );
      return;
    }
    if (mode === "empty") {
      await waitFor(() => expect(canvas.getByText("Cinema")).toBeInTheDocument());
      return;
    }
    await waitFor(() => {
      expect(canvas.getByText("Living Room Apple TV")).toBeInTheDocument();
      expect(canvas.getByText("Cinema")).toBeInTheDocument();
    });
  },
};

export const ConsoleServerHealthDegraded: Story = {
  parameters: {
    dataState: "degraded",
  },
  render: () => (
    <div className="mx-auto max-w-6xl space-y-6">
      <StateBanner area="Console" label="Degraded Host Telemetry & Library Health Warnings" />
      <InlineAlert tone="warning">
        <p className="font-semibold">Elevated host load &amp; metadata errors</p>
        <p>CPU utilization is above 85% and Series scraper reported upstream failures.</p>
      </InlineAlert>
      <HostGraphs />
      <Health />
    </div>
  ),
};

// ---------------------------------------------------------------------------
// 5. Console: Plugins & Devices Management
// ---------------------------------------------------------------------------

export const ConsolePluginsAndDevices: Story = {
  render: () => (
    <div className="mx-auto max-w-6xl space-y-8">
      <StateBanner area="Console" label="Plugins & Enrolled Devices Management" />
      <Plugins suppressAddonSurfaces={false} />
      <Devices />
    </div>
  ),
  play: async ({ canvasElement, globals, parameters }) => {
    const mode = effectivePlayState({ globals, parameters });
    const canvas = within(canvasElement);
    if (mode === "loading" || mode === "error" || mode === "empty") return;

    await waitFor(() => {
      expect(canvas.getByText("TMDB Film & Series")).toBeInTheDocument();
      expect(canvas.getByText("Living Room Apple TV 4K")).toBeInTheDocument();
    });
  },
};

// ---------------------------------------------------------------------------
// 6. Manage: Unmatched Record Inbox & Library Manager
// ---------------------------------------------------------------------------

export const ManageUnmatchedInbox: Story = {
  render: () => (
    <div className="mx-auto max-w-6xl">
      <StateBanner area="Manage" label="Unmatched Record Inbox" />
      <UnmatchedPage />
    </div>
  ),
  play: async ({ canvasElement, globals, parameters }) => {
    const mode = effectivePlayState({ globals, parameters });
    const canvas = within(canvasElement);
    if (mode === "loading") return;
    if (mode === "error") {
      await waitFor(() =>
        expect(canvas.getByRole("button", { name: /retry/i })).toBeInTheDocument(),
      );
      return;
    }
    if (mode === "empty") {
      await waitFor(() => expect(canvas.queryByText(/Night Ferry/i)).not.toBeInTheDocument());
      return;
    }

    await waitFor(() => {
      expect(canvas.getAllByText(/Night Ferry/i).length).toBeGreaterThan(0);
    });
    const filterInput = canvas.getByRole("searchbox");
    await userEvent.type(filterInput, "Aurora");
    await waitFor(() => {
      expect(canvas.getAllByText(/Aurora Signal/i).length).toBeGreaterThan(0);
    });
    await userEvent.clear(filterInput);
  },
};

export const ManageUnmatchedEmpty: Story = {
  parameters: {
    dataState: "empty",
  },
  render: () => (
    <div className="mx-auto max-w-6xl">
      <StateBanner area="Manage" label="Unmatched Record Inbox (Empty)" />
      <UnmatchedPage />
    </div>
  ),
};

export const ManageUnmatchedError: Story = {
  parameters: {
    dataState: "error",
  },
  render: () => (
    <div className="mx-auto max-w-6xl">
      <StateBanner area="Manage" label="Unmatched Record Inbox (Error)" />
      <UnmatchedPage />
    </div>
  ),
};

export const ManageLibraryManager: Story = {
  render: () => (
    <div className="mx-auto max-w-6xl">
      <StateBanner area="Manage" label="Library Manager & Source Health" />
      <LibrariesPage renameEnabled />
    </div>
  ),
};

// ---------------------------------------------------------------------------
// 7. Plugins: Interactive PluginSurfaceRenderer
// ---------------------------------------------------------------------------

function PluginsSurfaceInteractive() {
  const dataState = useStoryDataState();
  const [surfaces, setSurfaces] = useState<PluginSurfaceDescriptor[]>([]);
  const [selectedIndex, setSelectedIndex] = useState(0);
  const [query, setQuery] = useState("");
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [retryTick, setRetryTick] = useState(0);

  useEffect(() => {
    let alive = true;
    setLoading(true);
    setError(null);
    fetchPluginSurfaces(undefined, "en")
      .then((list) => {
        if (!alive) return;
        setSurfaces(list);
        setSelectedIndex(0);
      })
      .catch((err) => {
        if (!alive) return;
        setError(err instanceof Error ? err.message : "Failed to load plugin surfaces");
      })
      .finally(() => {
        if (alive) setLoading(false);
      });
    return () => {
      alive = false;
    };
  }, [retryTick]);

  const activeSurface = surfaces[selectedIndex] ?? surfaces[0] ?? null;

  return (
    <div className="mx-auto max-w-5xl space-y-4">
      <StateBanner area="Plugins" label="Interactive PluginSurfaceRenderer" />
      {dataState === "degraded" && !loading && !error && (
        <InlineAlert tone="warning">
          <p className="font-semibold">Plugin surface degraded</p>
          <p>Upstream registry mirror is stale; displaying cached catalog surface items.</p>
        </InlineAlert>
      )}
      {loading ? (
        <div
          className="space-y-3 rounded-xl border border-[var(--border-hairline)] bg-[var(--bg-surface)] p-4"
          aria-busy="true"
        >
          <Skeleton className="h-6 w-1/3" />
          <Skeleton className="h-24 w-full" />
        </div>
      ) : error ? (
        <StoryErrorPanel
          title="Could not load plugin surfaces"
          description={error}
          onRetry={() => setRetryTick((n) => n + 1)}
        />
      ) : !activeSurface ? (
        <StoryEmptyPanel
          title="No plugin surfaces registered"
          description="Install or enable a plugin with UI surface capabilities."
        />
      ) : (
        <>
          <div className="flex flex-wrap items-center justify-between gap-3">
            <div className="flex flex-wrap gap-2" role="tablist" aria-label="Plugin surfaces">
              {surfaces.map((surface, idx) => (
                <Button
                  key={`${surface.pluginID}:${surface.surfaceID}`}
                  size="sm"
                  variant={idx === selectedIndex ? "default" : "outline"}
                  role="tab"
                  aria-selected={idx === selectedIndex}
                  onClick={() => setSelectedIndex(idx)}
                >
                  {surface.navLabel ?? surface.title}
                </Button>
              ))}
            </div>
            <label className="flex items-center gap-2 text-xs text-[var(--text-secondary)]">
              <span>Query:</span>
              <Input
                type="search"
                value={query}
                onChange={(e) => setQuery(e.target.value)}
                placeholder={activeSurface.searchPlaceholder ?? "Filter items…"}
                className="h-8 w-52"
              />
            </label>
          </div>
          <PluginSurfaceRenderer surface={activeSurface} query={query} showWorkflowLink />
        </>
      )}
    </div>
  );
}

export const PluginsInteractiveSurface: Story = {
  render: () => <PluginsSurfaceInteractive />,
  play: async ({ canvasElement, globals, parameters }) => {
    const mode = effectivePlayState({ globals, parameters });
    const canvas = within(canvasElement);
    if (mode === "loading" || mode === "error" || mode === "empty") return;

    await waitFor(() => expect(canvas.getByText("The Meridian Protocol")).toBeInTheDocument());
    const applyBtn = await canvas.findByRole("button", { name: "Apply Update" });
    await userEvent.click(applyBtn);
    await waitFor(() => {
      expect(canvas.getByText(/Updated The Meridian Protocol/i)).toBeInTheDocument();
    });
  },
};
