import { Check, Plus } from "lucide-react";
import { type FormEvent, useEffect, useId, useState } from "react";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import {
  addCollectionMedia,
  createCollection,
  fetchCollections,
  fetchMediaLibraryID,
  removeCollectionMedia,
} from "@/lib/graphql";
import type { CollectionInfo } from "@/lib/graphql/types";
import { useT } from "@/lib/i18n";
import { useSession } from "@/lib/session";
import { sortCollections } from "../lib/collections";

// "Add to collection" from the image viewer (CORE-2992, photos design §3.1 W3
// and W4): the item's membership in every live Collection of its own Library,
// each a toggle, plus a new Collection made and filled in one step. The words
// stay "collection", as on the Collections pivot; the dialog knows nothing
// about what the Media is. It lists the Collections the caller may change: its
// own private ones, plus the household's on a Manager Device. A Collection
// made here is private to the caller (CORE-2992); the server enforces both.
export function AddToCollectionDialog({
  mediaID,
  title,
  onClose,
}: {
  mediaID: string;
  title: string;
  onClose: () => void;
}) {
  const t = useT();
  const { isManager } = useSession();
  const nameID = useId();
  const [libraryID, setLibraryID] = useState("");
  const [collections, setCollections] = useState<CollectionInfo[] | null>(null);
  const [loadFailed, setLoadFailed] = useState(false);
  const [name, setName] = useState("");
  const [status, setStatus] = useState<{ text: string; failed: boolean } | null>(null);
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    let alive = true;
    setCollections(null);
    setLoadFailed(false);
    fetchMediaLibraryID(mediaID)
      .then(async (library) => {
        if (!library) throw new Error("media not visible");
        const list = await fetchCollections(library);
        if (!alive) return;
        setLibraryID(library);
        setCollections(
          sortCollections(
            list.filter(
              (collection) => !collection.trashedAt && (isManager || collection.private === true),
            ),
          ),
        );
      })
      .catch(() => {
        if (alive) setLoadFailed(true);
      });
    return () => {
      alive = false;
    };
  }, [isManager, mediaID]);

  function replace(next: CollectionInfo) {
    setCollections((current) => {
      const list = current ?? [];
      return list.some((entry) => entry.id === next.id)
        ? list.map((entry) => (entry.id === next.id ? next : entry))
        : [...list, next];
    });
  }

  async function run(change: () => Promise<CollectionInfo>, done: (name: string) => string) {
    setBusy(true);
    setStatus(null);
    try {
      const next = await change();
      replace(next);
      setStatus({ text: done(next.name), failed: false });
      return true;
    } catch {
      setStatus({ text: t("viewerCollectionSaveFailed"), failed: true });
      return false;
    } finally {
      setBusy(false);
    }
  }

  function toggle(collection: CollectionInfo) {
    if (busy) return;
    if (contains(collection, mediaID)) {
      void run(
        () => removeCollectionMedia(collection.id, [mediaID]),
        (name) => t("addToCollectionRemoved", { name }),
      );
    } else {
      void run(
        () => addCollectionMedia(collection.id, [mediaID]),
        (name) => t("addToCollectionAdded", { name }),
      );
    }
  }

  async function create(event: FormEvent) {
    event.preventDefault();
    const trimmed = name.trim();
    if (!trimmed || !libraryID || busy) return;
    const added = await run(
      async () => {
        const created = await createCollection({ libraryID, name: trimmed, private: true });
        // Listed now, so a failed add still leaves the new Collection to pick.
        replace(created);
        return addCollectionMedia(created.id, [mediaID]);
      },
      (name) => t("addToCollectionAdded", { name }),
    );
    if (added) setName("");
  }

  return (
    <Dialog
      open
      onOpenChange={(next) => {
        if (!next) onClose();
      }}
    >
      <DialogContent>
        <DialogHeader>
          <DialogTitle>{t("addToCollectionTitle", { title })}</DialogTitle>
          <DialogDescription>{t("viewerCollectionsPrivateHint")}</DialogDescription>
        </DialogHeader>
        {loadFailed && (
          <p role="alert" className="m-0 text-sm text-[var(--state-danger)]">
            {t("viewerCollectionsLoadFailed")}
          </p>
        )}
        {collections && collections.length === 0 && (
          <p className="m-0 text-sm text-muted-foreground">{t("viewerCollectionsEmpty")}</p>
        )}
        {collections && collections.length > 0 && (
          <ul className="m-0 flex list-none flex-col gap-1 p-0">
            {collections.map((collection) => {
              const inside = contains(collection, mediaID);
              return (
                <li key={collection.id}>
                  <Button
                    variant="ghost"
                    className="w-full justify-between"
                    disabled={busy}
                    aria-pressed={inside}
                    onClick={() => toggle(collection)}
                  >
                    <span className="flex items-center gap-2">
                      <Check aria-hidden className={inside ? "" : "invisible"} />
                      {collection.name}
                    </span>
                    <span className="text-muted-foreground">
                      {t("viewerCollectionsItemCount", { count: collection.memberCount })}
                    </span>
                  </Button>
                </li>
              );
            })}
          </ul>
        )}
        {collections && (
          <form
            className="flex items-end gap-2"
            onSubmit={create}
            aria-label={t("viewerCollectionsNew")}
          >
            <label htmlFor={nameID} className="flex flex-1 flex-col gap-1 text-sm">
              {t("viewerCollectionsNew")}
              <Input
                id={nameID}
                value={name}
                maxLength={200}
                onChange={(event) => setName(event.target.value)}
              />
            </label>
            <Button type="submit" disabled={busy || !name.trim()}>
              <Plus aria-hidden />
              {t("viewerCollectionsCreate")}
            </Button>
          </form>
        )}
        <p
          role="status"
          className={`m-0 min-h-5 text-sm${status?.failed ? " text-[var(--state-danger)]" : ""}`}
        >
          {status?.text ?? ""}
        </p>
        <DialogFooter>
          <Button variant="outline" onClick={onClose}>
            {t("viewerCollectionDone")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

/** Whether the Collection already holds the Media. */
function contains(collection: CollectionInfo, mediaID: string): boolean {
  return collection.members.some((member) => member.mediaID === mediaID);
}
