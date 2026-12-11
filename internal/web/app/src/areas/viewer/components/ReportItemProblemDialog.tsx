import { useState } from "react";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Label } from "@/components/ui/label";
import { NativeSelect } from "@/components/ui/select";
import { Textarea } from "@/components/ui/textarea";
import { reportItemProblem } from "@/lib/graphql";
import type { ItemReportCategory } from "@/lib/graphql/types";
import { useT } from "@/lib/i18n";
import { ITEM_REPORT_CATEGORIES, ITEM_REPORT_CATEGORY_LABEL } from "@/lib/itemReports";

// Report a problem from a Media detail page (CORE-4256). The Profile picks a
// category from the closed set and may add details; admins see the report in
// the Console and their comments arrive in this Profile's notifications.
export function ReportItemProblemDialog({
  mediaID,
  title,
  onClose,
}: {
  mediaID: string;
  title: string;
  onClose: () => void;
}) {
  const t = useT();
  const [category, setCategory] = useState<ItemReportCategory>("video");
  const [comment, setComment] = useState("");
  const [busy, setBusy] = useState(false);
  const [sent, setSent] = useState(false);
  const [failed, setFailed] = useState(false);

  async function submit() {
    setBusy(true);
    setFailed(false);
    try {
      await reportItemProblem(mediaID, category, comment.trim());
      setSent(true);
    } catch {
      setFailed(true);
    } finally {
      setBusy(false);
    }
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
          <DialogTitle>{t("itemReportTitle", { title })}</DialogTitle>
          <DialogDescription>{t("itemReportLead")}</DialogDescription>
        </DialogHeader>
        {sent ? (
          <p role="status" className="m-0 text-sm">
            {t("itemReportSent")}
          </p>
        ) : (
          <div className="flex flex-col gap-3">
            <div className="flex flex-col gap-1">
              <Label htmlFor="item-report-category">{t("itemReportCategoryLabel")}</Label>
              <NativeSelect
                id="item-report-category"
                value={category}
                disabled={busy}
                onValueChange={(value) => setCategory(value as ItemReportCategory)}
              >
                {ITEM_REPORT_CATEGORIES.map((code) => (
                  <option key={code} value={code}>
                    {t(ITEM_REPORT_CATEGORY_LABEL[code])}
                  </option>
                ))}
              </NativeSelect>
            </div>
            <div className="flex flex-col gap-1">
              <Label htmlFor="item-report-comment">{t("itemReportCommentLabel")}</Label>
              <Textarea
                id="item-report-comment"
                value={comment}
                maxLength={2000}
                disabled={busy}
                onChange={(e) => setComment(e.target.value)}
                className="min-h-20"
              />
            </div>
            {failed && (
              <p role="alert" className="m-0 text-sm text-[var(--state-danger)]">
                {t("itemReportFailed")}
              </p>
            )}
          </div>
        )}
        <DialogFooter>
          {sent ? (
            <Button onClick={onClose}>{t("itemReportClose")}</Button>
          ) : (
            <>
              <Button variant="outline" onClick={onClose}>
                {t("itemReportCancel")}
              </Button>
              <Button disabled={busy} onClick={() => void submit()}>
                {t(busy ? "itemReportSending" : "itemReportSubmit")}
              </Button>
            </>
          )}
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
