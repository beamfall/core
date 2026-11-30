import { FolderPlus, Trash2 } from "lucide-react";
import { useState } from "react";
import { Button } from "@/components/ui/button";
import { useT } from "@/lib/i18n";
import { trashMedia } from "../lib/imageViewer";
import { AddToCollectionDialog } from "./AddToCollectionDialog";

// Select mode's action bar for a photos Library (CORE-2992): the count of
// ticked items, Add to collection (the same dialog the image viewer uses) and
// Move to trash behind a confirmation. Manager devices only; the page offers
// Select to no one else.
export function PhotoSelectBar({
  mediaIDs,
  onDone,
  onTrashed,
}: {
  mediaIDs: readonly string[];
  /** Leave Select mode. */
  onDone: () => void;
  /** These items went to the trash: drop them from the grid. */
  onTrashed: (trashed: readonly string[]) => void;
}) {
  const t = useT();
  const [adding, setAdding] = useState(false);
  const [confirming, setConfirming] = useState(false);
  const [busy, setBusy] = useState(false);
  const [message, setMessage] = useState<{ text: string; failed: boolean } | null>(null);
  const count = mediaIDs.length;

  async function trash() {
    setBusy(true);
    setMessage(null);
    const ids = [...mediaIDs];
    const results = await Promise.allSettled(ids.map((id) => trashMedia(id)));
    const done = ids.filter((_, index) => results[index]?.status === "fulfilled");
    const failedCount = ids.length - done.length;
    setBusy(false);
    setConfirming(false);
    if (done.length > 0) onTrashed(done);
    setMessage(
      failedCount > 0
        ? { text: t("photoSelectTrashFailed", { count: failedCount }), failed: true }
        : { text: t("photoSelectTrashed", { count: done.length }), failed: false },
    );
  }

  return (
    <div
      role="toolbar"
      aria-label={t("photoSelectStart")}
      className="sticky bottom-3 z-10 flex flex-wrap items-center gap-2 rounded-lg border border-[var(--border)] bg-[var(--bg-root)] p-3"
    >
      <p role="status" className="m-0 mr-auto text-sm">
        {message ? message.text : t("photoSelectCount", { count })}
      </p>
      {confirming ? (
        <div role="group" aria-label={t("photoSelectTrash")} className="flex flex-wrap gap-2">
          <p className="m-0 self-center text-sm">{t("photoSelectTrashConfirm", { count })}</p>
          <Button variant="destructive" disabled={busy} onClick={() => void trash()}>
            <Trash2 aria-hidden />
            {t("photoSelectTrash")}
          </Button>
          <Button variant="outline" disabled={busy} onClick={() => setConfirming(false)}>
            {t("viewerCollectionCancel")}
          </Button>
        </div>
      ) : (
        <>
          <Button variant="outline" disabled={count === 0} onClick={() => setAdding(true)}>
            <FolderPlus aria-hidden />
            {t("photoSelectAddToCollection")}
          </Button>
          <Button variant="outline" disabled={count === 0} onClick={() => setConfirming(true)}>
            <Trash2 aria-hidden />
            {t("photoSelectTrash")}
          </Button>
          <Button onClick={onDone}>{t("photoSelectDone")}</Button>
        </>
      )}
      {adding && (
        <AddToCollectionDialog mediaIDs={mediaIDs} title="" onClose={() => setAdding(false)} />
      )}
    </div>
  );
}
