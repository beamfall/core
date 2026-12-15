import { useState } from "react";
import {
  ALL_POLICIES,
  DEFAULT_LATEST_N,
  formatBytes,
  policyHintKey,
  policyLabelKey,
} from "@/areas/viewer/lib/feeds";
import { ErrorLine, ManageField, PresetSelect } from "@/components/beamfall/workbench";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import type { SubscriptionInfo } from "@/lib/graphql/types";
import { useDisplayLocale, useT } from "@/lib/i18n";

export const RETENTION_KINDS = [
  { value: "keep-all", key: "retentionKeepAll" as const },
  { value: "keep-last-n", key: "manageSubKeepNewest" as const },
  { value: "delete-after-played", key: "retentionDeleteAfterPlayed" as const },
];

export const COUNT_PRESETS = [1, 3, 5, 10, 25, 50].map((n) => ({ value: n, label: String(n) }));
const DEFAULT_KEEP_COUNT = 10;

export interface FeedEdit {
  downloadPolicy: string;
  latestN: number;
  confirmEverything: boolean;
  retentionKind: string;
  retentionN: number | null;
}

/** One feed's downloads and retention. Switching to Everything shows the
 * catalogue size and turns Save into the explicit confirmation. */
export function EditFeedDialog({
  subscription: sub,
  onClose,
  onSave,
}: {
  subscription: SubscriptionInfo;
  onClose: () => void;
  onSave: (edit: FeedEdit) => Promise<boolean>;
}) {
  const t = useT();
  const locale = useDisplayLocale();
  const title = sub.title || t("feedsUntitled");
  const savedPolicy = sub.downloadPolicy || "latest";
  const [policy, setPolicy] = useState(savedPolicy);
  const [latestN, setLatestN] = useState(sub.downloadLatestN || DEFAULT_LATEST_N);
  const [retentionKind, setRetentionKind] = useState(sub.retentionKind || "keep-all");
  const [retentionN, setRetentionN] = useState(sub.retentionN ?? DEFAULT_KEEP_COUNT);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");
  const confirmingEverything = policy === "everything" && savedPolicy !== "everything";
  const size = formatBytes(sub.catalogBytes ?? 0, locale);

  const save = async () => {
    setSaving(true);
    setError("");
    try {
      const ok = await onSave({
        downloadPolicy: policy,
        latestN,
        confirmEverything: confirmingEverything,
        retentionKind,
        retentionN: retentionKind === "keep-last-n" ? retentionN : null,
      });
      if (ok) onClose();
      else setError(t("feedsManageEditFailed"));
    } finally {
      setSaving(false);
    }
  };

  return (
    <Dialog open onOpenChange={(open) => !open && onClose()}>
      <DialogContent className="max-h-[calc(100dvh-2rem)] overflow-y-auto sm:max-w-lg">
        <DialogHeader>
          <DialogTitle>{t("feedsManageEditTitle", { title })}</DialogTitle>
          <DialogDescription>{t("feedsManageEditLead")}</DialogDescription>
        </DialogHeader>
        <div className="grid gap-4">
          <ManageField id="feed-edit-policy" label={t("feedsPolicyLabel")}>
            <div className="flex flex-wrap items-center gap-2">
              <Select value={policy} onValueChange={setPolicy}>
                <SelectTrigger id="feed-edit-policy" className="w-full sm:w-56">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {ALL_POLICIES.map((p) => (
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
            <p className="mt-1 text-xs text-muted-foreground">
              {t(policyHintKey(policy), { count: latestN })}
            </p>
          </ManageField>
          {confirmingEverything && (
            <p role="note" className="text-sm" style={{ color: "var(--state-warning)" }}>
              {size
                ? t("feedsEverythingBody", { title, size })
                : t("feedsEverythingUnknownSize", { title })}
            </p>
          )}
          <ManageField
            id="feed-edit-retention"
            label={t("manageSubKeepDownloads")}
            tip="manageSubKeepDownloadsHelp"
            setting="manage.subscriptions.keepDownloads"
          >
            <div className="flex flex-wrap items-center gap-2">
              <Select value={retentionKind} onValueChange={setRetentionKind}>
                <SelectTrigger id="feed-edit-retention" className="w-full sm:w-56">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {RETENTION_KINDS.map((r) => (
                    <SelectItem key={r.value} value={r.value}>
                      {t(r.key)}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
              {retentionKind === "keep-last-n" && (
                <span data-setting="manage.subscriptions.downloadsToKeep">
                  <PresetSelect
                    value={retentionN}
                    presets={COUNT_PRESETS}
                    onChange={setRetentionN}
                    aria-label={t("manageSubDownloadsToKeep")}
                    className="min-w-20"
                  />
                </span>
              )}
            </div>
          </ManageField>
          <ErrorLine message={error} />
        </div>
        <DialogFooter>
          <Button type="button" variant="outline" onClick={onClose} disabled={saving}>
            {t("cancel")}
          </Button>
          <Button type="button" onClick={() => void save()} disabled={saving}>
            {saving ? t("loading") : confirmingEverything ? t("feedsEverythingConfirm") : t("save")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
