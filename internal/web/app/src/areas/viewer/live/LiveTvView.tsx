// A live Library's page (ADR-0244 D5, CORE-3778): what is on now on each
// Live Source, and a time-grid guide over a scrollable window. Choosing a
// source, or a slot airing now, opens the full-screen live player. Source
// configuration stays on the Console; nothing here names a provider.
import { Lock } from "lucide-react";
import { useEffect, useState } from "react";
import { Link } from "react-router";
import { Button } from "@/components/ui/button";
import type { LiveSource } from "@/lib/graphql/live";
import { useT } from "@/lib/i18n";
import { LiveGuideGrid } from "./LiveGuideGrid";
import { LiveSourceMark, slotTitle, useSlotTime } from "./LiveParts";
import { airingProgress, isAiring, livePlayerPath, minutesLeft, slotStart } from "./liveGuide";
import { useLiveLineup, useNow } from "./useLiveLineup";
import "./live-tv.css";

type LiveView = "now" | "guide";

export function LiveTvView({ libraryID }: { libraryID: string }) {
  const t = useT();
  const now = useNow();
  const { sources, error, reload } = useLiveLineup(libraryID);
  const [view, setView] = useState<LiveView>("now");

  // A source's now slot ended: read the lineup again for the new now/next.
  const stale = (sources ?? []).some((source) => source.now && !isAiring(source.now, now));
  useEffect(() => {
    if (stale) reload();
  }, [stale, now, reload]);

  if (!sources) {
    return error ? (
      <LiveMessage title={t("liveTvLoadError")} action={reload} />
    ) : (
      <p aria-busy="true" className="text-[var(--text-secondary)] bf-live-message">
        {t("liveTvLoading")}
      </p>
    );
  }
  if (sources.length === 0) {
    return <LiveMessage title={t("liveTvEmpty")} body={t("liveTvEmptyBody")} />;
  }

  return (
    <div className="bf-live">
      <fieldset className="bf-live-views">
        <legend className="sr-only">{t("liveTvViews")}</legend>
        {(["now", "guide"] as const).map((id) => (
          <button
            key={id}
            type="button"
            aria-pressed={view === id}
            className="bf-live-view"
            onClick={() => setView(id)}
          >
            {t(id === "now" ? "liveTvOnNow" : "liveTvGuide")}
          </button>
        ))}
      </fieldset>
      {view === "now" ? (
        <LiveLineupList libraryID={libraryID} sources={sources} now={now} />
      ) : (
        <LiveGuideGrid libraryID={libraryID} sources={sources} now={now} />
      )}
    </div>
  );
}

function LiveMessage({
  title,
  body,
  action,
}: {
  title: string;
  body?: string;
  action?: () => void;
}) {
  const t = useT();
  return (
    <div className="bf-live-message">
      <p className="text-primary">{title}</p>
      {body && <p className="text-[var(--text-secondary)]">{body}</p>}
      {action && (
        <Button variant="outline" size="sm" onClick={action}>
          {t("liveTvRetry")}
        </Button>
      )}
    </div>
  );
}

function LiveLineupList({
  libraryID,
  sources,
  now,
}: {
  libraryID: string;
  sources: LiveSource[];
  now: number;
}) {
  const t = useT();
  return (
    <ul aria-label={t("liveTvLineup")} className="bf-live-lineup">
      {sources.map((source) => (
        <li key={source.id}>
          {source.locked ? (
            <div className="bf-live-row is-locked" aria-disabled="true">
              <LiveRowBody source={source} now={now} />
            </div>
          ) : (
            <Link
              className="bf-live-row"
              to={livePlayerPath(libraryID, source.id)}
              aria-label={t("liveTvWatchChannel", { channel: source.title })}
            >
              <LiveRowBody source={source} now={now} />
            </Link>
          )}
        </li>
      ))}
    </ul>
  );
}

function LiveRowBody({ source, now }: { source: LiveSource; now: number }) {
  const t = useT();
  const time = useSlotTime();
  const current = isAiring(source.now, now) ? source.now : null;
  return (
    <>
      <LiveSourceMark source={source} />
      <div className="bf-live-row-text">
        <p className="bf-live-row-channel">
          {source.number && <span className="text-[var(--text-secondary)]">{source.number}</span>}
          <span>{source.title}</span>
          {source.locked && (
            <span className="bf-live-locked text-[var(--text-secondary)]">
              <Lock aria-hidden />
              {t("liveTvLocked")}
            </span>
          )}
        </p>
        {current ? (
          <>
            <p className="bf-live-row-now">
              <span className="text-primary">{slotTitle(current, t("liveTvWithheld"))}</span>
              <span className="text-[var(--text-secondary)]">
                {t("liveTvMinutesLeft", { minutes: minutesLeft(current, now) })}
              </span>
            </p>
            <div className="bf-live-progress" aria-hidden>
              <span style={{ width: `${airingProgress(current, now) * 100}%` }} />
            </div>
          </>
        ) : (
          <p className="text-[var(--text-secondary)]">{t("liveTvNoGuide")}</p>
        )}
        {source.next && (
          <p className="bf-live-row-next text-[var(--text-secondary)]">
            {t("liveTvNext")} · {time(slotStart(source.next))}{" "}
            {slotTitle(source.next, t("liveTvWithheld"))}
          </p>
        )}
      </div>
    </>
  );
}
