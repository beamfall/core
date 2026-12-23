import { lazy, Suspense, useEffect, useRef, useState } from "react";
import { useMatch, useNavigate } from "react-router";
import { Button } from "@/components/ui/button";
import { local } from "@/lib/circleDirectory";
import { useT } from "@/lib/i18n";
import { useViewerIdentity } from "@/lib/session";
import { drainHistory } from "../lib/circleHistory";
import { mediaPath } from "../lib/mediaAddress";
import { navTitleState, newStartID } from "../lib/watchQueue";
import { usePlayerHost } from "./PlayerHost";
import { useSourceQueue } from "./SourceQueue";

const Player = lazy(async () => ({ default: (await import("../pages/CirclesPage")).Player }));
export function SourcePlayback() {
  const queue = useSourceQueue();
  const t = useT();
  const current = queue?.current;
  const host = usePlayerHost();
  const identity = useViewerIdentity();
  const watching = !!useMatch("/watch/*");
  const browsed = useRef(false);
  useEffect(() => {
    if (!watching) browsed.current = true;
  }, [watching]);
  const navigate = useNavigate();
  const [peerExpanded, setPeerExpanded] = useState(false);
  // A route change alone must not restart a track. Read the current view
  // when a queue selection is ready, including after a pending history save.
  const view = useRef({ watching, navigate, peerExpanded });
  view.current = { watching, navigate, peerExpanded };
  useEffect(() => {
    if (!current) {
      setPeerExpanded(false);
      return;
    }
    if (queue?.adopted || !host) return;
    if (current.source !== local) {
      if (view.current.watching) {
        // Expanding a native queue entry pushed a watch route. Peer audio
        // expands above the browse page and has no local watch address.
        setPeerExpanded(true);
        if (browsed.current) view.current.navigate(-1);
        else view.current.navigate("/", { replace: true });
      }
      return;
    }
    let live = true;
    const { id, title } = current.item;
    void drainHistory(id).then(() => {
      if (!live) return;
      const state = {
        ...navTitleState(identity, title),
        startID: newStartID(),
        tracks: current.picks,
      };
      const { watching, peerExpanded, navigate } = view.current;
      if (watching || peerExpanded) {
        setPeerExpanded(false);
        navigate(mediaPath("watch", id), {
          replace: watching,
          state: { ...state, skipPrePlay: true, selectPartyTitle: false },
        });
      } else {
        host.playDocked?.({ mediaId: id, search: "", state, fromSources: true });
      }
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
            current.slot,
            current.seek?.token,
          ])}
          choice={current}
          startAt={current.seek?.seconds}
          close={queue.clear}
          transport={queue}
          expansion={{ expanded: peerExpanded, expand: setPeerExpanded }}
          longForm={current.plugin === "audiobook"}
        />
      </Suspense>
    </>
  );
}
