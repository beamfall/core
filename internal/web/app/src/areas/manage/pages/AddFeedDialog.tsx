import { useState } from "react";
import { DEFAULT_LATEST_N, FOLLOW_POLICIES, policyLabelKey } from "@/areas/viewer/lib/feeds";
import {
  ErrorLine,
  HelpTip,
  ManageField,
  PathPickerField,
  PresetSelect,
} from "@/components/beamfall/workbench";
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
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { addSubscription } from "@/lib/graphql";
import { useT } from "@/lib/i18n";
import { COUNT_PRESETS } from "./EditFeedDialog";

/** Add a feed to a Library. The folder is optional: left empty, the server
 * files the feed under a folder named after it. Feed URLs can carry private
 * credentials, so a failure shows a fixed message and never the URL. */
export function AddFeedDialog({
  libraries,
  defaultPolicy,
  defaultLatestN,
  onClose,
  onAdded,
}: {
  libraries: readonly { id: string; title: string }[];
  defaultPolicy: string;
  defaultLatestN: number;
  onClose: () => void;
  onAdded: (libraryID: string) => Promise<void> | void;
}) {
  const t = useT();
  const [libraryID, setLibraryID] = useState(libraries[0]?.id ?? "");
  const [feedURL, setFeedURL] = useState("");
  const [root, setRoot] = useState("");
  const [authHeader, setAuthHeader] = useState("");
  const [policy, setPolicy] = useState<string>(
    (FOLLOW_POLICIES as readonly string[]).includes(defaultPolicy) ? defaultPolicy : "latest",
  );
  const [latestN, setLatestN] = useState(defaultLatestN || DEFAULT_LATEST_N);
  const [adding, setAdding] = useState(false);
  const [error, setError] = useState("");

  const add = async () => {
    setError("");
    const trimmed = feedURL.trim();
    if (!libraryID || !trimmed) {
      setError(t("pickLibraryFeedRoot"));
      return;
    }
    setAdding(true);
    try {
      await addSubscription({
        libraryID,
        feedURL: trimmed,
        root: root.trim() || null,
        authHeader: authHeader.trim() || null,
        downloadPolicy: policy,
        latestN: policy === "latest" ? latestN : null,
      });
    } catch {
      // Fixed message: the feed URL may carry credentials.
      setError(t("couldNotAddSubscription"));
      setAdding(false);
      return;
    }
    setAdding(false);
    await onAdded(libraryID);
    onClose();
  };

  return (
    <Dialog open onOpenChange={(open) => !open && onClose()}>
      <DialogContent className="max-h-[calc(100dvh-2rem)] overflow-y-auto sm:max-w-lg">
        <DialogHeader>
          <DialogTitle>{t("feedsManageAddTitle")}</DialogTitle>
          <DialogDescription>{t("feedsManageAddLead")}</DialogDescription>
        </DialogHeader>
        <form
          id="add-feed-form"
          className="grid gap-4"
          onSubmit={(e) => {
            e.preventDefault();
            void add();
          }}
        >
          <ManageField id="add-feed-url" label={t("feedURL")}>
            <Input
              id="add-feed-url"
              value={feedURL}
              autoComplete="off"
              spellCheck={false}
              inputMode="url"
              onChange={(e) => setFeedURL(e.target.value)}
            />
          </ManageField>
          {libraries.length > 1 && (
            <ManageField id="add-feed-library" label={t("feedsManageColLibrary")}>
              <Select value={libraryID} onValueChange={setLibraryID}>
                <SelectTrigger id="add-feed-library" className="w-full">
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
          <ManageField id="add-feed-policy" label={t("feedsPolicyLabel")}>
            <div className="flex flex-wrap items-center gap-2">
              <Select value={policy} onValueChange={setPolicy}>
                <SelectTrigger id="add-feed-policy" className="w-full sm:w-56">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {FOLLOW_POLICIES.map((p) => (
                    <SelectItem key={p} value={p}>
                      {t(policyLabelKey(p), { count: latestN })}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
              {policy === "latest" && (
                <PresetSelect
                  value={latestN}
                  presets={COUNT_PRESETS}
                  onChange={setLatestN}
                  aria-label={t("feedsManageLatestCount")}
                  className="min-w-20"
                />
              )}
            </div>
          </ManageField>
          <div data-setting="manage.subscriptions.downloadFolder">
            <PathPickerField
              id="add-feed-root"
              label={t("feedsManageFolderOptional")}
              role="downloadDestination"
              value={root}
              onChange={setRoot}
              suppressAppStoreDownload
              actions={<HelpTip label={t("downloadFolder")} text="manageSubDownloadFolderHelp" />}
            />
            <p className="mt-1 text-xs text-muted-foreground">{t("feedsManageFolderHint")}</p>
          </div>
          <ManageField
            id="add-feed-auth"
            label={t("authorizationHeader")}
            tip="manageSubAuthHeaderHelp"
            setting="manage.subscriptions.authorizationHeader"
          >
            <Input
              id="add-feed-auth"
              type="password"
              value={authHeader}
              autoComplete="off"
              onChange={(e) => setAuthHeader(e.target.value)}
            />
          </ManageField>
          <ErrorLine message={error} />
        </form>
        <DialogFooter>
          <Button type="button" variant="outline" onClick={onClose} disabled={adding}>
            {t("cancel")}
          </Button>
          <Button type="submit" form="add-feed-form" disabled={adding || libraries.length === 0}>
            {adding ? t("loading") : t("feedsManageAdd")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
