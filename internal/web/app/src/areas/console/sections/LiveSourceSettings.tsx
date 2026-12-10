import { Loader2, Save } from "lucide-react";
import { type FormEvent, useState } from "react";
import { Button } from "@/components/ui/button";
import { fetchLiveSourceConfig, setLiveSourceConfig } from "@/lib/graphql";
import { useT } from "@/lib/i18n";
import { useAsync } from "../useAsync";
import { MutationFailure } from "./DeletedLibraries";
import {
  checkLiveSourceDraft,
  emptyLiveSourceDraft,
  firstLiveSourceProblem,
  type LiveSourceDraft,
  type LiveSourceErrors,
  LiveSourceFields,
  liveSourceFieldID,
} from "./LiveSourceFields";

// A live-source Library's settings (CORE-3984): whether a source is saved, and
// a form that replaces it. Saved values never come back from the server, so
// the form starts empty every time.
export function LiveSourceSettings({ libraryID }: { libraryID: string }) {
  const t = useT();
  const status = useAsync((signal) => fetchLiveSourceConfig(libraryID, signal), [libraryID]);
  const [draft, setDraft] = useState<LiveSourceDraft>(emptyLiveSourceDraft);
  const [errors, setErrors] = useState<LiveSourceErrors>({});
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState<string | null>(null);
  const [saved, setSaved] = useState(false);
  const idPrefix = `live-source-${libraryID}`;
  const headingID = `${idPrefix}-heading`;

  async function onSubmit(e: FormEvent) {
    e.preventDefault();
    if (busy) return;
    const checked = checkLiveSourceDraft(draft);
    if (checked.errors) {
      setErrors(checked.errors);
      const field = firstLiveSourceProblem(checked.errors);
      if (field) document.getElementById(liveSourceFieldID(idPrefix, field))?.focus();
      return;
    }
    setErrors({});
    setBusy(true);
    setFailure(null);
    setSaved(false);
    try {
      await setLiveSourceConfig(libraryID, checked.config);
      setDraft(emptyLiveSourceDraft());
      setSaved(true);
      await status.refresh();
    } catch (err) {
      setFailure(err instanceof Error ? err.message : "");
    } finally {
      setBusy(false);
    }
  }

  return (
    <section aria-labelledby={headingID} className="space-y-3">
      <h4 id={headingID} className="m-0 text-sm font-semibold text-foreground">
        {t("liveSourceHeading")}
      </h4>
      {status.data && (
        <p className="m-0 text-xs text-muted-foreground">
          {status.data.configured ? t("liveSourceConfigured") : t("liveSourceNotConfigured")}
        </p>
      )}
      <form onSubmit={onSubmit} noValidate aria-busy={busy || undefined} className="space-y-3">
        <LiveSourceFields
          idPrefix={idPrefix}
          draft={draft}
          errors={errors}
          disabled={busy}
          onChange={(next, changed) => {
            setDraft(next);
            setSaved(false);
            if (changed !== "groups" && errors[changed]) {
              setErrors(({ [changed]: _cleared, ...rest }) => rest);
            }
          }}
        />
        <MutationFailure title={t("couldNotSaveLiveSource")} reason={failure} />
        {saved && (
          <p role="status" className="m-0 text-xs text-muted-foreground">
            {t("liveSourceSaved")}
          </p>
        )}
        <Button type="submit" size="sm" variant="outline" aria-disabled={busy || undefined}>
          {busy ? (
            <Loader2 className="console-nav-icon animate-spin" aria-hidden />
          ) : (
            <Save className="console-nav-icon" aria-hidden />
          )}
          {busy ? t("saveLiveSourceBusy") : t("saveLiveSource")}
        </Button>
      </form>
    </section>
  );
}
