import { useCallback, useEffect, useState } from "react";
import {
  EmptyLine,
  ErrorState,
  ManageSection,
  ManageTable,
  StatusBadge,
  TableSkeletonRows,
} from "@/components/beamfall/workbench";
import { Button } from "@/components/ui/button";
import { TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import type { JobInfo } from "@/lib/graphql/types";
import { useT } from "@/lib/i18n";
import { jobProgressDetail, jobStatusLabel, jobStatusState } from "@/lib/jobDisplay";
import { fetchConvertJobs } from "../lib/powertools";

// CONVERT (apple ADR-0003 §2): core serves no convert-enqueue mutation yet
// (CORE-3810), so the web shows the conversion queue (existing job substrate,
// filtered to the convert job kind) with a notice instead of an enqueue form.
export function ConvertPage() {
  const t = useT();
  return (
    <div className="space-y-4">
      <ManageSection>
        <p role="status" className="text-sm text-muted-foreground">
          {t("convertUnavailableNotice")}
        </p>
      </ManageSection>
      <ConvertQueueSection />
    </div>
  );
}

function ConvertQueueSection() {
  const t = useT();
  const [jobs, setJobs] = useState<JobInfo[]>([]);
  const [loading, setLoading] = useState(true);
  const [loadFailed, setLoadFailed] = useState(false);

  const load = useCallback(async () => {
    setLoadFailed(false);
    setLoading(true);
    try {
      setJobs(await fetchConvertJobs());
    } catch {
      setLoadFailed(true);
    } finally {
      setLoading(false);
    }
  }, [t]);

  useEffect(() => {
    void load();
  }, [load]);

  return (
    <ManageSection
      title={t("convertQueueTitle")}
      actions={
        <Button type="button" variant="outline" size="sm" onClick={load}>
          {t("refresh")}
        </Button>
      }
    >
      {!loading && jobs.length === 0 ? (
        <EmptyLine message={t("noJobs")} />
      ) : (
        <ManageTable>
          <TableHeader>
            <TableRow>
              <TableHead>{t("jobs")}</TableHead>
              <TableHead>{t("consoleOverviewStatus")}</TableHead>
              <TableHead className="text-right">{t("info")}</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {loading ? (
              <TableSkeletonRows columns={3} />
            ) : (
              jobs.map((job) => (
                <TableRow key={job.id}>
                  <TableCell>
                    <div className="manage-cell-primary">{job.target?.libraryTitle || job.id}</div>
                    {job.target?.libraryTitle && (
                      <div className="font-mono text-xs text-muted-foreground">{job.id}</div>
                    )}
                  </TableCell>
                  <TableCell>
                    <StatusBadge state={jobStatusState(job.status)}>
                      {jobStatusLabel(job.status, t)}
                    </StatusBadge>
                  </TableCell>
                  <TableCell className="manage-cell-num text-right">
                    {jobProgressDetail(job, t)}
                  </TableCell>
                </TableRow>
              ))
            )}
          </TableBody>
        </ManageTable>
      )}
      {loadFailed && <ErrorState message="jobsUnavailable" onRetry={() => void load()} />}
    </ManageSection>
  );
}
