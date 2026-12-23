import type { LibrarySourceHealth } from "@/lib/graphql/types";
import { useT } from "@/lib/i18n";

/** Quiet muted status note shown when a Library's source is not answering (CORE-4556). */
export function SourceHealthNote({ sourceHealth }: { sourceHealth?: LibrarySourceHealth | null }) {
  const t = useT();
  if (sourceHealth?.state !== "notAnswering") return null;
  const last = new Date(sourceHealth.lastSuccessAt?.trim() || Number.NaN);
  return (
    <p className="text-xs text-muted-foreground" role="status">
      {Number.isNaN(last.getTime())
        ? t("sourceNotAnswering")
        : t("sourceNotAnsweringSince", { time: last.toLocaleString() })}
    </p>
  );
}
