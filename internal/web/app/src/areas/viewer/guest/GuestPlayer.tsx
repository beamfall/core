import { type ReactNode, type RefObject, useCallback, useEffect, useRef, useState } from "react";
import { FieldLabel, PrimaryAction, SecondaryAction } from "@/components/beamfall/surface";
import { InlineAlert } from "@/components/layout";
import { NativeSelect } from "@/components/ui/select";
import { useDisplayLocale, useT } from "@/lib/i18n";
import { trackLabelText } from "../components/MediaTrackPickers";
import type { PlaybackInfo } from "../lib/playback";
import { CastButtons } from "../player/cast/CastControl";
import type { CastInfoFetcher } from "../player/cast/castMedia";
import { useCast } from "../player/cast/useCast";
import { audioTrackLabel, captionTrackLabels } from "../player/streamTracks";
import { fetchGuestPlaybackInfo, type GuestItem, guestErrorKind } from "./guestApi";
import { type GuestPosition, type GuestStreamProblem, useGuestStream } from "./useGuestStream";

const PROBLEM_TEXT = {
  failed: "guestPagePlayFailed",
  "not-available": "guestPageNotAvailable",
  unsupported: "guestPageUnsupported",
} as const satisfies Record<GuestStreamProblem, string>;

const OFF = "off";

/**
 * The guest's player: the browser's own controls, track choices and Cast. It
 * is separate from the Viewer player, which needs a device session throughout.
 * Mount it with the item's id as its key.
 */
export function GuestPlayer({
  token,
  item,
  next,
  poster,
  positionRef,
  castingRef,
  keepCastRef,
  checkPlace,
  onReady,
  onEnded,
  onInUse,
  onNext,
  onClose,
}: {
  token: string;
  item: GuestItem;
  next: GuestItem | undefined;
  poster: ReactNode;
  positionRef: RefObject<GuestPosition | null>;
  castingRef: RefObject<boolean>;
  /** Set by the page when the next item should carry on on the receiver. */
  keepCastRef: RefObject<boolean>;
  checkPlace: () => Promise<boolean>;
  onReady: () => void;
  onEnded: () => void;
  onInUse: () => void;
  onNext: () => void;
  onClose: () => void;
}) {
  const t = useT();
  const locale = useDisplayLocale();
  const videoRef = useRef<HTMLVideoElement>(null);
  const [continuesCast] = useState(() => keepCastRef.current);
  const isAudio = item.mediaClass === "audio";

  const events = useRef({ onEnded, onInUse });
  events.current = { onEnded, onInUse };
  // Only this request carries the credential. The receiver gets signed media URLs.
  const fetchInfo = useCallback<CastInfoFetcher>(
    async (request) => {
      try {
        return await fetchGuestPlaybackInfo(token, request);
      } catch (error) {
        const kind = guestErrorKind(error);
        if (kind === "refused") events.current.onEnded();
        if (kind === "in-use") events.current.onInUse();
        throw error;
      }
    },
    [token],
  );
  const cast = useCast({
    videoRef,
    mediaID: item.mediaID,
    title: item.title,
    fetchInfo,
    ownCast: continuesCast ? "inherited" : "started",
  });
  castingRef.current = cast.connected;

  const stream = useGuestStream({
    videoRef,
    token,
    mediaID: item.mediaID,
    autoplay: !continuesCast,
    positionRef,
    castingRef,
    checkPlace,
    onReady,
    onEnded,
    onInUse,
  });

  const castStarted = useRef(false);
  const { connected, start } = cast;
  useEffect(() => {
    if (!continuesCast || !connected || castStarted.current) return;
    castStarted.current = true;
    start();
  }, [continuesCast, connected, start]);

  // Closing the player, or losing the link, stops the receiver too.
  const stopCast = useRef(cast.stop);
  stopCast.current = cast.stop;
  useEffect(() => {
    keepCastRef.current = false;
    return () => {
      if (castingRef.current && !keepCastRef.current) stopCast.current();
      castingRef.current = false;
    };
  }, [castingRef, keepCastRef]);

  return (
    <section aria-label={item.title}>
      {(isAudio || cast.connected) && <div className="mb-4 max-w-48">{poster}</div>}
      <h2 className="m-0 mb-3 text-lg font-semibold">{item.title}</h2>
      <video
        ref={videoRef}
        controls
        playsInline
        hidden={cast.connected || stream.problem !== null}
        aria-label={item.title}
        className={
          isAudio ? "h-14 w-full" : "aspect-video max-h-[70vh] w-full rounded-[10px] bg-background"
        }
      />
      {stream.problem && !cast.connected && (
        <div className="space-y-3">
          <InlineAlert tone="danger">{t(PROBLEM_TEXT[stream.problem])}</InlineAlert>
          {stream.problem === "failed" && (
            <PrimaryAction type="button" onClick={stream.retry}>
              {t("tryAgain")}
            </PrimaryAction>
          )}
        </div>
      )}
      <div className="mt-4 flex flex-wrap items-end gap-3">
        {stream.info && !cast.connected && (
          <TrackChoices stream={stream} info={stream.info} locale={locale} />
        )}
        {!isAudio && <CastButtons cast={cast} />}
      </div>
      <div className="mt-4 flex flex-wrap gap-3">
        {next && (
          <PrimaryAction
            type="button"
            onClick={onNext}
            className="h-auto min-h-11 whitespace-normal"
          >
            {t("guestPageNext", { title: next.title })}
          </PrimaryAction>
        )}
        <SecondaryAction onClick={onClose}>{t("guestPageClosePlayer")}</SecondaryAction>
      </div>
    </section>
  );
}

function TrackChoices({
  stream,
  info,
  locale,
}: {
  stream: ReturnType<typeof useGuestStream>;
  info: PlaybackInfo;
  locale: string;
}) {
  const t = useT();
  const text = trackLabelText(t, locale);
  const audio = info.audioTracks ?? [];
  const captions = info.captionTracks ?? [];
  const labels = captionTrackLabels(captions, text, (number) =>
    t("trackDuplicateNumber", { number }),
  );
  const playing = audio.find((track) => track.selected) ?? audio.find((track) => track.default);
  return (
    <>
      {stream.parts.length > 1 && (
        <Choice
          id="guest-part"
          label={t("guestPagePart")}
          value={String(stream.part)}
          onChange={(value) => stream.pickPart(Number(value))}
          options={stream.parts.map((_, index) => [String(index), String(index + 1)])}
        />
      )}
      {audio.length > 1 && (
        <Choice
          id="guest-audio"
          label={t("audio")}
          value={String((playing ?? audio[0]).streamIndex)}
          onChange={(value) => stream.pickAudio(Number(value))}
          options={audio.map((track) => [String(track.streamIndex), audioTrackLabel(track, text)])}
        />
      )}
      {captions.length > 0 && (
        <Choice
          id="guest-subtitles"
          label={t("subtitles")}
          value={stream.caption ?? OFF}
          onChange={(value) => stream.pickCaption(value === OFF ? null : value)}
          options={[
            [OFF, t("subtitlesOff")],
            ...captions.map((track, index): [string, string] => [track.id, labels[index] ?? ""]),
          ]}
        />
      )}
    </>
  );
}

function Choice({
  id,
  label,
  value,
  options,
  onChange,
}: {
  id: string;
  label: string;
  value: string;
  options: [value: string, label: string][];
  onChange: (value: string) => void;
}) {
  return (
    <div>
      <FieldLabel htmlFor={id}>{label}</FieldLabel>
      <NativeSelect size="default" id={id} value={value} onValueChange={onChange}>
        {options.map(([key, text]) => (
          <option key={key} value={key}>
            {text}
          </option>
        ))}
      </NativeSelect>
    </div>
  );
}
