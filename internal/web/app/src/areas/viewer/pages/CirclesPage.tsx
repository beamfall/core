import type Hls from "hls.js";
import { CirclePlay, FlaskConical, Server, X } from "lucide-react";
import { useEffect, useRef, useState } from "react";
import { Navigate } from "react-router";
import { AppShell } from "@/components/chrome/AppShell";
import { InlineAlert, PageContainer, PageHeader } from "@/components/layout";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { NativeSelect } from "@/components/ui/select";
import { getExpectedProfile, getIdentityEpochSignal } from "@/lib/api";
import { local, peer, sources, useDirectory } from "@/lib/circleDirectory";
import { fetchClientPrefs } from "@/lib/graphql";
import type { ClientPref, SourceItem, SourceItemEngagement } from "@/lib/graphql/types";
import { fetchSourceItems } from "@/lib/graphql/viewer";
import { useT } from "@/lib/i18n";
import { useSession } from "@/lib/session";
import { usePersonal } from "../actions/SourceActions";
import { ViewerActions } from "../components/ViewerActions";
import { probeCapabilityProfile } from "../lib/capabilityProfile";
import { sampleKey } from "../lib/catalogMatch";
import { drainHistory, followPlayback, matchingCard } from "../lib/circleHistory";
import { mediaPath } from "../lib/mediaAddress";
import { compiledPreset } from "../lib/playerSpec";
import {
  loadStoredSkipInterval,
  PREF_KEYS,
  resolvePreferences,
  resolveSkipIntervals,
} from "../lib/preferences";
import { entryKey } from "../lib/sourcePlayback";
import { MiniPlayer } from "../player/MiniPlayer";
import { usePlayerHost } from "../player/PlayerHost";
import { type PartPlayback, partTimeline, peerParts } from "../player/partTimeline";
import { applyPlayerVolume } from "../player/playerVolume";
import { SharedVideoStage } from "../player/SharedVideoStage";
import type { Neighbours } from "../player/SourceQueue";

type Source = (typeof sources)[number];
type Entry = Pick<SourceItem, "id" | "title" | "libraryID" | "mediaClass" | "byline" | "year">;
type Catalog = {
  more: boolean;
  items: Entry[];
  libraries: Record<string, { id: string; title: string; mode?: string }>;
};
type Selection = { item: Entry; source: Source };
const size = 36;
export function combine(data: Partial<Record<Source, Catalog>>) {
  const rows = new Map<string, Selection[]>();
  for (const source of sources)
    for (const item of data[source]?.items ?? []) {
      const key = item.id.startsWith("media-sha256-")
        ? item.id
        : (sampleKey(item) ?? source + ":" + item.id);
      const row = rows.get(key) ?? [];
      row.push({ source, item });
      rows.set(key, row);
    }
  return [...rows.values()].sort(([a], [b]) =>
    a.item.title.localeCompare(b.item.title, undefined, { numeric: true }),
  );
}
export function avatarKey(source: Source) {
  return "circles.avatar." + source;
}
export function Avatar({ source, image }: { source: Source; image?: string }) {
  const Icon = source !== local ? Server : FlaskConical;
  return image ? (
    <img className="size-7 shrink-0 rounded-full object-cover" src={image} alt="" />
  ) : (
    <span
      className={
        source !== local
          ? "grid size-7 place-items-center rounded-full bg-primary-action text-primary-action-foreground"
          : "grid size-7 place-items-center rounded-full bg-foreground text-background"
      }
    >
      <Icon size={16} aria-hidden />
    </span>
  );
}
async function thumbnail(file: File) {
  if (!["image/jpeg", "image/png", "image/webp"].includes(file.type) || file.size > 5000000)
    throw Error();
  const img = await createImageBitmap(file);
  const c = document.createElement("canvas");
  c.width = c.height = 128;
  const side = Math.min(img.width, img.height);
  c.getContext("2d")?.drawImage(
    img,
    (img.width - side) / 2,
    (img.height - side) / 2,
    side,
    side,
    0,
    0,
    128,
    128,
  );
  img.close();
  return c.toDataURL("image/webp", 0.85);
}
export async function chooseRoute(
  directPath: string | undefined,
  fallback: string | undefined,
  source: Source,
  signal: AbortSignal,
) {
  if (!directPath?.startsWith("/api/media/")) throw Error("Invalid source");
  const url = new URL(directPath, source === local ? window.location.origin : peer(source).direct);
  if (!/^\/api\/media\/(direct|hls)\//.test(url.pathname)) throw Error("Invalid path");
  let response: Response;
  try {
    response = await fetch(url, {
      credentials: "omit",
      referrerPolicy: "no-referrer",
      cache: "no-store",
      redirect: "error",
      headers: { Range: "bytes=0-0" },
      signal: AbortSignal.any([signal, AbortSignal.timeout(7000)]),
    });
  } catch (e) {
    if (!signal.aborted && fallback) return fallback;
    throw e;
  }
  await response.body?.cancel();
  if (!response.ok) throw Error("Owner refused playback");
  return url.href;
}
function Pairing({ source, refresh }: { source: Source; refresh: () => void }) {
  const t = useT();
  const [code, setCode] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState(false);
  async function request() {
    setBusy(true);
    setError(false);
    try {
      const r = await fetch(peer(source).prefix + "/pair", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: "{}",
      });
      if (!r.ok) throw Error();
      setCode((await r.json()).code);
    } catch {
      setError(true);
    } finally {
      setBusy(false);
    }
  }
  return (
    <div className="space-y-2">
      {code ? (
        <p>
          {t("circleCode")} <strong>{code}</strong>{" "}
          <a
            href={
              peer(source).console ??
              (source === "Production" ? import.meta.env.VITE_CIRCLE_CONSOLE : undefined)
            }
            target="_blank"
            rel="noreferrer"
            className="underline"
          >
            {t("circleConsole", { source })}
          </a>{" "}
          {t("circleApprove")}{" "}
          <Button variant="outline" onClick={refresh}>
            {t("circleCheckConnection")}
          </Button>
        </p>
      ) : null}
      <Button variant="outline" disabled={busy} onClick={request}>
        {t(code ? "circleAnother" : "circlePair")}
      </Button>
      {error && <p>{t("circlePairError", { source })}</p>}
    </div>
  );
}
// Core detaches transcodes by session and title. Let in-flight stops finish
// before reusing that session, including on single-stream servers.
const stopping = new Map<string, Set<Promise<unknown>>>();
function trackStop(source: string, request: Promise<unknown>) {
  const pending = stopping.get(source) ?? new Set<Promise<unknown>>();
  stopping.set(source, pending);
  pending.add(request);
  void request.finally(() => {
    pending.delete(request);
    if (!pending.size) stopping.delete(source);
  });
}

type PlayerProps = {
  transport?: Neighbours;
  startAt?: number;
  expansion?: { expanded: boolean; expand: (value: boolean) => void };
  longForm?: boolean;
  handoff?: SourceItemEngagement;
  onProgress?: (e: SourceItemEngagement) => void;
  choice: Selection;
  close: () => void;
  image?: string;
};

export function Player(props: PlayerProps) {
  // Only PlayerHost should own local playback, including an existing docked title.
  if (props.choice.source === local) {
    return <LocalStart id={props.choice.item.id} />;
  }
  return <PeerPlayer {...props} />;
}

function LocalStart({ id }: { id: string }) {
  const [ready, set] = useState("");
  useEffect(() => {
    let live = true;
    void drainHistory(id).then(() => {
      if (live) set(id);
    });
    return () => {
      live = false;
    };
  }, [id]);
  return ready === id ? <Navigate to={mediaPath("watch", id)} /> : null;
}
function PeerPlayer({
  startAt,
  expansion,
  transport,
  longForm,
  choice,
  close,
  image,
  onProgress,
  handoff,
}: PlayerProps) {
  const { members } = useDirectory();
  const [multipart, setMultipart] = useState<PartPlayback>();
  const [saveError, setSaveError] = useState(false);
  const [open, setOpen] = useState(false);
  const { expanded, expand } = expansion ?? { expanded: open, expand: setOpen };
  const [preferences, setPreferences] = useState<ClientPref[]>([]);
  const docked = !!transport;
  useEffect(() => {
    if (!docked) return;
    let live = true;
    const epoch = getIdentityEpochSignal();
    void fetchClientPrefs()
      .then((prefs) => {
        if (live && !epoch?.aborted) setPreferences(prefs);
      })
      .catch(() => {});
    return () => {
      live = false;
    };
  }, [docked]);

  const changed = useRef(onProgress);
  changed.current = onProgress;
  const t = useT();
  const { source, item } = choice;
  const owner = members.find((m) => m.id === item.libraryID && m.source === source);
  const personal = usePersonal(owner?.pluginID);
  const copy = { ...choice, libraryTitle: owner?.title ?? "" };
  const stopDocked = useRef(usePlayerHost()?.stop);
  useEffect(() => {
    stopDocked.current?.();
  }, []);
  const [route, setRoute] = useState<"circleConnecting" | "circleRelay" | "circleDirect">(
    "circleConnecting",
  );
  const ref = useRef<HTMLVideoElement>(null);
  function finished() {
    const video = ref.current;
    const repeat = transport?.repeat?.mode;
    if (video && (repeat === "one" || (repeat === "all" && !transport?.onNext))) {
      if (multipart) multipart.seek(0);
      else video.currentTime = 0;
      void video.play().catch((e) => {
        if (e.name !== "AbortError") setError(true);
      });
    } else transport?.onNext?.();
  }
  const next = useRef(finished);
  next.current = finished;
  const hlsRef = useRef<Hls | null>(null);
  const [tracksVersion, updateTracks] = useState(0);
  const [picture, setPicture] = useState<HTMLVideoElement | null>(null);
  function updatePicture(event: React.SyntheticEvent<HTMLVideoElement>) {
    const video = event.currentTarget;
    setPicture(video.videoWidth > 0 && video.videoHeight > 0 ? video : null);
  }
  const [error, setError] = useState(false);
  useEffect(() => {
    if (error) return;
    const el = ref.current;
    if (!el) return;
    const abort = new AbortController();
    const epoch = getIdentityEpochSignal();
    const profile = getExpectedProfile();
    const current = () =>
      !abort.signal.aborted && !epoch?.aborted && profile === getExpectedProfile();

    let release = () => {};
    let finish = () => {};
    let destroy = () => {};
    // A direct stream bypasses the guest byte path. Keep checking both
    // profiles while the player is open and stop on loss of authorization.
    const renewal = window.setInterval(async () => {
      try {
        const response = await fetch(
          peer(source).prefix + "/access/" + encodeURIComponent(item.id),
          {
            cache: "no-store",
            signal: AbortSignal.any([abort.signal, AbortSignal.timeout(12000)]),
          },
        );
        if (response.ok) return;
      } catch {
        if (abort.signal.aborted) return;
      }
      if (abort.signal.aborted) return;
      fail();
    }, 55000);
    const stop = () => {
      if (abort.signal.aborted) return;
      abort.abort();
      window.removeEventListener("pagehide", stop);
      finish();
      release();
      window.clearInterval(renewal);
      el.removeEventListener("error", fail);
      destroy();
      el.pause();
      el.removeAttribute("src");
      el.load();
    };
    const fail = () => {
      if (abort.signal.aborted) return;
      stop();
      setError(true);
    };
    epoch?.addEventListener("abort", fail, { once: true });
    el.addEventListener("error", fail);
    // A page-cache restore keeps React mounted after pagehide released the grant.
    const restore = (event: PageTransitionEvent) => {
      if (event.persisted && abort.signal.aborted) setError(true);
    };
    window.addEventListener("pageshow", restore);
    window.addEventListener("pagehide", stop);
    async function start(video: HTMLVideoElement) {
      applyPlayerVolume(video);
      const caps = await probeCapabilityProfile();
      // A failed lookup must not redirect playback history to a guest record.
      const card = await matchingCard(choice, members, abort.signal);
      await drainHistory(item.id);
      // Retry from the error surface before opening a writable session.
      // Starting at zero after a failed read could overwrite the saved position.
      if (personal && !card?.engagement) await personal.load([copy]);
      // Late grants can add stops while an earlier batch is draining.
      while (!abort.signal.aborted && stopping.has(source)) {
        await Promise.all(stopping.get(source) ?? []);
      }
      if (!current()) return;
      const stream = await fetch(peer(source).prefix + "/play/" + encodeURIComponent(item.id), {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(caps),
        // A late grant still needs its stop key after the player closes.
        signal: AbortSignal.timeout(30000),
      }).then(async (r) => {
        if (!r.ok) throw Error();
        return r.json();
      });
      if (!stream) throw Error();
      if (stream.stopKey) {
        release = () => {
          trackStop(
            source,
            drainHistory(item.id)
              .then(() =>
                fetch(peer(source).prefix + "/stop/" + encodeURIComponent(item.id), {
                  method: "POST",
                  keepalive: true,
                  signal: AbortSignal.timeout(30000),
                  headers: { "Content-Type": "application/json" },
                  body: JSON.stringify({ key: stream.stopKey }),
                }),
              )
              .catch(() => {}),
          );
        };
      }
      if (!current()) {
        release();
        return;
      }
      const fallback = stream.url?.replace(/^\/circles\//, peer(source).prefix + "/");
      const path = await chooseRoute(stream.directPath, fallback, source, abort.signal);
      if (!current()) {
        stop();
        return;
      }
      setRoute(path.startsWith("/") ? "circleRelay" : "circleDirect");
      const timeline =
        stream.parts?.length > 1
          ? partTimeline(
              { mediaClass: item.mediaClass, parts: stream.parts },
              { kind: stream.kind === "direct" ? "direct-play" : stream.kind, url: path },
            )
          : null;
      if (stream.parts?.length > 1 && !timeline) throw Error("Incomplete part timeline");
      video.crossOrigin = "anonymous";
      const parts = timeline
        ? peerParts(video, timeline, abort.signal, fail, () => next.current?.())
        : undefined;
      setMultipart(parts);
      finish = followPlayback(
        video,
        choice,
        stream,
        card,
        (e) => changed.current?.(e),
        () => setSaveError(true),
        personal ? personal.get(copy).engagement : card ? undefined : handoff,
        personal && !card
          ? (engagement) => personal.update(copy, { engagement, watched: engagement.completed })
          : undefined,
        startAt,
        parts,
      );
      if (
        (stream.kind === "hls" || path.includes(".m3u8")) &&
        !video.canPlayType("application/vnd.apple.mpegurl")
      ) {
        const Hls = (await import("hls.js")).default;
        if (abort.signal.aborted) return;
        if (!Hls.isSupported()) throw Error();
        const hls = new Hls();
        hlsRef.current = hls;
        const changedTracks = () => updateTracks((n) => n + 1);
        hls.on(Hls.Events.MANIFEST_PARSED, changedTracks);
        hls.on(Hls.Events.AUDIO_TRACKS_UPDATED, changedTracks);
        hls.on(Hls.Events.SUBTITLE_TRACKS_UPDATED, changedTracks);
        destroy = () => {
          hlsRef.current = null;
          hls.destroy();
        };
        hls.on(Hls.Events.ERROR, (_, e) => {
          if (e.fatal) fail();
        });
        hls.attachMedia(video);
        hls.loadSource(path);
      } else if (!parts) video.src = path;
      video.play().catch((e) => {
        if (e.name !== "NotAllowedError" && e.name !== "AbortError") fail();
      });
    }
    start(el).catch(fail);
    return () => {
      epoch?.removeEventListener("abort", fail);
      window.removeEventListener("pageshow", restore);
      stop();
    };
  }, [source, item.id, error]);
  const notice = saveError && <InlineAlert tone="danger">{t("circleSyncFailed")}</InlineAlert>;
  const failure = error && (
    <InlineAlert tone="danger">
      {t("circlePlaybackError", { source })}{" "}
      <Button
        variant="outline"
        onClick={() => {
          setRoute("circleConnecting");
          setError(false);
        }}
      >
        {t("circleRetry")}
      </Button>
    </InlineAlert>
  );
  if (item.mediaClass !== "audio") {
    return (
      <SharedVideoStage
        videoRef={ref}
        hlsRef={hlsRef}
        tracksVersion={tracksVersion}
        title={item.title}
        close={close}
        error={failure}
        notice={notice}
      />
    );
  }
  if (transport) {
    const prefs = resolvePreferences(preferences);
    const profile = getExpectedProfile() ?? "";
    const interval = (key: "skipBack" | "skipForward", direction: "back" | "forward") =>
      preferences.some((p) => p.key === PREF_KEYS[key] || p.key === PREF_KEYS.skipInterval)
        ? prefs[key]
        : loadStoredSkipInterval(profile, direction) || prefs[key];
    const skip = resolveSkipIntervals(
      { skipBack: interval("skipBack", "back"), skipForward: interval("skipForward", "forward") },
      compiledPreset(longForm ? "audio-long-form" : "audio-track").skip,
      "",
    );
    const previous = transport.onPrevious
      ? () => {
          if (!longForm && ref.current && ref.current.currentTime > 3) ref.current.currentTime = 0;
          else transport.onPrevious?.();
        }
      : undefined;
    const artwork = peer(source).prefix + "/art/" + encodeURIComponent(item.id);
    const docked = !expanded && !failure;
    return (
      <>
        <SharedVideoStage
          videoRef={ref}
          hlsRef={hlsRef}
          tracksVersion={tracksVersion}
          title={item.title}
          close={failure ? close : () => expand(false)}
          error={failure}
          notice={notice}
          audio={{
            ...transport,
            onFinished: finished,
            multipart,
            onPrevious: previous,
            ...skip,
            artwork,
            docked,
            stop: close,
          }}
        />
        {docked && (
          <>
            <div className="bf-mini-spacer" aria-hidden />
            {notice && <div className="fixed bottom-[var(--bf-mini-height)] z-50">{notice}</div>}
            <MiniPlayer
              key={String(error)}
              videoRef={ref}
              mediaID={entryKey(choice)}
              title={item.title}
              credits={[]}
              artworkURL={artwork}
              songScale={1}
              multipart={multipart}
              skipBack={skip.skipBack}
              skipForward={skip.skipForward}
              onNext={transport.onNext}
              onPrevious={previous}
              nextTitle={transport.nextTitle}
              previousTitle={transport.previousTitle}
              onOpen={() => expand(!expanded)}
              onStop={close}
            />
          </>
        )}
      </>
    );
  }
  return (
    <section className="sticky top-0 z-10 space-y-2 rounded-xl border bg-background p-3 shadow-lg">
      <div className="flex items-center gap-2">
        <Avatar source={source} image={image} />
        <span>
          {source} · {t(route)}
        </span>
        <strong className="flex-1 wrap-anywhere">{item.title}</strong>
        <Button variant="ghost" aria-label={t("circleClosePlayer")} onClick={close}>
          <X />
        </Button>
      </div>
      {notice}
      {failure || (
        <video
          ref={ref}
          playsInline
          controls
          autoPlay
          onLoadedMetadata={updatePicture}
          onResize={updatePicture}
          onEmptied={() => setPicture(null)}
          className={picture ? "aspect-video max-h-[60vh] w-full bg-scrim" : "h-14 w-full"}
        >
          <track kind="captions" />
        </video>
      )}
    </section>
  );
}
function revealCover(img: HTMLImageElement | null) {
  if (img?.complete && img.naturalWidth > 0) img.dataset.loaded = "true";
}

export function CircleCover({
  source,
  id,
  className,
}: {
  source: Source;
  id: string;
  className: string;
}) {
  const src =
    source === local
      ? "/api/media/artwork/" + encodeURIComponent(id) + "/poster"
      : peer(source).prefix + "/art/" + encodeURIComponent(id);
  return (
    <img
      key={src}
      src={src}
      alt=""
      loading="lazy"
      ref={revealCover}
      data-loaded="false"
      onLoad={(event) => {
        event.currentTarget.dataset.loaded = "true";
      }}
      className={
        className +
        " object-cover opacity-0 transition-opacity data-[loaded=true]:opacity-100 motion-reduce:transition-none"
      }
    />
  );
}

export function CirclesPage() {
  const t = useT();
  const { manifest } = useSession();
  const [filter, setFilter] = useState<Source | "All servers">("All servers");
  const [library, setLibrary] = useState("");
  const [q, setQ] = useState("");
  const [page, setPage] = useState(0);
  const [retry, setRetry] = useState(0);
  const scope = JSON.stringify([filter, library, q, page, retry]);
  const [loaded, setLoaded] = useState<{ scope: string; manifest: typeof manifest }>();
  const stale = scope !== loaded?.scope || manifest !== loaded.manifest;
  const [data, setData] = useState<Partial<Record<Source, Catalog>>>({});
  const [failed, setFailed] = useState<Source[]>([]);
  const [pending, setPending] = useState(0);
  const [choice, setChoice] = useState<Selection>();
  const [pictures, setPictures] = useState(() =>
    Object.fromEntries(sources.map((s) => [s, localStorage.getItem(avatarKey(s)) ?? ""])),
  );
  const [imageError, setImageError] = useState(false);
  useEffect(() => {
    const ac = new AbortController();
    const selected = sources.filter((s) => filter === "All servers" || filter === s);
    setFailed([]);
    setPending(selected.length);
    const timer = setTimeout(async () => {
      const next: Partial<Record<Source, Catalog>> = {};
      const unavailable: Source[] = [];
      await Promise.all(
        selected.map(async (source) => {
          async function load(): Promise<Catalog> {
            if (source === "Development") {
              const items = await fetchSourceItems(
                {
                  kind: "all-items",
                  query: q,
                  libraryID: library,
                  entityID: "",
                  fieldFilters: null,
                  limit: size + 1,
                  offset: page * size,
                },
                ac.signal,
              );
              return {
                more: items.length > size,
                items: items.slice(0, size).filter((i) => !i.locked),
                libraries: Object.fromEntries((manifest?.libraries ?? []).map((l) => [l.id, l])),
              };
            }
            const res = await fetch(
              peer(source).prefix +
                "/catalog?" +
                new URLSearchParams({ q, library, offset: String(page * size) }),
              { signal: ac.signal, cache: "no-store" },
            );
            if (!res.ok) throw Error();
            return res.json();
          }
          try {
            next[source] = await load();
          } catch {
            unavailable.push(source);
          }
          if (ac.signal.aborted) return;
          setData({ ...next });
          setLoaded({ scope, manifest });
          setFailed([...unavailable]);
          setPending((count) => count - 1);
        }),
      );
    }, 220);
    return () => {
      clearTimeout(timer);
      ac.abort();
    };
  }, [filter, library, q, page, manifest, retry, scope]);
  const rows = combine(data)
    .map((row) =>
      row.filter(
        ({ source, item }) =>
          (filter === "All servers" || source === filter) &&
          (!library || item.libraryID === library),
      ),
    )
    .filter((row) => row.length > 0);
  const libs = Object.fromEntries(
    Object.values(data).flatMap((c) => Object.entries(c?.libraries ?? {})),
  );
  async function picture(source: Source, file?: File) {
    try {
      const image = file ? await thumbnail(file) : "";
      localStorage.setItem(avatarKey(source), image);
      setPictures((p) => ({ ...p, [source]: image }));
      setImageError(false);
    } catch {
      setImageError(true);
    }
  }
  return (
    <AppShell actions={<ViewerActions />}>
      <PageContainer>
        <PageHeader
          title={t("circleTitle")}
          subtitle={t("circleManageServerPicturesAnd")}
          back={{ to: "/", label: t("circleHome") }}
        />
        <div className="flex flex-wrap items-center gap-2">
          {(["All servers", ...sources] as const).map((s) => (
            <Button
              key={s}
              variant={filter === s ? "default" : "outline"}
              aria-pressed={filter === s}
              onClick={() => {
                setFilter(s);
                setLibrary("");
                setPage(0);
              }}
            >
              {s !== "All servers" && <Avatar source={s} image={pictures[s]} />}{" "}
              {s === "All servers"
                ? t("circleAllServers")
                : s === local
                  ? t("circleDevelopment")
                  : s}
            </Button>
          ))}
        </div>
        <details>
          <summary className="cursor-pointer text-sm text-muted-foreground">
            {t("circleServerPicturesOnThis")}
          </summary>
          {sources.map((s) => (
            <div key={s} className="mt-3 flex flex-wrap items-center gap-2">
              <Avatar source={s} image={pictures[s]} />
              <label>
                {s === local ? t("circleDevelopment") : s}
                <Input
                  type="file"
                  accept="image/png,image/jpeg,image/webp"
                  onChange={(e) => {
                    const file = e.target.files?.[0];
                    if (file) void picture(s, file);
                    e.target.value = "";
                  }}
                />
              </label>
              <Button variant="outline" onClick={() => picture(s)}>
                {t("circleReset")}
              </Button>
            </div>
          ))}
          {imageError && <InlineAlert tone="danger">{t("circlePictureError")}</InlineAlert>}
        </details>
        <div className="flex flex-wrap gap-2">
          <Input
            className="min-w-48 flex-1"
            type="search"
            value={q}
            aria-label={t("circleSearchCircles")}
            placeholder={t("circleSearchTitlesAndArtists")}
            onChange={(e) => {
              setQ(e.target.value);
              setPage(0);
            }}
          />
          <NativeSelect
            aria-label={t("library")}
            value={library}
            onValueChange={(v) => {
              setLibrary(v);
              setPage(0);
            }}
          >
            <option value="">{t("circleAllLibraries")}</option>
            {Object.values(libs).map((l) => (
              <option key={l.id} value={l.id}>
                {l.title}
              </option>
            ))}
          </NativeSelect>
          <Button variant="outline" onClick={() => setRetry((n) => n + 1)}>
            {t("circleRefresh")}
          </Button>
        </div>
        {choice && (
          <Player
            key={choice.source + choice.item.id}
            choice={choice}
            close={() => setChoice(undefined)}
            image={pictures[choice.source]}
          />
        )}
        {failed.map((s) => (
          <InlineAlert key={s} tone="danger">
            {t("circleServerError", { source: s === local ? t("circleDevelopment") : s })}
            {s !== local && <Pairing source={s} refresh={() => setRetry((n) => n + 1)} />}
          </InlineAlert>
        ))}
        <div role="status" className="text-sm text-muted-foreground">
          {pending
            ? t("circleLoadingLibraries")
            : rows.length
              ? t("circleCount", { count: rows.length })
              : t("circleNoMatchingTitles")}
        </div>
        <ul aria-busy={pending > 0} className="divide-y">
          {rows.map((row) => {
            const { item, source } = row[0];
            return (
              <li key={source + item.id} className="flex flex-wrap items-center gap-3 py-3">
                <div className="flex min-w-48 flex-1 items-center gap-3">
                  <div className="size-14 shrink-0 rounded-md bg-muted">
                    <CircleCover source={source} id={item.id} className="size-full rounded-md" />
                  </div>
                  <div className="min-w-0">
                    <h2 className="wrap-anywhere font-semibold">{item.title}</h2>
                    <p className="wrap-anywhere text-sm text-muted-foreground">
                      {[item.byline?.join(", "), item.year, libs[item.libraryID ?? ""]?.title]
                        .filter(Boolean)
                        .join(" · ")}
                    </p>
                  </div>
                </div>
                <div className="flex flex-wrap gap-2">
                  {row.map((c) => {
                    const browseOnly =
                      data[c.source]?.libraries[c.item.libraryID ?? ""]?.mode === "browse";
                    const source = c.source === local ? t("circleDevelopment") : c.source;
                    return (
                      <Button
                        key={c.source}
                        disabled={stale || browseOnly}
                        variant="outline"
                        aria-label={t(browseOnly ? "circleBrowseFrom" : "circlePlayFrom", {
                          title: c.item.title,
                          source,
                        })}
                        onClick={() => setChoice(c)}
                      >
                        <Avatar source={c.source} image={pictures[c.source]} />
                        {source}
                        {browseOnly ? " · " + t("circleBrowseOnly") : <CirclePlay size={16} />}
                      </Button>
                    );
                  })}
                </div>
              </li>
            );
          })}
        </ul>
        <div className="flex items-center justify-center gap-3">
          <Button variant="outline" disabled={!page} onClick={() => setPage(page - 1)}>
            {t("circlePrevious")}
          </Button>
          {t("circlePage", { page: page + 1 })}
          <Button
            variant="outline"
            disabled={!!pending || !Object.values(data).some((d) => d?.more)}
            onClick={() => setPage(page + 1)}
          >
            {t("circleNext")}
          </Button>
        </div>
      </PageContainer>
    </AppShell>
  );
}
