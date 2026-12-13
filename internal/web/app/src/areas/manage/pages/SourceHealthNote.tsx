import type { LibrarySourceHealth } from "@/lib/graphql/types";
import { useT } from "@/lib/i18n";
import { formatDateTime } from "../lib/schedule";

/** Quiet muted status note shown when a Library's source is not answering (CORE-4556). */
export function SourceHealthNote({ sourceHealth }: { sourceHealth?: LibrarySourceHealth | null }) {
  const t = useT();
  if (sourceHealth?.state !== "notAnswering") return null;
  const raw = sourceHealth.lastSuccessAt?.trim();
  const time = raw ? formatDateTime(raw) : "";
  return (
    <p className="text-xs text-muted-foreground" role="status">
      {time ? t("sourceNotAnsweringSince", { time }) : t("sourceNotAnswering")}
    </p>
  );
}
