import {
  type FormEvent,
  type ReactNode,
  useCallback,
  useEffect,
  useId,
  useRef,
  useState,
} from "react";
import { useParams } from "react-router";
import {
  FieldInput,
  FieldLabel,
  GlassCard,
  HairlineList,
  PageShell,
  PrimaryAction,
  SecondaryAction,
  SurfaceHeading,
} from "@/components/beamfall/surface";
import { InlineAlert } from "@/components/layout";
import { Button } from "@/components/ui/button";
import { Skeleton } from "@/components/ui/skeleton";
import { useDisplayLocale, useT } from "@/lib/i18n";
import { useDelayedLoading } from "@/lib/useDelayedLoading";
import { formatClockTime } from "../lib/transport";
import { GuestPlayer } from "./GuestPlayer";
import {
  fetchGuestPoster,
  fetchGuestView,
  forgetGuestToken,
  type GuestError,
  type GuestErrorKind,
  type GuestItem,
  type GuestView,
  guestErrorKind,
  loadGuestToken,
  openGuestLink,
  saveGuestToken,
} from "./guestApi";
import { useGuestPlace } from "./useGuestPlace";
import type { GuestPosition } from "./useGuestStream";

// The page a guest link opens (CORE-5112), at /web/guest/<link>. It runs
// outside the session providers (GuestApp in App.tsx). Until the password is
// accepted it names neither the item nor the server.
export function GuestLinkPage() {
  const { link = "" } = useParams();
  return <GuestLinkGate key={link} link={link} />;
}

function GuestLinkGate({ link }: { link: string }) {
  const [token, setToken] = useState(() => loadGuestToken(link));
  const [ended, setEnded] = useState(false);

  const onEnded = useCallback(() => {
    forgetGuestToken(link);
    setToken(null);
    setEnded(true);
  }, [link]);

  if (ended) return <EndedNotice onEnterAgain={() => setEnded(false)} />;
  if (token) return <OpenedLink token={token} onEnded={onEnded} />;
  return (
    <PasswordForm
      link={link}
      onOpened={(next) => {
        saveGuestToken(link, next);
        setToken(next);
      }}
    />
  );
}

function EndedNotice({ onEnterAgain }: { onEnterAgain: () => void }) {
  const t = useT();
  return (
    <PageShell>
      <GlassCard>
        <div role="alert">
          <SurfaceHeading title={t("guestPageEnded")} lead={t("guestPageEndedLead")} />
        </div>
        <SecondaryAction onClick={onEnterAgain}>{t("guestPageEnterAgain")}</SecondaryAction>
      </GlassCard>
    </PageShell>
  );
}

function PasswordForm({ link, onOpened }: { link: string; onOpened: (token: string) => void }) {
  const t = useT();
  const passwordID = useId();
  const [password, setPassword] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<GuestErrorKind | null>(null);
  const [wait, setWait] = useState(0);

  useEffect(() => {
    if (wait <= 0) return;
    const timer = window.setTimeout(() => setWait(wait - 1), 1000);
    return () => window.clearTimeout(timer);
  }, [wait]);

  async function submit(event: FormEvent) {
    event.preventDefault();
    if (busy || wait > 0 || !password) return;
    setBusy(true);
    setError(null);
    try {
      onOpened(await openGuestLink(link, password));
    } catch (failure) {
      const kind = guestErrorKind(failure);
      setError(kind);
      if (kind === "throttled") setWait((failure as GuestError).retryAfterSeconds);
      setBusy(false);
    }
  }

  let message: string | null = null;
  if (error === "refused") message = t("guestPageRefused");
  else if (error === "throttled") message = wait > 0 ? waitText(t, wait) : null;
  else if (error === "busy") message = t("guestPageBusy");
  else if (error) message = t("guestPageOffline");

  return (
    <PageShell>
      <GlassCard asChild>
        <form onSubmit={(event) => void submit(event)} className="space-y-5" noValidate>
          <SurfaceHeading title={t("guestPageTitle")} lead={t("guestPageLead")} />
          <div>
            <FieldLabel htmlFor={passwordID}>{t("guestLinkPassword")}</FieldLabel>
            <FieldInput
              id={passwordID}
              // Shown as typed: it is a one-time password read from a message.
              type="text"
              value={password}
              onChange={(event) => setPassword(event.target.value)}
              className="font-mono"
              autoComplete="off"
              autoCapitalize="none"
              autoCorrect="off"
              spellCheck={false}
              autoFocus
              aria-invalid={error === "refused"}
            />
          </div>
          {message && <InlineAlert tone="danger">{message}</InlineAlert>}
          <PrimaryAction type="submit" className="w-full" disabled={busy || wait > 0 || !password}>
            {t(busy ? "guestPageOpening" : "guestPageOpen")}
          </PrimaryAction>
        </form>
      </GlassCard>
    </PageShell>
  );
}

function waitText(t: ReturnType<typeof useT>, seconds: number): string {
  return seconds < 60
    ? t("guestPageThrottledSeconds", { count: seconds })
    : t("guestPageThrottledMinutes", { count: Math.ceil(seconds / 60) });
}

function OpenedLink({ token, onEnded }: { token: string; onEnded: () => void }) {
  const t = useT();
  const [view, setView] = useState<GuestView | null>(null);
  const [failed, setFailed] = useState(false);
  const [attempt, setAttempt] = useState(0);
  const showSkeleton = useDelayedLoading(!view && !failed);

  useEffect(() => {
    const controller = new AbortController();
    setFailed(false);
    fetchGuestView(token, controller.signal).then(setView, (error: unknown) => {
      if (controller.signal.aborted) return;
      if (guestErrorKind(error) === "refused") onEnded();
      else setFailed(true);
    });
    return () => controller.abort();
  }, [token, attempt, onEnded]);

  if (view) return <GuestItems token={token} view={view} onEnded={onEnded} />;
  return (
    <PageShell>
      <GlassCard>
        {failed ? (
          <div className="space-y-4">
            <InlineAlert tone="danger">{t("guestPageOffline")}</InlineAlert>
            <PrimaryAction type="button" onClick={() => setAttempt(attempt + 1)}>
              {t("tryAgain")}
            </PrimaryAction>
          </div>
        ) : (
          <div role="status" aria-label={t("loading")}>
            {showSkeleton && <Skeleton className="h-40 w-full" />}
          </div>
        )}
      </GlassCard>
    </PageShell>
  );
}

function GuestItems({
  token,
  view,
  onEnded,
}: {
  token: string;
  view: GuestView;
  onEnded: () => void;
}) {
  const t = useT();
  const locale = useDisplayLocale();
  const [playing, setPlaying] = useState<GuestItem | null>(null);
  // A place is held once the server has answered playback info.
  const [placedID, setPlacedID] = useState<string | null>(null);
  const [inUse, setInUse] = useState(false);
  const [gone, setGone] = useState(false);
  const positionRef = useRef<GuestPosition | null>(null);
  const castingRef = useRef(false);
  const keepCastRef = useRef(false);

  const onInUse = useCallback(() => {
    setPlacedID(null);
    setInUse(true);
  }, []);
  const onGone = useCallback(() => {
    setPlacedID(null);
    setGone(true);
  }, []);
  const playingID = playing?.mediaID ?? null;
  const onReady = useCallback(() => setPlacedID(playingID), [playingID]);
  const { check } = useGuestPlace({
    token,
    mediaID: placedID,
    moving: placedID !== playingID,
    castingRef,
    onEnded,
    onInUse,
    onGone,
  });

  const until = new Date(view.expiresAt).toLocaleString(locale, {
    dateStyle: "medium",
    timeStyle: "short",
  });
  const first = view.items[0];
  const close = () => {
    setPlaying(null);
    setPlacedID(null);
    setInUse(false);
    setGone(false);
  };

  let body: ReactNode;
  if (playing && gone) {
    body = (
      <div className="space-y-4">
        <InlineAlert tone="warning">{t("guestPageNotAvailable")}</InlineAlert>
        <SecondaryAction onClick={close}>{t("guestPageClosePlayer")}</SecondaryAction>
      </div>
    );
  } else if (playing && inUse) {
    body = (
      <div className="space-y-4">
        <InlineAlert tone="warning">
          <p className="m-0 font-medium">{t("guestPageInUse")}</p>
          <p className="m-0">{t("guestPageInUseLead")}</p>
        </InlineAlert>
        <div className="flex flex-wrap gap-3">
          <PrimaryAction type="button" onClick={() => setInUse(false)}>
            {t("tryAgain")}
          </PrimaryAction>
          <SecondaryAction onClick={close}>{t("guestPageClosePlayer")}</SecondaryAction>
        </div>
      </div>
    );
  } else if (playing) {
    const next = view.items[view.items.findIndex((i) => i.mediaID === playing.mediaID) + 1];
    body = (
      <GuestPlayer
        key={playing.mediaID}
        token={token}
        item={playing}
        next={next}
        poster={<GuestPoster token={token} mediaID={playing.mediaID} />}
        positionRef={positionRef}
        castingRef={castingRef}
        keepCastRef={keepCastRef}
        checkPlace={check}
        onReady={onReady}
        onEnded={onEnded}
        onInUse={onInUse}
        onNext={() => {
          keepCastRef.current = castingRef.current;
          setPlaying(next);
        }}
        onClose={close}
      />
    );
  } else if (!first) {
    body = <p className="m-0">{t("guestPageEmpty")}</p>;
  } else if (view.kind === "media") {
    body = (
      <PrimaryAction type="button" onClick={() => setPlaying(first)}>
        {t("play")}
      </PrimaryAction>
    );
  } else {
    body = <ItemList items={view.items} onPlay={setPlaying} />;
  }

  return (
    <PageShell width={playing ? "player" : "wide"}>
      <GlassCard>
        <div className="flex flex-col gap-5 sm:flex-row">
          {!playing && first && (
            <div className="w-36 shrink-0">
              <GuestPoster token={token} mediaID={first.mediaID} />
            </div>
          )}
          <div className="min-w-0 flex-1">
            <SurfaceHeading
              title={view.title}
              lead={t("guestPageAvailableUntil", { time: until })}
            />
            {body}
          </div>
        </div>
      </GlassCard>
    </PageShell>
  );
}

function ItemList({ items, onPlay }: { items: GuestItem[]; onPlay: (item: GuestItem) => void }) {
  const t = useT();
  // Items arrive in play order, so one group's items sit together.
  const groups: { name: string; items: GuestItem[] }[] = [];
  for (const item of items) {
    const name = item.group ?? "";
    const last = groups[groups.length - 1];
    if (last?.name === name) last.items.push(item);
    else groups.push({ name, items: [item] });
  }
  return (
    <div className="space-y-6">
      {groups.map((group) => (
        <section key={group.items[0].mediaID} aria-label={group.name || t("guestPageItems")}>
          <h2 className="m-0 mb-1 text-base font-semibold">{group.name || t("guestPageItems")}</h2>
          <HairlineList>
            {group.items.map((item) => (
              <li key={item.mediaID}>
                <Button
                  type="button"
                  variant="ghost"
                  className="h-auto min-h-11 w-full justify-start gap-3 whitespace-normal px-2 py-2 text-start"
                  aria-label={t("guestPagePlayItem", { title: item.title })}
                  onClick={() => onPlay(item)}
                >
                  {item.ordinal !== undefined && (
                    <span className="w-6 shrink-0 text-muted-foreground tabular-nums">
                      {item.ordinal}
                    </span>
                  )}
                  <span className="min-w-0 flex-1">{item.title}</span>
                  {item.durationSeconds > 0 && (
                    <span className="shrink-0 text-muted-foreground tabular-nums">
                      {formatClockTime(item.durationSeconds)}
                    </span>
                  )}
                </Button>
              </li>
            ))}
          </HairlineList>
        </section>
      ))}
    </div>
  );
}

// The poster needs the guest header, so it is fetched and shown as a blob.
function GuestPoster({ token, mediaID }: { token: string; mediaID: string }) {
  const [source, setSource] = useState<string | null>(null);
  useEffect(() => {
    const controller = new AbortController();
    let url: string | null = null;
    void fetchGuestPoster(token, mediaID, controller.signal).then((blob) => {
      if (!blob || controller.signal.aborted) return;
      url = URL.createObjectURL(blob);
      setSource(url);
    });
    return () => {
      controller.abort();
      setSource(null);
      if (url) URL.revokeObjectURL(url);
    };
  }, [token, mediaID]);
  if (!source) return null;
  return <img src={source} alt="" className="w-full rounded-[10px]" />;
}
