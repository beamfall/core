import { RefreshCw } from "lucide-react";
import { DataTable, EmptyState, ErrorState } from "@/components/beamfall/workbench";
import { Button } from "@/components/ui/button";
import { ConfirmButton } from "@/components/ui/confirm-button";
import { Skeleton } from "@/components/ui/skeleton";
import { TableCell, TableRow } from "@/components/ui/table";
import { formatLocalTime, formatUtcTime, parseActivityTime } from "@/lib/activityDisplay";
import {
  ApiError,
  type DeviceUploadGrant,
  fetchDeviceUploadGrants,
  revokeDeviceUploadGrant,
} from "@/lib/api";
import { fetchDevices, fetchLibraries, fetchProfilesAdmin } from "@/lib/graphql";
import { useDisplayLocale, useT } from "@/lib/i18n";
import { Section } from "../Section";
import { useAsync } from "../useAsync";

interface GrantNames {
  devices: ReadonlyMap<string, string>;
  profiles: ReadonlyMap<string, string>;
  libraries: ReadonlyMap<string, string>;
}

interface GrantPage {
  grants: DeviceUploadGrant[];
  names: GrantNames;
}

// Names are a courtesy: if a device/profile/library lookup fails or was removed,
// the grant still lists and revokes by its ID.
async function namesBy<T>(
  load: Promise<T[]>,
  id: (item: T) => string,
  name: (item: T) => string,
): Promise<Map<string, string>> {
  try {
    return new Map((await load).map((item) => [id(item), name(item)]));
  } catch {
    return new Map();
  }
}

async function fetchGrantPage(signal: AbortSignal): Promise<GrantPage> {
  const [grants, devices, profiles, libraries] = await Promise.all([
    fetchDeviceUploadGrants(signal),
    namesBy(
      fetchDevices(signal),
      (d) => d.deviceID,
      (d) => d.name,
    ),
    namesBy(
      fetchProfilesAdmin(signal),
      (p) => p.id,
      (p) => p.name,
    ),
    namesBy(
      fetchLibraries(signal),
      (l) => l.id,
      (l) => l.title,
    ),
  ]);
  return { grants, names: { devices, profiles, libraries } };
}

function Timestamp({ iso, locale }: { iso: string; locale: string }) {
  const at = parseActivityTime(iso);
  if (!at) return <span className="console-mono">{iso}</span>;
  return (
    <time dateTime={iso} title={formatUtcTime(at)}>
      {formatLocalTime(at, locale)}
    </time>
  );
}

// Live device upload grants (CORE-4272): lists active upload grants issued to
// enrolled devices and revokes any grant immediately behind a confirm.
export function DeviceUploadGrants() {
  const t = useT();
  const locale = useDisplayLocale();
  const { data, loading, failed, refresh } = useAsync(fetchGrantPage);

  async function onRevoke(id: string) {
    try {
      await revokeDeviceUploadGrant(id);
    } catch (err) {
      // A grant that already expired or was revoked is gone from the live set.
      if (!(err instanceof ApiError && err.status === 404)) throw err;
    }
    await refresh();
  }

  const grants = data?.grants ?? [];
  const names = data?.names;

  return (
    <Section
      heading="deviceUploadGrantsHeading"
      lead="deviceUploadGrantsLead"
      collapsible
      defaultOpen={failed || grants.length > 0}
      actions={
        <Button variant="outline" size="sm" onClick={() => void refresh()}>
          <RefreshCw className="console-nav-icon" aria-hidden />
          {t("refresh")}
        </Button>
      }
    >
      {loading ? (
        <Skeleton className="h-24 w-full" />
      ) : failed ? (
        <ErrorState message="deviceUploadGrantsUnavailable" onRetry={() => void refresh()} />
      ) : grants.length === 0 ? (
        <EmptyState message="deviceUploadGrantsEmpty" />
      ) : (
        <DataTable
          columns={[
            { key: "device", label: t("deviceColName") },
            { key: "profile", label: t("activityPageProfile") },
            { key: "library", label: t("activityPageLibrary") },
            { key: "created", label: t("created") },
            { key: "expires", label: t("expires") },
            { key: "action", numeric: true },
          ]}
        >
          {grants.map((grant) => {
            const deviceName = names?.devices.get(grant.deviceID);
            const profileName = names?.profiles.get(grant.profileID);
            const libraryName = names?.libraries.get(grant.libraryID);
            return (
              <TableRow key={grant.id}>
                <TableCell className="font-medium">
                  {deviceName ?? grant.deviceID}
                  {deviceName && (
                    <span className="block font-mono text-[12px] font-normal text-muted-foreground">
                      {t("deviceIDDetail", { id: grant.deviceID.slice(-6) })}
                    </span>
                  )}
                </TableCell>
                <TableCell>{profileName ?? grant.profileID}</TableCell>
                <TableCell>{libraryName ?? grant.libraryID}</TableCell>
                <TableCell>
                  <Timestamp iso={grant.createdAt} locale={locale} />
                </TableCell>
                <TableCell>
                  <Timestamp iso={grant.expiresAt} locale={locale} />
                </TableCell>
                <TableCell className="text-right">
                  <ConfirmButton
                    label={t("revoke")}
                    confirm="deviceUploadGrantRevokeConfirm"
                    size="sm"
                    onConfirm={() => onRevoke(grant.id)}
                  />
                </TableCell>
              </TableRow>
            );
          })}
        </DataTable>
      )}
    </Section>
  );
}
