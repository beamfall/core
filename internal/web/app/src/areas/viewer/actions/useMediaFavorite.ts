import { startTransition, useCallback, useEffect, useOptimistic, useState } from "react";
import { setMediaFavorite } from "../lib/imageViewer";
import { fetchMedia } from "../lib/mediaDetail";

export interface MediaFavorite {
  /** The Profile's favourite for the Media; null until the first read settles. */
  favorited: boolean | null;
  pending: boolean;
  failed: boolean;
  toggle: () => Promise<void>;
}

/**
 * The acting Profile's favourite for one Media (CORE-3727), read when enabled
 * (or taken from a page that already read it) and written with the same setFavorite mutation the image viewer uses.
 */
export function useMediaFavorite(
  mediaID: string | undefined,
  { enabled = true, known }: { enabled?: boolean; known?: boolean } = {},
): MediaFavorite {
  const [read, setRead] = useState<{ id: string; value: boolean } | null>(null);
  const [pending, setPending] = useState(false);
  const [failed, setFailed] = useState(false);

  useEffect(() => {
    if (!enabled || !mediaID || known !== undefined) return;
    const controller = new AbortController();
    fetchMedia(mediaID, controller.signal)
      .then((media) => {
        if (controller.signal.aborted) return;
        setRead(media ? { id: mediaID, value: media.favorited } : null);
        setFailed(false);
      })
      .catch(() => {
        if (!controller.signal.aborted) setFailed(true);
      });
    return () => controller.abort();
  }, [mediaID, enabled, known]);

  const favorited = read && read.id === mediaID ? read.value : (known ?? null);
  const [optimisticFavorited, setOptimisticFavorited] = useOptimistic(favorited);

  const toggle = useCallback(() => {
    if (!mediaID || favorited === null) return Promise.resolve();
    const nextValue = !favorited;
    setPending(true);
    return new Promise<void>((resolve) => {
      startTransition(async () => {
        setOptimisticFavorited(nextValue);
        try {
          const stored = await setMediaFavorite(mediaID, nextValue);
          setRead({ id: mediaID, value: stored });
          setFailed(false);
        } catch {
          setFailed(true);
        } finally {
          setPending(false);
          resolve();
        }
      });
    });
  }, [mediaID, favorited]);

  return { favorited: optimisticFavorited, pending, failed, toggle };
}
