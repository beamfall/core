import { Headphones, ListMusic } from "lucide-react";
import { useEffect, useState } from "react";
import { useNavigate } from "react-router";
import { InlineAlert } from "@/components/layout";
import { Button } from "@/components/ui/button";
import { fetchSourceItems, type SourceItem } from "@/lib/graphql";
import { useT } from "@/lib/i18n";
import { useSession, useViewerIdentity } from "@/lib/session";
import { mediaPath } from "../../lib/mediaAddress";
import { MUSIC_QUEUE_PARAM, playableMusic, useMusicQueue } from "../../lib/musicQueue";
import { audioQueue, formatDuration } from "../../lib/trackList";
import { useActivePlayingMediaID } from "../../lib/watchQueue";
import { MusicQueuePanel } from "../../player/MusicQueuePanel";
import { TrackList } from "../TrackList";
import { type ListeningView, listeningViews } from "./ListeningNav";

const sources = {
  new: { kind: "subscription-new", empty: "listenNewEmpty" },
  progress: { kind: "continue-watching", empty: "listenProgressEmpty" },
  history: { kind: "recently-played", empty: "listenHistoryEmpty" },
} as const;
const pageSize = 40;

export function ListeningPageContent({
  view,
  libraryID,
}: {
  view: Exclude<ListeningView, "discover">;
  libraryID: string;
}) {
  const t = useT();
  const identity = useViewerIdentity();
  const label = t(listeningViews.find((item) => item.id === view)!.label);
  return (
    <section
      className="bf-episodes flex min-w-0 flex-col gap-4"
      key={JSON.stringify([identity, libraryID, view])}
    >
      <h2 className="bf-section-title">{label}</h2>
      {view === "queue" ? (
        <ProfileQueue />
      ) : (
        <ListeningRows libraryID={libraryID} view={view} label={label} />
      )}
    </section>
  );
}

function ListeningRows({
  view,
  libraryID,
  label,
}: {
  view: keyof typeof sources;
  libraryID: string;
  label: string;
}) {
  const t = useT();
  const [items, setItems] = useState<SourceItem[]>([]);
  const [offset, setOffset] = useState(0);
  const [attempt, retry] = useState(0);
  const [status, setStatus] = useState<"pending" | "more" | "done" | "failed">("pending");
  const { kind, empty } = sources[view];
  useEffect(() => {
    const controller = new AbortController();
    setStatus("pending");
    fetchSourceItems(
      { kind, libraryID, entityID: "", fieldFilters: null, limit: pageSize, offset },
      controller.signal,
    )
      .then((page) => {
        if (controller.signal.aborted) return;
        setItems((previous) => {
          const byID = new Map(previous.map((item) => [item.id, item]));
          for (const item of page)
            if (item.kind === "media" && (!item.libraryID || item.libraryID === libraryID))
              byID.set(item.id, item);
          return [...byID.values()];
        });
        setStatus(page.length === pageSize ? "more" : "done");
      })
      .catch(() => {
        if (!controller.signal.aborted) setStatus("failed");
      });
    return () => controller.abort();
  }, [kind, libraryID, offset, attempt]);
  const rows = items.map((item, index) => {
    const state = item.engagement;
    const durationSeconds = state?.durationSeconds ?? item.durationSeconds;
    const position = state?.positionSeconds ?? 0;
    const progress = state?.completed
      ? t("feedsPlayed")
      : position > 0 && durationSeconds && durationSeconds > position
        ? t("episodeLeft", { time: formatDuration(durationSeconds - position) })
        : "";
    return {
      number: index + 1,
      item,
      durationSeconds,
      artist: [item.container?.title ?? item.byline?.join(", "), progress]
        .filter(Boolean)
        .join(" · "),
    };
  });
  return (
    <>
      {rows.length > 0 && (
        <TrackList rows={rows} queue={view === "new" ? audioQueue(items) : null} label={label} />
      )}
      {status === "pending" && <p role="status">{t("loading")}</p>}
      {status === "done" && !rows.length && (
        <div className="flex flex-col items-center gap-3 py-12 text-center text-[var(--text-secondary)]">
          <Headphones aria-hidden className="size-8" />
          <p>{t(empty)}</p>
        </div>
      )}
      {status === "more" && (
        <Button
          variant="outline"
          className="self-center"
          onClick={() => setOffset(offset + pageSize)}
        >
          {t("loadMore")}
        </Button>
      )}
      {status === "failed" && (
        <>
          <InlineAlert tone="danger">{t("feedsLoadFailed")}</InlineAlert>
          <Button className="self-start" onClick={() => retry(attempt + 1)}>
            {t("tryAgain")}
          </Button>
        </>
      )}
    </>
  );
}

function ProfileQueue() {
  const t = useT();
  const navigate = useNavigate();
  const { session } = useSession();
  const current = useActivePlayingMediaID();
  const { view, refresh } = useMusicQueue();
  useEffect(() => {
    void refresh();
  }, [refresh]);
  function play() {
    const first = view?.rows?.find(playableMusic);
    if (!first || !session?.profileID) return;
    navigate(
      mediaPath("watch", first.id) +
        "?" +
        new URLSearchParams({ [MUSIC_QUEUE_PARAM]: session.profileID }),
    );
  }
  return (
    <>
      <p className="flex items-center gap-2 text-sm text-[var(--text-secondary)]">
        <ListMusic aria-hidden className="size-4" />
        {t("listenQueueScope")}
      </p>
      <MusicQueuePanel
        inline
        open
        onOpenChange={() => {}}
        currentID={current ?? ""}
        onPlay={play}
        onRetry={() => void refresh(true)}
        queue={view}
      />
    </>
  );
}
