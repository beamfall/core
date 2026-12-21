import { ChevronLeft, ChevronRight, Pencil, Play, Plus, RefreshCw } from "lucide-react";
import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { useLocation, useNavigate } from "react-router";
import { AppShell } from "@/components/chrome/AppShell";
import { useExperienceLens } from "@/components/chrome/experienceLens";
import { InlineAlert, PageContainer, PageHeader } from "@/components/layout";
import { Button } from "@/components/ui/button";
import type { LibrarySummary } from "@/lib/graphql/types";
import { fetchClientPrefs, fetchViewerPlugins } from "@/lib/graphql/viewer";
import { useT } from "@/lib/i18n";
import { useSession, useViewerIdentity } from "@/lib/session";
import { ViewerActions } from "../components/ViewerActions";
import { PREF_KEYS } from "../lib/preferences";
import { usePlayer } from "../player/usePlayer";
import { ChannelChoices } from "./ChannelChoices";
import { ChannelEditor } from "./ChannelEditor";
import { programmeColour } from "./channelArtwork";
import { folderStations } from "./channelFolders";
import { createProgressIndex } from "./channelProgress";
import type { Rules, Suggestion } from "./channelRecommendations";
import {
  type Channel,
  channels,
  type Entry,
  guideSlots,
  hour,
  lineup,
  pooled,
  provider,
  type Slot,
  sourceMode,
} from "./libraryChannelGuide";

type Play = { id: string; title: string; offset: number; serial: number; channel: Channel };
type Row = { channel: Channel; items: Entry[]; error?: boolean };
const clock = (ms: number) =>
  new Date(ms).toLocaleTimeString([], { hour: "numeric", minute: "2-digit" });
const span = 2 * hour;

export default function LibraryChannelsPage() {
  const { manifest, session, isManager } = useSession();
  const identity = useViewerIdentity();
  const libraries = manifest?.libraries;
  return (
    <AppShell actions={<ViewerActions />}>
      <PageContainer width="full">
        {identity && libraries?.length && session?.profileID ? (
          <Sources
            key={JSON.stringify([identity, libraries.map((l) => l.id)])}
            libraries={libraries}
            profile={session.profileID}
            manager={isManager}
          />
        ) : (
          <InlineAlert>No libraries available.</InlineAlert>
        )}
      </PageContainer>
    </AppShell>
  );
}

type Props = { libraries: LibrarySummary[]; profile: string; manager: boolean };
function Sources({ libraries, profile, manager }: Props) {
  const { plugins: declared } = useExperienceLens();
  const [modes, setModes] = useState<Map<string, string> | null>(null);
  const [retry, setRetry] = useState(0);
  useEffect(() => {
    const c = new AbortController();
    Promise.all([
      declared.length ? Promise.resolve(declared) : fetchViewerPlugins(c.signal),
      provider(),
    ])
      .then(([plugins]) => {
        if (!c.signal.aborted)
          setModes(
            new Map(
              plugins.map((p) => [p.id, sourceMode(p.mediaClasses ?? [], p.capabilities ?? [])]),
            ),
          );
      })
      .catch(() => {
        if (!c.signal.aborted) setModes(new Map());
      });
    return () => c.abort();
  }, [retry, declared]);
  if (!modes) return <InlineAlert>Loading channel sources…</InlineAlert>;
  const eligible = libraries
    .filter((l) => modes.get(l.pluginID ?? ""))
    .sort(
      (a, b) =>
        Number(modes.get(b.pluginID ?? "") === "preset") -
        Number(modes.get(a.pluginID ?? "") === "preset"),
    );
  if (!eligible.length)
    return (
      <InlineAlert>
        No available channel sources.{" "}
        <Button
          onClick={() => {
            setModes(null);
            setRetry((r) => r + 1);
          }}
        >
          Retry
        </Button>
      </InlineAlert>
    );
  return <Guide libraries={eligible} modes={modes} profile={profile} manager={manager} />;
}

function Guide({ libraries, profile, manager, modes }: Props & { modes: Map<string, string> }) {
  const [sources] = useState(libraries);
  const [presets] = useState<Channel[]>(() =>
    sources
      .filter((l) => modes.get(l.pluginID ?? "") === "preset")
      .map((l) => ({
        id: "library:" + l.id,
        name: l.title,
        libraryID: l.id,
        shuffle: false,
        custom: false,
      })),
  );
  const [rules, setRules] = useState<Channel[]>([]);
  const [custom, setCustom] = useState<Channel[]>([]);
  const [rows, setRows] = useState<Record<string, Row>>({});
  const [refresh, setRefresh] = useState(0);
  const [failed, setFailed] = useState(false);
  const [editor, setEditor] = useState<Channel | null>(null);
  const { state } = useLocation();
  const navigate = useNavigate();
  useEffect(() => {
    if (typeof state?.folder !== "string" || !state.folder.startsWith("/")) return;
    if (manager && sources.some((s) => s.id === state.libraryID)) {
      setEditor({
        id: "",
        name: state.folder.split("/").filter(Boolean).at(-1) ?? "",
        libraryID: state.libraryID,
        folder: state.folder,
        custom: true,
        shuffle: true,
        seed: crypto.getRandomValues(new Uint32Array(3)).join("-"),
      });
    } else setWarning("A manager and an eligible library are required to create a channel.");
    navigate("/channels", { replace: true, state: null });
  }, [state, sources, manager, navigate]);
  const [now, setNow] = useState(Date.now);
  const [view, setView] = useState<number | null>(null);
  const [detail, setDetail] = useState<{ channel: Channel; slot: Slot } | null>(null);
  const [play, setPlay] = useState<Play | null>(null);
  const [tuning, setTuning] = useState("");
  const [warning, setWarning] = useState("");
  const [engine, setEngine] = useState<Awaited<ReturnType<typeof provider>> | null>(null);
  const saves = useRef(new Map<string, Channel>());
  const pending = useRef<AbortController | null>(null);
  const serial = useRef(0);
  const grid = useRef<HTMLDivElement>(null);
  const start = view ?? Math.floor(now / (hour / 2)) * (hour / 2);
  const list = useMemo(() => [...custom, ...presets], [custom, presets]);
  const currentList = useRef(list);
  useLayoutEffect(() => {
    currentList.current = list;
  }, [list]);
  useEffect(() => {
    const timer = setInterval(() => setNow(Date.now()), 5000);
    return () => {
      clearInterval(timer);
      pending.current?.abort();
    };
  }, []);
  useEffect(() => {
    const c = new AbortController();
    setFailed(false);
    provider()
      .then((fn) => {
        if (!c.signal.aborted) setEngine(() => fn);
      })
      .catch(() => {
        if (!c.signal.aborted) setFailed(true);
      });
    const found: Channel[][] = [];
    void pooled(sources, c.signal, async (preset) => {
      try {
        found[sources.indexOf(preset)] = await channels(preset.id, profile, c.signal);
      } catch {
        if (!c.signal.aborted) setFailed(true);
      }
    }).then(() => {
      if (!c.signal.aborted) {
        const saved = saves.current;
        setRules([...saved.values(), ...found.flat().filter((c) => !saved.has(c.id))]);
        saved.clear();
      }
    });
    return () => c.abort();
  }, [sources, profile, refresh]);
  useEffect(() => {
    const c = new AbortController();
    const expanded: Channel[][] = [];
    void pooled(rules, c.signal, async (rule) => {
      try {
        expanded[rules.indexOf(rule)] = await folderStations(rule, c.signal);
      } catch {
        if (!c.signal.aborted) setFailed(true);
      }
    }).then(() => {
      if (!c.signal.aborted) setCustom(expanded.flat());
    });
    return () => c.abort();
  }, [rules]);
  const [overrides, setOverrides] = useState<Map<string, boolean> | null>(null);
  const [automatic, setAutomatic] = useState(true);
  const ruleset = useMemo<Rules | null>(
    () =>
      overrides
        ? {
            overrides,
            plugins: new Map(
              automatic ? sources.map((l) => [l.id, l.pluginID ?? ""] as const) : [],
            ),
          }
        : null,
    [overrides, sources, automatic],
  );
  const progress = useRef<ReturnType<typeof createProgressIndex> | null>(null);
  useEffect(() => {
    const index = createProgressIndex();
    progress.current = index;
    return () => index.close();
  }, [refresh]);
  const [groups, setGroups] = useState(new Map<string, Suggestion>());
  useEffect(() => {
    let active = true;
    fetchClientPrefs()
      .then((prefs) => {
        if (active) {
          setAutomatic(true);
          setOverrides(
            new Map(
              prefs
                .filter(
                  (p) =>
                    p.key.startsWith(PREF_KEYS.channelAny + ".") &&
                    (p.value === "on" || p.value === "off"),
                )
                .map((p) => [p.key, p.value === "on"]),
            ),
          );
        }
      })
      .catch(() => {
        if (active) {
          setAutomatic(false);
          setOverrides(new Map());
          setWarning("Episode rules unavailable. Using Next Up.");
        }
      });
    return () => {
      active = false;
    };
  }, [refresh]);
  const discover = useCallback((items: Map<string, Suggestion>) => {
    setGroups((old) => new Map([...old, ...items]));
  }, []);
  const readRows = useCallback(
    (items: Channel[]) => {
      if (!ruleset) return;
      const c = new AbortController();
      void pooled(items, c.signal, async (channel) => {
        try {
          const entries = await lineup(
            channel,
            c.signal,
            ruleset,
            progress.current ?? undefined,
            discover,
          );
          if (!c.signal.aborted)
            setRows((old) => ({ ...old, [channel.id]: { channel, items: entries } }));
        } catch {
          if (!c.signal.aborted)
            setRows((old) => ({ ...old, [channel.id]: { channel, items: [], error: true } }));
        }
      });
      return () => c.abort();
    },
    [ruleset, discover],
  );
  useEffect(() => readRows(presets), [presets, readRows, refresh]);
  useEffect(() => readRows(custom), [custom, readRows]);

  const tune = useCallback(
    async (channel: Channel, after = "") => {
      if (!ruleset) return;
      pending.current?.abort();
      const c = new AbortController();
      pending.current = c;
      setPlay(null);
      setTuning(channel.id);
      setWarning("");
      setDetail(null);
      try {
        const [items, fn] = await Promise.all([lineup(channel, c.signal, ruleset), provider()]);
        if (c.signal.aborted) return;
        // Refresh can replace the definition while an auto-advance is loading.
        if (!currentList.current.includes(channel)) {
          setWarning("The channel changed. Join again from the guide.");
          return;
        }
        setRows((old) => ({ ...old, [channel.id]: { channel, items } }));
        const plan = items.length ? fn(items, Date.now(), channel.id) : null;
        if (!plan) {
          setWarning("This channel is off air.");
          return;
        }
        const previous = items.findIndex((i) => i.id === after);
        const next = previous < 0 ? plan.slots[0] : items[(previous + 1) % items.length];
        setPlay({
          id: next.id,
          title: next.title,
          offset: previous < 0 ? plan.offset : 0,
          serial: ++serial.current,
          channel,
        });
      } catch {
        if (!c.signal.aborted) setWarning("Unable to tune in. Refresh the guide and try again.");
      } finally {
        if (!c.signal.aborted) setTuning("");
      }
    },
    [ruleset],
  );
  const playing = list.find((c) => c.id === play?.channel.id);
  const advance = useCallback(
    (id: string) => {
      if (playing) void tune(playing, id);
      else setPlay(null);
    },
    [playing, tune],
  );
  function move(next: number | null) {
    setView(next);
    setDetail(null);
    if (grid.current) grid.current.scrollLeft = 0;
  }
  const schedules = useMemo(
    () =>
      list
        .map((channel) => {
          const row = rows[channel.id];
          if (!row || row.channel !== channel || !engine)
            return { channel, slots: [], status: "Loading…" };
          const entries = new Map(row.items.map((item) => [item.id, item]));
          const plan = row.items.length ? engine(row.items, start, channel.id) : null;
          return {
            channel,
            entries,
            slots: plan ? guideSlots(plan.slots, start + span) : [],
            status: row.error ? "Could not load schedule" : "Off air · no timed media",
          };
        })
        .filter(
          ({ channel, slots }) =>
            !channel.parent || slots.length || rows[channel.id]?.error || !rows[channel.id],
        ),
    [list, rows, engine, start],
  );
  function saved(c: Channel) {
    setEditor(null);
    setDetail(null);
    move(null);
    if (playing?.id === c.id || playing?.parent?.id === c.id) setPlay(null);
    pending.current?.abort();
    setTuning("");
    saves.current.set(c.id, c);
    setRules((old) => [c, ...old.filter((item) => item.id !== c.id)]);
  }
  const live = now >= start && now < start + span;
  return (
    <div className="grid min-w-0 gap-4">
      <PageHeader
        title="Library Channels"
        subtitle="Live schedules from your library. Channel playback leaves your watch history unchanged."
        actions={
          <>
            {ruleset && groups.size > 0 && (
              <ChannelChoices
                groups={groups}
                overrides={ruleset.overrides}
                changed={(keys) => {
                  pending.current?.abort();
                  setTuning("");
                  setRows({});
                  setDetail(null);
                  setOverrides(keys);
                }}
              />
            )}
            {manager ? (
              <Button
                disabled={!libraries.length}
                onClick={() =>
                  setEditor({
                    id: "",
                    libraryID: libraries[0].id,
                    name: "",
                    shuffle: true,
                    custom: true,
                    seed: crypto.getRandomValues(new Uint32Array(3)).join("-"),
                  })
                }
              >
                <Plus />
                New channel
              </Button>
            ) : null}
          </>
        }
      />
      {editor && ruleset && (
        <ChannelEditor
          ruleset={ruleset}
          progress={progress.current ?? undefined}
          initial={editor}
          libraries={libraries}
          profile={profile}
          close={() => setEditor(null)}
          saved={saved}
        />
      )}
      {manager && rules.some((r) => r.split) && (
        <div className="flex flex-wrap gap-2">
          {rules
            .filter((r) => r.split)
            .map((rule) => (
              <Button key={rule.id} variant="outline" onClick={() => setEditor(rule)}>
                <Pencil />
                Edit folder group · {rule.name}
              </Button>
            ))}
        </div>
      )}
      {failed && (
        <InlineAlert tone="warning">
          Some saved channels or the schedule engine could not load. Refresh to retry.
        </InlineAlert>
      )}
      {warning && <InlineAlert tone="warning">{warning}</InlineAlert>}
      {play && (
        <ChannelPlayer key={play.serial} play={play} advance={advance} stop={() => setPlay(null)} />
      )}
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h2 className="text-lg font-semibold">
            {new Date(start).toLocaleDateString([], {
              weekday: "long",
              month: "short",
              day: "numeric",
            })}
          </h2>
          <p className="text-sm text-muted-foreground">
            {schedules.length} channels · {clock(start)} – {clock(start + span)}
          </p>
        </div>
        <div className="flex items-center gap-2">
          <Button
            size="icon"
            variant="outline"
            aria-label="Refresh guide"
            onClick={() => {
              setDetail(null);
              saves.current.clear();
              pending.current?.abort();
              setTuning("");
              setOverrides(null);
              setRows({});
              setGroups(new Map());
              setRefresh((v) => v + 1);
            }}
          >
            <RefreshCw />
          </Button>
          <Button
            size="icon"
            variant="outline"
            aria-label="Previous two hours"
            onClick={() => move(start - span)}
          >
            <ChevronLeft />
          </Button>
          <Button variant={view === null ? "secondary" : "outline"} onClick={() => move(null)}>
            Now
          </Button>
          <Button
            size="icon"
            variant="outline"
            aria-label="Next two hours"
            onClick={() => move(start + span)}
          >
            <ChevronRight />
          </Button>
        </div>
      </div>
      {detail && (
        <div className="flex flex-wrap items-center justify-between gap-2 rounded-xl border p-3">
          <div>
            <p className="text-sm">
              {detail.channel.name} · {clock(detail.slot.start)} – {clock(detail.slot.end)}
            </p>
            <strong>{detail.slot.title}</strong>
          </div>
          <Button onClick={() => tune(detail.channel)}>Join live</Button>
        </div>
      )}
      <div
        ref={grid}
        className="max-h-[65vh] overflow-auto rounded-xl border"
        aria-label="Programme guide"
        role="region"
      >
        <div className="min-w-[840px]">
          <div className="sticky top-0 z-20 flex border-b bg-background text-sm font-semibold">
            <div className="sticky left-0 z-10 w-40 shrink-0 bg-background p-3 sm:w-52">
              Channel
            </div>
            {[0, 1, 2, 3].map((i) => (
              <div key={i} className="flex-1 border-l p-3 tabular-nums">
                {clock(start + (i * hour) / 2)}
              </div>
            ))}
          </div>
          {schedules.map(({ channel, slots, status, entries }) => (
            <div key={channel.id} className="flex border-b last:border-0">
              <div className="sticky left-0 z-10 flex w-40 shrink-0 items-center gap-1 border-r bg-background px-2 sm:w-52">
                <Button
                  variant="ghost"
                  className="min-w-0 flex-1 justify-start px-1 text-left"
                  disabled={!slots.length || !!tuning}
                  aria-label={"Join live · " + channel.name}
                  title={"Join live · " + channel.name}
                  onClick={() => tune(channel)}
                >
                  <Play className="shrink-0" />
                  <span className="min-w-0">
                    <span className="block truncate font-semibold">{channel.name}</span>
                    <span className="block truncate text-xs text-muted-foreground">
                      {tuning === channel.id
                        ? "Tuning…"
                        : channel.custom
                          ? [
                              libraries.find((l) => l.id === channel.libraryID)?.title,
                              channel.folder ? "Folder + subfolders" : channel.filter?.name,
                              channel.shuffle ? "Shuffle" : "",
                            ]
                              .filter(Boolean)
                              .join(" · ")
                          : "Library"}
                    </span>
                  </span>
                </Button>
                {channel.custom && manager && (
                  <Button
                    size="icon-sm"
                    variant="ghost"
                    aria-label={"Edit " + channel.name}
                    onClick={() => setEditor(channel.parent ?? channel)}
                  >
                    <Pencil />
                  </Button>
                )}
              </div>
              <div className="relative h-20 min-w-0 flex-1 overflow-hidden">
                {!slots.length && (
                  <div className="sticky left-44 inline-flex h-full items-center px-4 text-sm text-muted-foreground">
                    {status}
                  </div>
                )}
                {slots.map((slot) => {
                  const a = Math.max(start, slot.start),
                    b = Math.min(start + span, slot.end),
                    on = slot.start <= now && slot.end > now;
                  const entry = entries?.get(slot.id);
                  const accent = programmeColour(slot.id);
                  const tint = entry?.tint
                    ? "color-mix(in srgb, " + entry.tint + " 38%, " + accent + ")"
                    : accent;
                  const fill =
                    "color-mix(in srgb, " + tint + (on ? " 46%" : " 34%") + ", var(--night-950))";
                  const label = slot.title + " · " + clock(slot.start) + " – " + clock(slot.end);
                  return (
                    <div
                      className="absolute inset-y-0 py-1"
                      key={slot.start}
                      style={{
                        left: (100 * (a - start)) / span + "%",
                        width: (100 * (b - a)) / span + "%",
                      }}
                    >
                      <Button
                        title={label}
                        aria-label={on ? "Join live · " + label : label}
                        variant={on ? "secondary" : "outline"}
                        className="@container relative isolate h-full w-full min-w-0 justify-start overflow-hidden rounded-md border px-0 text-left hover:brightness-125"
                        style={{
                          color: "var(--paper-50)",
                          backgroundColor: fill,
                          borderColor: on
                            ? "var(--paper-100)"
                            : "color-mix(in srgb, " + tint + " 52%, var(--night-950))",
                        }}
                        onClick={() => (on ? tune(channel) : setDetail({ channel, slot }))}
                      >
                        {entry?.image && b - a >= hour / 8 && (
                          <img
                            key={entry.image}
                            src={entry.image}
                            alt=""
                            loading="lazy"
                            decoding="async"
                            onError={(e) => {
                              e.currentTarget.hidden = true;
                            }}
                            className="pointer-events-none absolute inset-y-0 right-0 h-full w-1/2 max-w-72 object-cover object-[center_32%] opacity-85"
                            style={{
                              maskImage: "linear-gradient(to right, transparent, currentColor 72%)",
                            }}
                          />
                        )}
                        <span
                          aria-hidden="true"
                          className="absolute inset-0"
                          style={{
                            background:
                              "linear-gradient(105deg, var(--night-950), transparent 95%)",
                            opacity: 0.42,
                          }}
                        />
                        <span
                          aria-hidden="true"
                          className="absolute inset-y-0 left-0 w-1"
                          style={{ backgroundColor: accent }}
                        />
                        <span
                          className="relative hidden min-w-0 truncate pl-3 pr-2 @min-[60px]:block"
                          style={{
                            textShadow: "0 1px 3px var(--night-950), 0 0 6px var(--night-950)",
                          }}
                        >
                          <span className="block truncate font-semibold">
                            {entry?.heading ?? slot.title}
                          </span>
                          {entry?.subtitle && (
                            <span className="block truncate text-xs">{entry.subtitle}</span>
                          )}
                          <span className="block truncate text-xs opacity-90">
                            {on ? "On air · " : ""}
                            {clock(slot.start)} – {clock(slot.end)}
                          </span>
                        </span>
                      </Button>
                    </div>
                  );
                })}
                {live && (
                  <div
                    aria-hidden
                    className="pointer-events-none absolute inset-y-0 w-0.5 bg-primary-action"
                    style={{ left: (100 * (now - start)) / span + "%" }}
                  />
                )}
              </div>
            </div>
          ))}
        </div>
      </div>
      <p className="text-sm text-muted-foreground">
        Select a channel to join live. Choose any other programme for its times. Each channel
        repeats up to 200 playable titles, or all matching videos for folder channels.
      </p>
    </div>
  );
}
function ChannelPlayer({
  play,
  advance,
  stop,
}: {
  play: Play;
  advance: (after: string) => void;
  stop: () => void;
}) {
  const t = useT();
  const { videoRef, state, partVideo } = usePlayer(
    play.id,
    {
      couldNotReachServer: t("couldNotReachServer"),
      playbackUnavailable: t("playbackUnavailable"),
      transcodedPlaybackUnsupported: t("transcodedPlaybackUnsupported"),
      playbackUnsupportedCodec: t("playbackUnsupportedCodec"),
      playbackStreamUnreadable: t("playbackStreamUnreadable"),
      playbackFailed: t("playbackFailed"),
      terminalUnavailable: t("playerTerminalUnavailable"),
      mediaFileMissing: t("playbackMediaFileMissing"),
      mediaNotAvailable: t("playbackMediaNotAvailable"),
      transcodeDisallowed: t("playbackTranscodeDisallowed"),
      streamLimitReached: t("playbackStreamLimitReached"),
      transcodeCapacityReached: t("playbackTranscodeCapacityReached"),
      dolbyVisionUnavailable: t("playbackDolbyVisionUnavailable"),
      hdrToneMapUnavailable: t("playbackHdrToneMapUnavailable"),
      hdrToneMapDisabled: t("playbackHdrToneMapDisabled"),
      sourceEndsEarly: t("playbackSourceEndsEarly"),
    },
    play.offset,
    undefined,
    "",
    undefined,
    undefined,
    false,
    undefined,
    false,
    true,
  );
  // Multipart playback swaps the active element. Keep the original React
  // node mounted and let the player consume intermediate ends in capture.
  useLayoutEffect(() => {
    const original = videoRef.current;
    if (!original) return;
    const video = partVideo ?? original;
    if (video !== original) {
      original.hidden = true;
      video.controls = true;
      video.className = original.className;
      original.after(video);
    }
    const ended = () => advance(play.id);
    video.addEventListener("ended", ended);
    return () => {
      video.removeEventListener("ended", ended);
      if (video !== original) {
        video.remove();
        original.hidden = false;
      }
    };
  }, [videoRef, partVideo, advance, play.id]);
  return (
    <section className="grid gap-2">
      <video
        ref={videoRef}
        controls
        playsInline
        className="bf-media aspect-video max-h-[55vh] w-full rounded-xl"
      />
      <div className="flex items-center justify-between gap-2">
        <p>
          {play.channel.name} · {play.title}
        </p>
        <Button variant="outline" onClick={stop}>
          Stop
        </Button>
      </div>
      {state.phase === "message" || state.phase === "terminal" ? (
        <InlineAlert tone="danger">{state.message || t("playbackFailed")}</InlineAlert>
      ) : null}
    </section>
  );
}
