import { useCallback, useEffect, useLayoutEffect, useState } from "react";
import { AppShell } from "@/components/chrome/AppShell";
import { InlineAlert, PageContainer, PageHeader } from "@/components/layout";
import { Button } from "@/components/ui/button";
import type { SourceItem } from "@/lib/graphql/types";
import { fetchSourceItems } from "@/lib/graphql/viewer";
import { useT } from "@/lib/i18n";
import { useSession, useViewerIdentity } from "@/lib/session";
import { ViewerActions } from "../components/ViewerActions";
import { usePlayer } from "../player/usePlayer";

type Entry = { id: string; title: string; duration: number };
type Slot = { id: string; title: string; start: number; end: number };
type Tune = (
  items: Entry[],
  at: number,
  library: string,
) => { slots: Slot[]; offset: number } | null;
type Runtime = {
  importObject: WebAssembly.Imports;
  run: (module: WebAssembly.Instance) => Promise<void>;
};
let engine: Promise<Tune> | undefined;

async function loadProvider(): Promise<Tune> {
  const base = "/web/.vite/virtual/";
  await import(/* @vite-ignore */ base + "runtime.js");
  const host = globalThis as typeof globalThis & {
    Go: new () => Runtime;
    beamfallVirtualTune: Tune;
  };
  const go = new host.Go();
  const response = await fetch(base + "channels.wasm");
  if (!response.ok) throw new Error("Missing preview provider");
  const { instance } = await WebAssembly.instantiate(await response.arrayBuffer(), go.importObject);
  void go.run(instance);
  return host.beamfallVirtualTune;
}

export function channelItems(rows: SourceItem[], library: string): Entry[] {
  return rows.flatMap((row) => {
    const duration = row.durationSeconds ?? 0;
    if (
      row.kind !== "media" ||
      row.locked ||
      !row.id ||
      row.libraryID !== library ||
      !["video", "audio"].includes(row.mediaClass ?? "") ||
      !Number.isSafeInteger(duration) ||
      duration <= 0
    )
      return [];
    return [{ id: row.id, title: row.title, duration }];
  });
}

export default function LibraryChannelsPage() {
  const { manifest } = useSession();
  const identity = useViewerIdentity();
  const [selected, setSelected] = useState("");
  const libraries = manifest?.libraries ?? [];
  const chosen = libraries.find((l) => l.id === selected);
  return (
    <AppShell actions={<ViewerActions />}>
      <PageContainer width="wide">
        <PageHeader
          title="Library Channels"
          subtitle="Choose a library to see what’s on. Join live without changing your watch history."
        />
        <div className="flex flex-wrap gap-2 py-4">
          {libraries.map((l) => (
            <Button
              key={l.id}
              aria-pressed={l.id === selected}
              variant={l.id === selected ? "default" : "outline"}
              onClick={() => setSelected(l.id)}
            >
              {l.title}
            </Button>
          ))}
        </div>
        {identity && chosen ? (
          <Station key={JSON.stringify([identity, chosen.id])} library={chosen.id} />
        ) : (
          <InlineAlert>
            {libraries.length
              ? "Select a library to load its schedule."
              : "No libraries available."}
          </InlineAlert>
        )}
      </PageContainer>
    </AppShell>
  );
}

type Play = { id: string; title: string; offset: number; serial: number };
function Station({ library }: { library: string }) {
  const [request, setRequest] = useState({ serial: 0, after: "" });
  const [play, setPlay] = useState<Play | null>(null);
  const [guide, setGuide] = useState<Slot[]>([]);
  const [error, setError] = useState("");
  const [pending, setPending] = useState(true);
  const [now, setNow] = useState(Date.now);
  const tune = useCallback((after = "") => {
    setPlay(null);
    setPending(true);
    setRequest((r) => ({ serial: r.serial + 1, after }));
  }, []);
  useEffect(() => {
    const controller = new AbortController();
    const { signal } = controller;
    let timer: number | undefined;
    setError("");
    setGuide([]);
    async function read() {
      const [provider, rows] = await Promise.all([
        (engine ??= loadProvider().catch((error) => {
          engine = undefined;
          throw error;
        })),
        fetchSourceItems(
          {
            kind: "all-items",
            libraryID: library,
            entityID: "",
            fieldFilters: null,
            limit: 200,
            offset: 0,
          },
          signal,
        ),
      ]);
      if (signal.aborted) return;
      const items = channelItems(rows, library);
      const at = Date.now();
      const plan = items.length ? provider(items, at, library) : null;
      if (!plan) {
        setError("No playable audio or video with a known duration in the first 200 items.");
        return;
      }
      setGuide(plan.slots);
      setNow(at);
      if (request.serial) {
        const previous = items.findIndex((i) => i.id === request.after);
        const next = previous < 0 ? plan.slots[0] : items[(previous + 1) % items.length];
        setPlay({
          id: next.id,
          title: next.title,
          offset: previous < 0 ? plan.offset : 0,
          serial: request.serial,
        });
      }
      let end = plan.slots[0].end;
      timer = window.setInterval(() => {
        const clock = Date.now();
        setNow(clock);
        if (clock >= end || clock < at) {
          const fresh = provider(items, clock, library);
          if (fresh) {
            setGuide(fresh.slots);
            end = fresh.slots[0].end;
          }
        }
      }, 1000);
    }
    read()
      .catch(() => {
        if (!signal.aborted) {
          setError("Could not load the channel. Check the preview connection and try again.");
        }
      })
      .finally(() => {
        if (!signal.aborted) setPending(false);
      });
    return () => {
      controller.abort();
      window.clearInterval(timer);
    };
  }, [library, request]);
  const current = guide[0];
  if (error)
    return (
      <InlineAlert tone="warning">
        {error}{" "}
        <Button variant="outline" onClick={() => setRequest({ serial: 0, after: "" })}>
          Reload guide
        </Button>
      </InlineAlert>
    );
  if (!current || pending) return <InlineAlert>Loading schedule…</InlineAlert>;
  return (
    <div className="grid gap-5">
      {play && <ChannelPlayer key={play.serial} play={play} advance={tune} />}
      <section className="rounded-xl border p-5">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div>
            <p className="text-sm font-medium">On air</p>
            <h2 className="text-xl font-semibold">{current.title}</h2>
          </div>
          <div className="flex gap-2">
            {play && (
              <Button variant="outline" onClick={() => setPlay(null)}>
                Stop
              </Button>
            )}
            <Button onClick={() => tune()}>Join live</Button>
          </div>
        </div>
        <progress
          aria-label="Programme progress"
          className="my-4 w-full"
          max={current.end - current.start}
          value={Math.max(0, now - current.start)}
        />
        <h3 className="pb-2 font-semibold">Up next</h3>
        {guide.slice(1, 7).map((slot) => (
          <div className="flex gap-4 border-t py-3" key={slot.start}>
            <time className="shrink-0 tabular-nums">
              {new Date(slot.start).toLocaleTimeString()}
            </time>
            <span>{slot.title}</span>
          </div>
        ))}
      </section>
    </div>
  );
}

function ChannelPlayer({ play, advance }: { play: Play; advance: (after: string) => void }) {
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
      <p>Playing · {play.title}</p>
      {state.phase === "message" || state.phase === "terminal" ? (
        <InlineAlert tone="danger">{state.message || t("playbackFailed")}</InlineAlert>
      ) : null}
    </section>
  );
}
