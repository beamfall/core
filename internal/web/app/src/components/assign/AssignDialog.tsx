import { FolderInput } from "lucide-react";
import { useEffect, useState } from "react";
import { fetchMedia } from "@/areas/viewer/lib/mediaDetail";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogTitle, DialogTrigger } from "@/components/ui/dialog";
import { ActionTooltip } from "@/components/ui/tooltip";
import { fixMatchCurrent, fixMatchSources } from "@/lib/graphql";
import type { FixMatchSourceInfo } from "@/lib/graphql/manage";
import { useT } from "@/lib/i18n";
import { AssignLibraryPanel } from "./AssignLibraryPanel";
import { type AssignItem, AssignPanel } from "./AssignPanel";

type Selection = Pick<AssignItem, "mediaID"> & Partial<AssignItem>;

interface Assignment {
  items: [AssignItem, ...AssignItem[]];
  sources: FixMatchSourceInfo[];
  allSources: FixMatchSourceInfo[];
}

// The From library tab files tracks under an existing album: it applies when
// a source walks release and track levels, as the music plugin's does.
function musicTracks(assignment: Assignment) {
  return assignment.sources.some((source) => source.childLevels.includes("track"));
}

async function loadAssignment(
  selection: readonly [Selection, ...Selection[]],
  signal: AbortSignal,
): Promise<Assignment> {
  const load = async (item: Selection) => {
    const [media, current, sources] = await Promise.all([
      item.title !== undefined ? null : fetchMedia(item.mediaID, signal),
      fixMatchCurrent(item.mediaID),
      fixMatchSources(item.mediaID),
    ]);
    if (!media && item.title === undefined) throw new Error("Media unavailable");
    return {
      item: {
        mediaID: item.mediaID,
        title: media?.title ?? item.title ?? "",
        year: media?.year ?? item.year,
        sequence: media?.sequence ?? item.sequence,
        index: media?.index ?? item.index,
        current,
      },
      sources,
    };
  };
  const [first, ...rest] = await Promise.all(selection.map(load));
  const sameSource = (a: FixMatchSourceInfo, b: FixMatchSourceInfo) =>
    a.pluginID === b.pluginID && a.scraperID === b.scraperID;
  return {
    items: [first.item, ...rest.map(({ item }) => item)],
    sources: first.sources.filter((source) =>
      rest.every((entry) => entry.sources.some((other) => sameSource(source, other))),
    ),
    allSources: [first, ...rest].flatMap(({ sources }) => sources),
  };
}

/** The caller supplies a selection from the manager-only entry point. */
export function AssignDialog({
  selection,
  disabled,
  label,
  iconOnly = false,
  onChanged,
}: {
  selection: readonly Selection[];
  disabled?: boolean;
  label?: string;
  iconOnly?: boolean;
  onChanged?: () => void;
}) {
  const t = useT();
  const [opened, setOpened] = useState<readonly [Selection, ...Selection[]] | null>(null);
  const [assignment, setAssignment] = useState<Assignment | null>(null);
  const [failed, setFailed] = useState(false);
  const [writing, setWriting] = useState(false);
  const [changed, setChanged] = useState(false);
  const [tab, setTab] = useState<"source" | "library">("source");

  useEffect(() => {
    if (!opened) return;
    const controller = new AbortController();
    loadAssignment(opened, controller.signal)
      .then((next) => {
        if (!controller.signal.aborted) setAssignment(next);
      })
      .catch(() => {
        if (!controller.signal.aborted) setFailed(true);
      });
    return () => controller.abort();
  }, [opened]);

  return (
    <Dialog
      open={opened !== null}
      onOpenChange={(open) => {
        if (writing) return;
        if (open) {
          const [first, ...rest] = new Map(selection.map((item) => [item.mediaID, item])).values();
          if (first) setOpened([first, ...rest]);
        } else {
          setOpened(null);
          setAssignment(null);
          setFailed(false);
          if (changed) onChanged?.();
          setChanged(false);
          setTab("source");
        }
      }}
    >
      {iconOnly ? (
        <ActionTooltip label={label ?? t("assignAction")} disabled={opened !== null}>
          <DialogTrigger asChild>
            <Button
              type="button"
              size="icon-sm"
              variant="ghost"
              className="text-muted-foreground hover:text-foreground"
              aria-label={label ?? t("assignAction")}
              title={label ?? t("assignAction")}
              disabled={disabled || selection.length === 0}
            >
              <FolderInput aria-hidden />
            </Button>
          </DialogTrigger>
        </ActionTooltip>
      ) : (
        <DialogTrigger asChild>
          <Button
            type="button"
            size="sm"
            variant="outline"
            disabled={disabled || selection.length === 0}
          >
            {label ?? t("assignAction")}
          </Button>
        </DialogTrigger>
      )}
      <DialogContent
        className={`max-h-[85dvh] overflow-y-auto sm:max-w-xl ${
          assignment?.sources.some((source) => source.supportsChildren) ? "lg:max-w-5xl" : ""
        }`}
        showCloseButton={!writing}
      >
        <DialogTitle>{t("assignHeading")}</DialogTitle>
        {failed && <p role="alert">{t("assignLoadFailed")}</p>}
        {!failed && !assignment && <p role="status">{t("loading")}</p>}
        {assignment && musicTracks(assignment) && (
          <div className="flex gap-2" role="group" aria-label={t("assignHeading")}>
            {(["source", "library"] as const).map((entry) => (
              <Button
                key={entry}
                type="button"
                size="sm"
                variant={tab === entry ? "default" : "outline"}
                aria-pressed={tab === entry}
                disabled={writing}
                onClick={() => setTab(entry)}
              >
                {t(entry === "source" ? "assignTabSource" : "assignTabLibrary")}
              </Button>
            ))}
          </div>
        )}
        {assignment && tab === "library" && musicTracks(assignment) && (
          <AssignLibraryPanel
            items={assignment.items}
            onWriteChange={setWriting}
            onFinished={() => setChanged(true)}
          />
        )}
        {assignment && (tab === "source" || !musicTracks(assignment)) && (
          <AssignPanel
            items={assignment.items}
            sources={assignment.sources}
            matchSources={assignment.allSources}
            defaultSource={assignment.sources.find((source) => source.isDefault)}
            dialog
            onWriteChange={setWriting}
            onFinished={(results) => {
              if (results.some((result) => !result.error)) setChanged(true);
            }}
          />
        )}
      </DialogContent>
    </Dialog>
  );
}
