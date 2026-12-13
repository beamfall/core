import { DataTable, EmptyState, ErrorState } from "@/components/beamfall/workbench";
import { Skeleton } from "@/components/ui/skeleton";
import { TableCell, TableRow } from "@/components/ui/table";
import { formatRelativeTime } from "@/lib/activityDisplay";
import { fetchLibraries, fetchProfilesAdmin } from "@/lib/graphql";
import type { DeviceInfo } from "@/lib/graphql/types";
import { useDisplayLocale, useT } from "@/lib/i18n";
import { fetchUploadGrants, revokeUploadGrant, type UploadGrantInfo } from "@/lib/uploadGrants";
import { ConfirmButton } from "../ConfirmButton";
import { Section } from "../Section";
import { useAsync } from "../useAsync";

// Device upload grants (CORE-3807, CORE-4272): a phone importing photos holds one
// for a single Library, so its import outlives the Admin Session window. The
// Console lists the live ones and revokes them; the token itself is never served.

interface GrantPage {
  grants: UploadGrantInfo[];
  libraries: Map<string, string>;
  profiles: Map<string, string>;
}

// Names are a nicety: a failed name read falls back to the ID tail.
async function names<T>(
  read: Promise<T[]>,
  id: (row: T) => string,
  name: (row: T) => string,
): Promise<Map<string, string>> {
  try {
    return new Map((await read).map((row) => [id(row), name(row)]));
  } catch {
    return new Map();
  }
}

async function fetchGrantPage(signal: AbortSignal): Promise<GrantPage> {
  const grants = await fetchUploadGrants(signal);
  if (grants.length === 0) return { grants, libraries: new Map(), profiles: new Map() };
  const [libraries, profiles] = await Promise.all([
    names(
      fetchLibraries(signal),
      (l) => l.id,
      (l) => l.title,
    ),
    names(
      fetchProfilesAdmin(signal),
      (p) => p.id,
      (p) => p.name,
    ),
  ]);
  return { grants, libraries, profiles };
}

function tail(id: string): string {
  return `…${id.slice(-6)}`;
}

export function UploadGrants({ devices }: { devices: readonly DeviceInfo[] }) {
  const t = useT();
  const locale = useDisplayLocale();
  const page = useAsync(fetchGrantPage);
  const deviceNames = new Map(devices.map((d) => [d.deviceID, d.name]));
  const now = new Date();

  async function onRevoke(id: string) {
    await revokeUploadGrant(id);
    await page.refresh();
  }

  const grants = page.data?.grants ?? [];
  return (
    <Section heading="uploadGrantsHeading" lead="uploadGrantsLead">
      {page.loading ? (
        <Skeleton className="h-24 w-full" />
      ) : page.failed || !page.data ? (
        <ErrorState message="uploadGrantsUnavailable" />
      ) : grants.length === 0 ? (
        <EmptyState message="uploadGrantsEmpty" />
      ) : (
        <DataTable
          columns={[
            { key: "device", label: t("uploadGrantColDevice") },
            { key: "library", label: t("uploadGrantColLibrary") },
            { key: "profile", label: t("uploadGrantColProfile") },
            { key: "expires", label: t("uploadGrantColExpires") },
            { key: "action", numeric: true },
          ]}
        >
          {grants.map((g) => (
            <TableRow key={g.id}>
              <TableCell className="font-medium">
                {deviceNames.get(g.deviceID) ?? tail(g.deviceID)}
              </TableCell>
              <TableCell>{page.data?.libraries.get(g.libraryID) ?? tail(g.libraryID)}</TableCell>
              <TableCell>{page.data?.profiles.get(g.profileID) ?? tail(g.profileID)}</TableCell>
              <TableCell>
                <time dateTime={g.expiresAt} title={g.expiresAt}>
                  {formatRelativeTime(new Date(g.expiresAt), now, locale)}
                </time>
              </TableCell>
              <TableCell className="text-right">
                <ConfirmButton
                  label={t("uploadGrantRevoke")}
                  confirm="uploadGrantRevokeConfirm"
                  size="sm"
                  onConfirm={() => onRevoke(g.id)}
                />
              </TableCell>
            </TableRow>
          ))}
        </DataTable>
      )}
    </Section>
  );
}
