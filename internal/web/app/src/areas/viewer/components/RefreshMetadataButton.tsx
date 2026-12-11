import { RefreshCw } from "lucide-react";
import { useState } from "react";
import { Button } from "@/components/ui/button";
import { fetchMediaMetadata, refreshMediaMetadata } from "@/lib/graphql";
import { useT } from "@/lib/i18n";

// Refresh metadata for the one item a manager is looking at (CORE-1133): the
// same mutation as Manage > item > Refresh, run from the detail page. An item
// with no identification has nothing to refresh; the reason is read from the
// item's metadata state rather than from the error text, and points at the
// match flow beside this button.
export function RefreshMetadataButton({
  mediaID,
  onRefreshed,
}: {
  mediaID: string;
  onRefreshed: () => void;
}) {
  const t = useT();
  const [busy, setBusy] = useState(false);
  const [message, setMessage] = useState("");

  const onClick = async () => {
    setBusy(true);
    setMessage("");
    try {
      await refreshMediaMetadata(mediaID);
      setMessage(t("itemMetadataRefreshed"));
      onRefreshed();
    } catch {
      const info = await fetchMediaMetadata(mediaID).catch(() => null);
      setMessage(
        info && !info.refreshable
          ? t("itemMetadataRefreshNeedsMatch")
          : t("itemMetadataRefreshFailed"),
      );
    } finally {
      setBusy(false);
    }
  };

  return (
    <>
      <Button type="button" variant="outline" size="sm" disabled={busy} onClick={onClick}>
        <RefreshCw className={busy ? "size-4 animate-spin" : "size-4"} aria-hidden />
        {t("itemMetadataRefresh")}
      </Button>
      {message && (
        <span role="status" className="text-sm text-muted-foreground">
          {message}
        </span>
      )}
    </>
  );
}
