import { BookOpen } from "lucide-react";
import { useState } from "react";
import { Link } from "react-router";
import { AssignDialog } from "@/components/assign/AssignDialog";
import { reasonLabel } from "@/components/assign/matchLabels";
import { DataTable, EmptyState, ErrorState } from "@/components/beamfall/workbench";
import { Button } from "@/components/ui/button";
import { TableCell, TableRow } from "@/components/ui/table";
import {
  fetchLibraryHealthIssues,
  type LibraryHealthIssue,
  type LibraryIssueKind,
} from "@/lib/graphql";
import { useT } from "@/lib/i18n";
import type { StringKey } from "@/strings";
import { Section } from "../Section";
import { useAsync } from "../useAsync";
import { useEventRefresh } from "./Dashboard";

// The one Library plugin this check reads; Library health shows it when a
// Library uses that plugin.
export const AUDIOBOOK_PLUGIN_ID = "audiobook";

const KINDS = {
  "missing-cover": "bookHealthMissingCover",
  unmatched: "healthUnmatched",
  "scan-refusal": "bookHealthRefused",
  "suspected-split": "bookHealthSplit",
} satisfies Record<LibraryIssueKind, StringKey>;

const kinds = Object.keys(KINDS) as LibraryIssueKind[];
const PAGE_SIZE = 25;

function catalogChanged(event: MessageEvent): boolean {
  return event.type === "job.scan-summary" || event.type === "client.fullRefresh";
}

function FixAction({
  item,
  kind,
  refresh,
}: {
  item: LibraryHealthIssue;
  kind: LibraryIssueKind;
  refresh: () => Promise<void>;
}) {
  const t = useT();
  const id = encodeURIComponent(item.id);
  if (kind === "unmatched") {
    return (
      <AssignDialog
        selection={[{ mediaID: item.id, title: item.title }]}
        label={t("unmatchedFixMatch")}
        onChanged={() => void refresh()}
      />
    );
  }
  const action: { path: string; label: StringKey } =
    kind === "scan-refusal"
      ? { path: `/manage/unmatched/${id}`, label: "bookHealthReviewRefusal" }
      : kind === "missing-cover"
        ? { path: `/manage/items/${id}#item-metadata-artwork`, label: "editArtwork" }
        : { path: `/manage/items/${id}`, label: "itemMetadataHeading" };
  return (
    <Button asChild variant="outline" size="sm">
      <Link to={action.path}>{t(action.label)}</Link>
    </Button>
  );
}

export function AudiobookHealth() {
  const t = useT();
  const [kind, setKind] = useState<LibraryIssueKind>("missing-cover");
  const [offset, setOffset] = useState(0);
  const { data, loading, failed, refresh } = useAsync(
    (signal) =>
      fetchLibraryHealthIssues(
        {
          pluginID: AUDIOBOOK_PLUGIN_ID,
          creditRelation: "credited-on",
          creditRole: "author",
          kind,
          limit: PAGE_SIZE,
          offset,
        },
        signal,
      ),
    [kind, offset],
  );
  // Only one page is displayed. Refresh the current offset even when it is
  // several pages deep, along with every filter count.
  useEventRefresh(refresh, catalogChanged);

  const columns = [
    { key: "title", label: t("bookHealthTitle") },
    { key: "issue", label: t("bookHealthIssue") },
    { key: "fix", label: t("bookHealthFix") },
  ];
  return (
    <Section
      heading="bookHealthHeading"
      lead="bookHealthLead"
      actions={
        <Button variant="outline" size="sm" onClick={() => void refresh()} disabled={loading}>
          {t("libraryHealthRefresh")}
        </Button>
      }
    >
      <div className="flex flex-wrap gap-2">
        {kinds.map((value) => (
          <Button
            key={value}
            type="button"
            size="sm"
            variant={kind === value ? "default" : "outline"}
            aria-pressed={kind === value}
            onClick={() => {
              setKind(value);
              setOffset(0);
            }}
          >
            {t(KINDS[value])}
            {data && <span>{data.counts[value]}</span>}
          </Button>
        ))}
      </div>
      {failed && <ErrorState message="bookHealthUnavailable" />}
      {loading && !data && <p role="status">{t("loading")}</p>}
      {data && data.items.length === 0 && <EmptyState message="bookHealthEmpty" />}
      {data && data.items.length > 0 && (
        <DataTable columns={columns}>
          {data.items.map((item) => (
            <TableRow key={item.id}>
              <TableCell>
                <div className="flex min-w-40 items-center gap-3">
                  {item.coverURL ? (
                    <img
                      src={item.coverURL}
                      alt=""
                      className="size-11 rounded object-cover"
                      loading="lazy"
                    />
                  ) : (
                    <span
                      className="grid size-11 shrink-0 place-items-center rounded bg-muted"
                      aria-hidden
                    >
                      <BookOpen className="size-4 text-muted-foreground" />
                    </span>
                  )}
                  <div className="whitespace-normal">
                    <div className="font-medium">{item.title || t("bookHealthUntitled")}</div>
                    {item.credit && <div className="text-muted-foreground">{item.credit}</div>}
                  </div>
                </div>
              </TableCell>
              <TableCell className="whitespace-normal">
                {t(KINDS[kind])}
                {kind === "scan-refusal" && item.reason && (
                  <div className="text-muted-foreground">{reasonLabel(t, item.reason)}</div>
                )}
              </TableCell>
              <TableCell>
                <FixAction item={item} kind={kind} refresh={refresh} />
              </TableCell>
            </TableRow>
          ))}
        </DataTable>
      )}
      {data && (offset > 0 || offset + PAGE_SIZE < data.counts[kind]) && (
        <div className="flex flex-wrap gap-2">
          <Button
            variant="outline"
            size="sm"
            disabled={loading || offset === 0}
            onClick={() => setOffset(Math.max(0, offset - PAGE_SIZE))}
          >
            {t("bookHealthPrevious")}
          </Button>
          <Button
            variant="outline"
            size="sm"
            disabled={loading || offset + PAGE_SIZE >= data.counts[kind]}
            onClick={() => setOffset(offset + PAGE_SIZE)}
          >
            {t("bookHealthNext")}
          </Button>
        </div>
      )}
    </Section>
  );
}
