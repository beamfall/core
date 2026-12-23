import { useCallback, useEffect, useRef, useState } from "react";
import { fetchMedia } from "@/areas/viewer/lib/mediaDetail";
import { ErrorLine, ManageSection } from "@/components/beamfall/workbench";
import { Tabs } from "@/components/ui/tabs";
import { fetchLibraries } from "@/lib/graphql";
import type { MediaCredit } from "@/lib/graphql/types";
import { useT } from "@/lib/i18n";
import { useUnsavedGroup } from "@/lib/unsavedEdits";
import { clearViewerCache } from "@/lib/viewerCache";
import { AudiobookCreditsForm } from "./AudiobookCreditsForm";
import { AudiobookSeriesForm } from "./AudiobookSeriesForm";
import { AUDIOBOOK_PLUGIN_ID, personCredits, seriesLinks } from "./audiobookRelations";
import { MediaPartsEditor } from "./MediaPartsEditor";

const TABS = ["series", "credits", "parts"] as const;
type Tab = (typeof TABS)[number];

interface BookState {
  libraryID: string;
  credits: MediaCredit[];
}

/**
 * Assign media for an audiobook (CORE-3138): its series and number, its
 * author/narrator/translator credits, and its Parts. Renders nothing for an
 * item outside an audiobook Library.
 */
export function AudiobookTools({
  mediaID,
  onWritten,
  onDirtyChange,
}: {
  mediaID: string;
  onWritten?: () => void;
  onDirtyChange?: (dirty: boolean) => void;
}) {
  const t = useT();
  const [tab, setTab] = useState<Tab>("series");
  const report = useUnsavedGroup(TABS, onDirtyChange);
  // A form somebody opened stays mounted while hidden, so its unsaved edits survive.
  const visited = useRef(new Set<Tab>());
  visited.current.add(tab);
  const [book, setBook] = useState<BookState | null>(null);
  const [loadFailed, setLoadFailed] = useState(false);

  const load = useCallback(
    async (signal?: AbortSignal) => {
      try {
        const [media, libraries] = await Promise.all([
          fetchMedia(mediaID, signal),
          fetchLibraries(signal),
        ]);
        if (signal?.aborted) return;
        const library = libraries.find((lib) => lib.id === media?.libraryID);
        setLoadFailed(false);
        setBook(
          media && library?.pluginID === AUDIOBOOK_PLUGIN_ID
            ? { libraryID: library.id, credits: media.credits ?? [] }
            : null,
        );
      } catch {
        if (!signal?.aborted) setLoadFailed(true);
      }
    },
    [mediaID],
  );

  useEffect(() => {
    const controller = new AbortController();
    void load(controller.signal);
    return () => controller.abort();
  }, [load]);

  const refresh = () => {
    clearViewerCache();
    void load();
    onWritten?.();
  };

  if (loadFailed) {
    return (
      <ManageSection title={t("assignBookHeading")}>
        <ErrorLine message={t("assignBookLoadFailed")} />
      </ManageSection>
    );
  }
  if (!book) return null;

  return (
    <ManageSection title={t("assignBookHeading")}>
      <Tabs.Root value={tab} onValueChange={(value) => setTab(value as Tab)} className="space-y-4">
        <Tabs.List className="manage-tabs" aria-label={t("assignBookHeading")}>
          <Tabs.Tab value="series" className="manage-tab">
            {t("assignBookTabSeries")}
          </Tabs.Tab>
          <Tabs.Tab value="credits" className="manage-tab">
            {t("assignBookTabCredits")}
          </Tabs.Tab>
          <Tabs.Tab value="parts" className="manage-tab">
            {t("assignBookTabParts")}
          </Tabs.Tab>
        </Tabs.List>
        <Tabs.Panel value="series" keepMounted={visited.current.has("series")}>
          <AudiobookSeriesForm
            mediaID={mediaID}
            libraryID={book.libraryID}
            links={seriesLinks(book.credits)}
            onSaved={refresh}
            onDirtyChange={report.series}
          />
        </Tabs.Panel>
        <Tabs.Panel value="credits" keepMounted={visited.current.has("credits")}>
          <AudiobookCreditsForm
            mediaID={mediaID}
            libraryID={book.libraryID}
            credits={personCredits(book.credits)}
            onSaved={refresh}
            onDirtyChange={report.credits}
          />
        </Tabs.Panel>
        <Tabs.Panel value="parts" keepMounted={visited.current.has("parts")}>
          <MediaPartsEditor mediaID={mediaID} onChanged={refresh} onDirtyChange={report.parts} />
        </Tabs.Panel>
      </Tabs.Root>
    </ManageSection>
  );
}
