import { useCallback, useEffect, useState } from "react";
import {
  EmptyLine,
  ErrorLine,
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

// CONVERT (apple ADR-0003 §2): the convert-job queue and progress, read from the
// job substrate filtered to the convert job kind. Core serves no GraphQL mutation
// that enqueues a conversion (CORE-3810), so this page only monitors jobs.
export function ConvertPage() {
  return (
    <div className="space-y-4">
      <ConvertQueueSection />
    </div>
  );
}

function ConvertQueueSection() {
  const t = useT();
  const [jobs, setJobs] = useState<JobInfo[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");

  const load = useCallback(async () => {
    setError("");
    setLoading(true);
    try {
      setJobs(await fetchConvertJobs());
    } catch {
      setError(t("jobsUnavailable"));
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
      <ErrorLine message={error} />
    </ManageSection>
  );
}
