import { lazy, Suspense, useEffect } from "react";
import { Button } from "@/components/ui/button";
import { local } from "@/lib/circleDirectory";
import { useT } from "@/lib/i18n";
import { useViewerIdentity } from "@/lib/session";
import { drainHistory } from "../lib/circleHistory";
import { navTitleState } from "../lib/watchQueue";
import { usePlayerHost } from "./PlayerHost";
import { useSourceQueue } from "./SourceQueue";

const Player = lazy(async () => ({ default: (await import("../pages/CirclesPage")).Player }));
export function SourcePlayback() {
  const queue = useSourceQueue();
  const t = useT();
  const current = queue?.current;
  const host = usePlayerHost();
  const identity = useViewerIdentity();
  useEffect(() => {
    if (queue?.adopted || !current || !host || current.source !== local) return;
    let live = true;
    const { id, title } = current.item;
    void drainHistory(id).then(() => {
      if (live)
        host.playDocked?.({
          mediaId: id,
          search: "",
          state: navTitleState(identity, title),
          fromSources: true,
        });
    });
    return () => {
      live = false;
    };
  }, [host, current, identity, queue?.adopted]);
  const retry = queue?.retry && (
    <Button className="fixed bottom-[var(--bf-mini-height)] right-2 z-50" onClick={queue.retry}>
      {t("tryAgain")}
    </Button>
  );
  if (!queue || !current || current.source === local) return retry ?? null;
  return (
    <>
      {retry}
      <Suspense fallback={null}>
        <Player
          key={JSON.stringify([
            current.source,
            current.item.libraryID,
            current.item.id,
            queue.selection,
          ])}
          choice={current}
          close={queue.clear}
          transport={queue}
          longForm={current.plugin === "audiobook"}
        />
      </Suspense>
    </>
  );
}
