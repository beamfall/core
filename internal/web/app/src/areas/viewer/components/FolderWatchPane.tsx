import { Suspense } from "react";
import { useT } from "@/lib/i18n";
import { LazyHostedPlayer } from "../player/LazyPlayerPage";
import type { WatchEntry } from "../player/PlayerHost";

/** The Folders view's player, or where it will be until a video is chosen (CORE-4977). */
export function FolderWatchPane({
  entry,
  onAdvance,
  onStop,
}: {
  entry: WatchEntry | null;
  onAdvance: (entry: WatchEntry) => void;
  onStop: () => void;
}) {
  const t = useT();
  return (
    <div className="bf-folder-player">
      {entry ? (
        <Suspense fallback={<div className="bf-inline-player bf-media bg-scrim" />}>
          <LazyHostedPlayer
            entry={entry}
            docked={false}
            inline
            onAudioChange={ignoreAudio}
            onAdvanceDocked={onAdvance}
            onStop={onStop}
          />
        </Suspense>
      ) : (
        <p className="bf-folder-player-empty">{t("libraryFoldersWatchChoose")}</p>
      )}
    </div>
  );
}

// Only the player host docks audio; this player ends with its page.
function ignoreAudio() {}
