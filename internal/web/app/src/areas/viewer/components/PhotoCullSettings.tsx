import { useState } from "react";
import { SettingRow } from "@/components/layout/SettingRow";
import { ConfirmButton } from "@/components/ui/confirm-button";
import { displayString } from "@/lib/display";
import { useDisplayLocale, useT } from "@/lib/i18n";
import {
  clearPhotoCullLibrary,
  clearPhotoCullProfile,
  photoCullLibraryCounts,
  photoCullServerScope,
} from "@/lib/photoCullStore";
import { useSession } from "@/lib/session";

// Profile settings row for the browser-local photo culling flags (CORE-4759): the Libraries
// this Profile has flags for in this browser, each with a confirmed reset, and a confirmed
// reset of all of them. Ratings are server state and are never touched here.

export interface PhotoCullSettingsProps {
  /** Test seam: the browser storage the flags use. */
  storage?: Storage | null;
}

export function PhotoCullSettings({ storage }: PhotoCullSettingsProps) {
  const t = useT();
  const displayLocale = useDisplayLocale();
  const { session, manifest } = useSession();
  const profileID = session?.profileID ?? "";
  const server = photoCullServerScope();
  // Bumped after a reset so the counts below are read again.
  const [, setTick] = useState(0);
  const [report, setReport] = useState("");
  if (!profileID) return null;

  const store = storage;
  const libraries = photoCullLibraryCounts(server, profileID, store);
  const names = new Map<string, string>();
  for (const node of manifest?.navigation ?? []) {
    if (node.libraryID && !names.has(node.libraryID)) {
      names.set(node.libraryID, displayString(node.title, displayLocale));
    }
  }

  function cleared(count: number) {
    setReport(t("photoCullSettingsCleared", { count }));
    setTick((n) => n + 1);
  }

  return (
    <div className="settings-row flex flex-col gap-2" data-testid="photo-cull-settings">
      <span className="text-sm text-[var(--text-muted)]">{t("photoCullSettingsLead")}</span>
      {libraries.length === 0 ? (
        <span className="text-sm text-[var(--text-secondary)]">{t("photoCullSettingsNone")}</span>
      ) : (
        <ul className="m-0 flex list-none flex-col gap-2 p-0">
          {libraries.map(({ libraryID, count }) => (
            <li key={libraryID}>
              <SettingRow
                title={t("photoCullSettingsLibrary", {
                  library: names.get(libraryID) || t("photoCullSettingsUnknownLibrary"),
                  count,
                })}
                control={
                  <ConfirmButton
                    label={t("photoCullSettingsClear")}
                    confirm="photoCullSettingsClearConfirm"
                    variant="outline"
                    size="sm"
                    onConfirm={() =>
                      cleared(clearPhotoCullLibrary(server, profileID, libraryID, store))
                    }
                  />
                }
              />
            </li>
          ))}
        </ul>
      )}
      {libraries.length > 0 && (
        <div>
          <ConfirmButton
            label={t("photoCullSettingsClearAll")}
            confirm="photoCullSettingsClearAllConfirm"
            variant="destructive"
            size="sm"
            onConfirm={() => cleared(clearPhotoCullProfile(server, profileID, store))}
          />
        </div>
      )}
      <span role="status" aria-live="polite" className="text-sm text-[var(--text-secondary)]">
        {report}
      </span>
    </div>
  );
}
