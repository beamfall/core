import { useEffect, useMemo, useState } from "react";
import { FormField, InlineAlert } from "@/components/layout";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { displayString } from "@/lib/display";
import type { LibrarySummary } from "@/lib/graphql/types";
import { useDisplayLocale } from "@/lib/i18n";
import { type LibraryItemsGrouping } from "../lib/libraryBrowse";
import { folderStations } from "./channelFolders";
import type { ProgressIndex } from "./channelProgress";
import type { Rules } from "./channelRecommendations";
import {
  type Channel,
  channelGroups,
  type Entry,
  lineup,
  saveChannel,
} from "./libraryChannelGuide";

export function ChannelEditor({
  ruleset,
  progress,
  initial,
  libraries,
  profile,
  close,
  saved,
}: {
  progress?: ProgressIndex;
  ruleset: Rules;
  initial: Channel;
  libraries: LibrarySummary[];
  profile: string;
  close: () => void;
  saved: (c: Channel) => void;
}) {
  const [name, setName] = useState(initial.name);
  const [draft, setDraft] = useState(initial);
  const [groups, setGroups] = useState<LibraryItemsGrouping[] | null>(null);
  const [sample, setSample] = useState<Entry[] | null>(null);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");
  const [controller] = useState(() => new AbortController());
  const locale = useDisplayLocale();
  useEffect(() => {
    const c = new AbortController();
    setGroups(null);
    if (draft.folder) return;
    channelGroups(draft.libraryID, c.signal)
      .then((categories) => {
        if (!c.signal.aborted) setGroups(categories);
      })
      .catch(() => {
        if (!c.signal.aborted) setError("Categories could not be loaded.");
      });
    return () => c.abort();
  }, [draft.libraryID, draft.folder]);
  useEffect(() => {
    const c = new AbortController();
    setSample(null);
    async function preview() {
      if (!draft.split) return lineup(draft, c.signal, ruleset, progress);
      const stations = await folderStations(draft, c.signal);
      const matches: Entry[] = [];
      for (const child of stations) {
        const videos = await lineup(child, c.signal, ruleset, progress);
        if (videos.length)
          matches.push({
            id: child.id,
            title: child.name + " · " + videos.length + " videos",
            duration: 0,
          });
      }
      return matches;
    }
    preview()
      .then((items) => {
        if (!c.signal.aborted) setSample(items);
      })
      .catch(() => {
        if (!c.signal.aborted) setError("Could not preview this lineup.");
      });
    return () => c.abort();
  }, [draft, ruleset, progress]);
  const choices = useMemo(
    () =>
      groups?.flatMap((g) =>
        g.values.map((value) => ({
          kind: g.kind,
          name: value,
          label: displayString(g.title, locale) || g.kind,
        })),
      ) ?? [],
    [groups, locale],
  );
  const selected = choices.findIndex(
    (f) => f.kind === draft.filter?.kind && f.name === draft.filter?.name,
  );
  function change(next: Channel) {
    setError("");
    setSample(null);
    setDraft(next);
  }
  async function save() {
    if (!sample?.length || !name.trim() || saving) return;
    setSaving(true);
    setError("");
    try {
      saved(await saveChannel({ ...draft, name }, profile, controller.signal));
    } catch {
      setSaving(false);
      setError("Could not confirm the save. Refresh the guide before retrying.");
    }
  }
  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open && !saving) {
          controller.abort();
          close();
        }
      }}
    >
      <DialogContent className="max-h-[90dvh] overflow-y-auto">
        <DialogHeader>
          <DialogTitle>{initial.id ? "Edit channel" : "New channel"}</DialogTitle>
          <DialogDescription>A repeating schedule for your Beamfall profile.</DialogDescription>
        </DialogHeader>
        <form
          className="grid gap-4"
          onSubmit={(e) => {
            e.preventDefault();
            void save();
          }}
        >
          <FormField label="Channel name" htmlFor="channel-name">
            <Input
              id="channel-name"
              autoComplete="off"
              required
              maxLength={80}
              value={name}
              onChange={(e) => setName(e.target.value)}
              disabled={saving}
            />
          </FormField>
          <FormField label="Library" htmlFor="channel-library">
            <Select
              value={draft.libraryID}
              disabled={!!initial.id || !!initial.folder || saving}
              onValueChange={(v) => {
                if (v && v !== draft.libraryID) {
                  setGroups(null);
                  change({ ...draft, libraryID: v, filter: undefined });
                }
              }}
            >
              <SelectTrigger id="channel-library" className="w-full">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                {libraries.map((l) => (
                  <SelectItem key={l.id} value={l.id}>
                    {l.title}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          </FormField>
          {draft.folder ? (
            <FormField
              label="Folder layout"
              htmlFor="folder-layout"
              hint={
                draft.split
                  ? "Each direct subfolder includes its own nested videos. Videos at the top level are excluded."
                  : "One repeating channel with all videos in this folder and its subfolders."
              }
            >
              <Select
                value={draft.split ? "split" : "combined"}
                disabled={saving}
                onValueChange={(v) => change({ ...draft, split: v === "split" })}
              >
                <SelectTrigger id="folder-layout" className="w-full">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="combined">One channel · include subfolders</SelectItem>
                  <SelectItem value="split">One channel per subfolder</SelectItem>
                </SelectContent>
              </Select>
              <p className="truncate text-sm">{draft.folder.split("/").filter(Boolean).at(-1)}</p>
            </FormField>
          ) : (
            <FormField
              label="Genre or category"
              htmlFor="channel-filter"
              hint={groups && !choices.length ? "No categories found in this library." : undefined}
            >
              <Select
                value={draft.filter && selected < 0 ? "missing" : String(selected)}
                disabled={!groups || saving}
                onValueChange={(v) => {
                  if (v === null || v === "missing") return;
                  const f = choices[Number(v)];
                  change({ ...draft, filter: f ? { kind: f.kind, name: f.name } : undefined });
                }}
              >
                <SelectTrigger id="channel-filter" className="w-full">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="-1">All titles</SelectItem>
                  {draft.filter && selected < 0 && (
                    <SelectItem value="missing">{draft.filter.name}</SelectItem>
                  )}
                  {choices.map((f, i) => (
                    <SelectItem key={JSON.stringify(f)} value={String(i)}>
                      {f.label} · {f.name}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </FormField>
          )}
          <FormField label="Play order" htmlFor="channel-order">
            <Select
              value={draft.shuffle ? "shuffle" : "added"}
              disabled={saving}
              onValueChange={(v) => change({ ...draft, shuffle: v === "shuffle" })}
            >
              <SelectTrigger id="channel-order" className="w-full">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value="shuffle">Shuffle</SelectItem>
                <SelectItem value="added">
                  {draft.folder ? "Folder order" : "Date added · oldest first"}
                </SelectItem>
              </SelectContent>
            </Select>
          </FormField>
          <div className="rounded-lg border p-3 text-sm" aria-live="polite">
            {!sample ? (
              "Checking matches…"
            ) : sample.length ? (
              <>
                <strong>
                  {sample.length} {draft.split ? "channels" : "playable"}{" "}
                  {draft.folder ? "including nested folders" : "· up to 200"}
                </strong>
                {sample.slice(0, 3).map((item) => (
                  <p className="truncate" key={item.id}>
                    {item.title}
                  </p>
                ))}
              </>
            ) : (
              "No playable matches. Choose another source."
            )}
          </div>
          {error && <InlineAlert tone="warning">{error}</InlineAlert>}
          <div className="flex justify-end gap-2">
            <Button type="button" variant="outline" disabled={saving} onClick={close}>
              Cancel
            </Button>
            <Button type="submit" disabled={!name.trim() || !sample?.length || saving}>
              {saving ? "Saving…" : "Save channel"}
            </Button>
          </div>
        </form>
      </DialogContent>
    </Dialog>
  );
}
