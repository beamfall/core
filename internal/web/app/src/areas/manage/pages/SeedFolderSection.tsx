import { useCallback, useEffect, useRef, useState } from "react";
import { FolderPicker } from "@/areas/setup/FolderPicker";
import {
  EmptyLine,
  ErrorLine,
  ManageField,
  ManageSection,
  ManageTable,
} from "@/components/beamfall/workbench";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import {
  acceptSubscriptionSeedFolder,
  browseServerFolders,
  fetchSubscriptionSeedFolders,
  seedSubscriptionFolder,
  skipSubscriptionSeedFolder,
} from "@/lib/graphql";
import type { FolderEntryInfo, SeedFolderInfo } from "@/lib/graphql/types";
import { useT } from "@/lib/i18n";

const STATE_KEYS = {
  pending: "feedsSeedStatePending",
  accepted: "feedsSeedStateAccepted",
  skipped: "feedsSeedStateSkipped",
} as const;

/** Seed from a folder (CORE-2964): check a folder of earlier downloads, then
 * follow or skip each proposed show. A folder whose feed is already followed
 * comes back for review too; following it marks the matched files as
 * downloaded. Errors are fixed strings: a proposed feed address can carry
 * private-feed credentials and is never shown. */
export function SeedFolderSection({
  libraries,
  onAccepted,
}: {
  libraries: { id: string; title: string }[];
  onAccepted: () => void;
}) {
  const t = useT();
  const [libraryID, setLibraryID] = useState(libraries[0]?.id ?? "");
  const [folder, setFolder] = useState("");
  const [seeds, setSeeds] = useState<SeedFolderInfo[]>([]);
  const [loadFailed, setLoadFailed] = useState(false);
  const [notice, setNotice] = useState("");
  const [error, setError] = useState("");
  const [starting, setStarting] = useState(false);
  const [busyFolder, setBusyFolder] = useState("");
  const [pickerNode, setPickerNode] = useState<FolderEntryInfo | null>(null);
  const [pickerBusy, setPickerBusy] = useState(false);
  const [pickerError, setPickerError] = useState<string | null>(null);
  const browseRef = useRef<HTMLButtonElement>(null);
  const loadGeneration = useRef(0);

  const load = useCallback(async () => {
    const generation = ++loadGeneration.current;
    setLoadFailed(false);
    if (!libraryID) return;
    try {
      const next = await fetchSubscriptionSeedFolders(libraryID);
      if (loadGeneration.current === generation) setSeeds(next);
    } catch {
      if (loadGeneration.current === generation) setLoadFailed(true);
    }
  }, [libraryID]);

  useEffect(() => {
    void load();
  }, [load]);

  async function loadPickerFolder(path?: string): Promise<boolean> {
    setPickerBusy(true);
    setPickerError(null);
    try {
      setPickerNode(await browseServerFolders(path));
      return true;
    } catch {
      setPickerError(t("setupLibraryPickerError"));
      return false;
    } finally {
      setPickerBusy(false);
    }
  }

  async function openPicker() {
    const start = folder.trim();
    if ((await loadPickerFolder(start || undefined)) || !start) return;
    if (await loadPickerFolder(undefined)) {
      setPickerError(t("setupLibraryPickerSeedError", { path: start }));
    }
  }

  function closePicker() {
    setPickerNode(null);
    setPickerError(null);
    requestAnimationFrame(() => browseRef.current?.focus());
  }

  async function onStart() {
    setNotice("");
    setError("");
    setStarting(true);
    try {
      await seedSubscriptionFolder(libraryID, folder.trim());
      setNotice(t("feedsSeedQueued"));
    } catch {
      setError(t("feedsSeedStartFailed"));
    } finally {
      setStarting(false);
    }
  }

  async function decide(seed: SeedFolderInfo, accept: boolean) {
    setError("");
    setBusyFolder(seed.folder);
    try {
      const next = accept
        ? await acceptSubscriptionSeedFolder(seed.libraryID, seed.folder)
        : await skipSubscriptionSeedFolder(seed.libraryID, seed.folder);
      setSeeds((rows) => rows.map((row) => (row.folder === next.folder ? next : row)));
      if (accept) onAccepted();
    } catch {
      setError(t("feedsSeedActionFailed"));
    } finally {
      setBusyFolder("");
    }
  }

  return (
    <ManageSection title={t("feedsSeedHeading")}>
      <div className="grid gap-4" data-setting="manage.subscriptions.seed">
        <p className="text-sm text-muted-foreground">{t("feedsSeedIntro")}</p>
        {libraries.length > 1 && (
          <ManageField id="feed-seed-library" label={t("feedsSeedLibrary")}>
            <Select value={libraryID} onValueChange={setLibraryID}>
              <SelectTrigger id="feed-seed-library" className="w-full sm:w-56">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                {libraries.map((lib) => (
                  <SelectItem key={lib.id} value={lib.id}>
                    {lib.title}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          </ManageField>
        )}
        <ManageField id="feed-seed-folder" label={t("feedsSeedFolder")}>
          <div className="flex flex-wrap items-center gap-2">
            <Input
              id="feed-seed-folder"
              value={folder}
              className="w-full min-w-0 flex-1 font-mono sm:max-w-sm"
              autoComplete="off"
              spellCheck={false}
              onChange={(e) => setFolder(e.target.value)}
            />
            <Button
              ref={browseRef}
              type="button"
              variant="outline"
              aria-expanded={pickerNode != null}
              onClick={() => (pickerNode ? closePicker() : void openPicker())}
            >
              {t("feedsSeedBrowse")}
            </Button>
            <Button
              type="button"
              disabled={starting || !libraryID || folder.trim() === ""}
              onClick={() => void onStart()}
            >
              {t("feedsSeedStart")}
            </Button>
            <Button type="button" variant="outline" onClick={() => void load()}>
              {t("feedsSeedReload")}
            </Button>
          </div>
        </ManageField>
        {pickerNode == null && pickerError ? (
          <p role="alert" className="text-sm text-destructive">
            {pickerError}
          </p>
        ) : null}
        {pickerNode != null ? (
          <FolderPicker
            node={pickerNode}
            busy={pickerBusy}
            error={pickerError}
            onOpenFolder={(path) => void loadPickerFolder(path)}
            onUse={() => {
              setFolder(pickerNode.path);
              closePicker();
            }}
            onClose={closePicker}
            labels={{
              use: t("setupLibraryPickerUse"),
              loading: t("setupLibraryPickerLoading"),
              empty: t("setupLibraryPickerEmpty"),
              close: t("setupLibraryPickerClose"),
            }}
          />
        ) : null}
        {notice && (
          <p role="status" className="text-sm text-muted-foreground">
            {notice}
          </p>
        )}
        {loadFailed ? (
          <ErrorLine message={t("feedsSeedLoadFailed")} />
        ) : seeds.length === 0 ? (
          <EmptyLine message={t("feedsSeedEmpty")} />
        ) : (
          <ManageTable>
            <TableHeader>
              <TableRow>
                <TableHead>{t("feedsSeedColShow")}</TableHead>
                <TableHead>{t("feedsSeedColFolder")}</TableHead>
                <TableHead>{t("feedsSeedColMatched")}</TableHead>
                <TableHead>{t("feedsSeedColUnmatched")}</TableHead>
                <TableHead>{t("feedsSeedColStatus")}</TableHead>
                <TableHead className="text-right">
                  <span className="sr-only">{t("feedsManageColActions")}</span>
                </TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {seeds.map((seed) => {
                const title = seed.proposedTitle || t("feedsSeedUntitled");
                const busy = busyFolder === seed.folder;
                return (
                  <TableRow key={seed.folder}>
                    <TableCell>{title}</TableCell>
                    <TableCell className="font-mono text-xs">{seed.folder}</TableCell>
                    <TableCell>{seed.matchedCount}</TableCell>
                    <TableCell>{seed.unmatchedCount}</TableCell>
                    <TableCell>{t(STATE_KEYS[seed.state] ?? "feedsSeedStatePending")}</TableCell>
                    <TableCell className="text-right">
                      {seed.state === "pending" && (
                        <div className="flex justify-end gap-2">
                          <Button
                            type="button"
                            size="sm"
                            disabled={busy || !seed.proposedFeedURL}
                            aria-label={t("feedsSeedAcceptLabel", { title })}
                            onClick={() => void decide(seed, true)}
                          >
                            {t("feedsSeedAccept")}
                          </Button>
                          <Button
                            type="button"
                            size="sm"
                            variant="outline"
                            disabled={busy}
                            aria-label={t("feedsSeedSkipLabel", { title })}
                            onClick={() => void decide(seed, false)}
                          >
                            {t("feedsSeedSkip")}
                          </Button>
                        </div>
                      )}
                    </TableCell>
                  </TableRow>
                );
              })}
            </TableBody>
          </ManageTable>
        )}
        <ErrorLine message={error} />
      </div>
    </ManageSection>
  );
}
