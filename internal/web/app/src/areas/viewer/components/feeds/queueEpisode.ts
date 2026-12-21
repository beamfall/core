import { getExpectedIdentity } from "@/lib/api";
import { editServerQueue } from "../../lib/musicQueue";
import {
  dispatchAddToQueueToActivePlayer,
  dispatchPlayNextToActivePlayer,
  getActivePlayingMediaID,
  type PlayQueueItem,
  stagePlayNext,
  unstagePlayNext,
} from "../../lib/watchQueue";

export async function queueEpisode(
  item: PlayQueueItem,
  identity: string | null | undefined,
  placement: "next" | "end",
  epoch?: AbortSignal | null,
) {
  const expectedIdentity = getExpectedIdentity();
  const nextItem: PlayQueueItem = { ...item, mediaClass: "audio" };
  const handled =
    placement === "next"
      ? await dispatchPlayNextToActivePlayer(nextItem, identity)
      : await dispatchAddToQueueToActivePlayer(nextItem, identity);
  if (epoch?.aborted) return;
  if (!handled) {
    await editServerQueue({
      mediaID: item.id,
      placement,
      expectedProfileID: expectedIdentity?.profileID,
      expectedIdentity,
      currentPlayingMediaID: getActivePlayingMediaID,
      signal: epoch ?? undefined,
    });
    if (epoch?.aborted) return;
    if (placement === "next") stagePlayNext(identity, nextItem);
    else unstagePlayNext(identity, nextItem.id);
  }
}
