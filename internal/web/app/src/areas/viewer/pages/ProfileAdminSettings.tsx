import { type FormEvent, useLayoutEffect, useRef, useState } from "react";
import { AdminGate } from "@/areas/console/AdminGate";
import { useAsync } from "@/areas/console/useAsync";
import { PinSetupForm } from "@/components/beamfall/PinSetupForm";
import { ErrorLine } from "@/components/beamfall/workbench";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import {
  fetchCurrentSession,
  fetchProfileEntryPins,
  setProfileEntryPin,
  setProfileSubtitleLanguages,
} from "@/lib/graphql";
import { useT } from "@/lib/i18n";
import { useSession } from "@/lib/session";

interface SettingsSaveState {
  saving: boolean;
  setSaving: (busy: boolean) => void;
}

// An adult's own entry PIN and subtitle languages (CORE-5036). The server saves
// the PIN only in an Admin Session, so its password prompt opens in place, once
// the person opens these settings. The languages need no password. Another
// Profile's PIN is set on the Profiles page of the server settings.
export function ProfileAdminSettings() {
  const t = useT();
  const [open, setOpen] = useState(false);
  const [saving, setSaving] = useState(false);
  return (
    <div className="space-y-4">
      <Button
        variant="outline"
        size="sm"
        data-setting="settings.profile.open"
        aria-expanded={open}
        disabled={saving}
        onClick={() => setOpen(!open)}
      >
        {t(open ? "consoleProfilesDone" : "manageProfileSettingsOpen")}
      </Button>
      {open && (
        <div className="space-y-6">
          <SubtitleSettings saving={saving} setSaving={setSaving} />
          <AdminGate
            copy={{
              title: "manageLockedTitle",
              lead: "profileAdminSettingsGate",
              submit: "manageUnlockSubmit",
            }}
          >
            <EntryPinSettings saving={saving} setSaving={setSaving} />
          </AdminGate>
        </div>
      )}
    </div>
  );
}

function SubtitleSettings({ saving, setSaving }: SettingsSaveState) {
  const t = useT();
  const { session } = useSession();
  const current = useAsync(fetchCurrentSession);
  return (
    <div className="space-y-2">
      {current.loading && <p className="text-sm text-muted-foreground">{t("loading")}</p>}
      {current.failed && (
        <>
          <ErrorLine message={t("manageProfileSubtitleLanguagesUnavailable")} />
          <Button variant="outline" size="sm" onClick={() => void current.refresh()}>
            {t("tryAgain")}
          </Button>
        </>
      )}
      {!current.failed && current.data && current.data.profileID === session?.profileID && (
        <SubtitleLanguagesForm
          key={current.data.profileID}
          profileID={current.data.profileID}
          languages={current.data.subtitleLanguages ?? []}
          saving={saving}
          setSaving={setSaving}
        />
      )}
    </div>
  );
}

function EntryPinSettings({ saving, setSaving }: SettingsSaveState) {
  const t = useT();
  const { session, refreshProfiles } = useSession();
  const { data, loading, failed, refresh } = useAsync(fetchProfileEntryPins);
  // The roster refresh can hide the form after its write succeeds.
  const [pinSaved, setPinSaved] = useState(false);
  const own = data?.find(
    (profile) =>
      profile.id === session?.profileID &&
      profile.kind === "adult" &&
      typeof profile.entryPinSet === "boolean",
  );

  return (
    <section
      className="space-y-3"
      aria-labelledby="profile-entry-pin-heading"
      data-setting="settings.profile.entryPin"
    >
      <h3 id="profile-entry-pin-heading" className="text-sm font-semibold">
        {t("manageProfileEntryPin")}
      </h3>
      <p className="text-sm text-muted-foreground">{t("manageProfileEntryPinHelp")}</p>
      {loading && !data && <p className="text-sm text-muted-foreground">{t("loading")}</p>}
      {failed && (
        <>
          <ErrorLine message={t("consoleProfilesUnavailable")} />
          <Button variant="outline" size="sm" onClick={() => void refresh()}>
            {t("tryAgain")}
          </Button>
        </>
      )}
      {!failed && own && (
        <EntryPinForm
          key={own.id}
          profileID={own.id}
          pinSet={own.entryPinSet === true}
          busy={saving}
          setBusy={setSaving}
          onSaving={() => setPinSaved(false)}
          onSaved={async () => {
            setPinSaved(true);
            await Promise.all([refresh(), refreshProfiles(own.id).catch(() => undefined)]);
          }}
        />
      )}
      {!loading && !failed && data && !own && (
        <p className="text-sm text-muted-foreground">{t("manageProfileEntryPinUnavailable")}</p>
      )}
      {pinSaved && <p role="status">{t("restrictionsPinSaved")}</p>}
    </section>
  );
}

function useFormScope() {
  const scope = useRef<AbortController | null>(null);
  useLayoutEffect(() => {
    const controller = new AbortController();
    scope.current = controller;
    return () => controller.abort();
  }, []);
  return scope;
}

function EntryPinForm({
  profileID,
  pinSet,
  busy,
  setBusy,
  onSaving,
  onSaved,
}: {
  profileID: string;
  pinSet: boolean;
  busy: boolean;
  setBusy: (busy: boolean) => void;
  onSaving: () => void;
  onSaved: () => Promise<void>;
}) {
  const t = useT();
  const scope = useFormScope();
  return (
    <PinSetupForm
      submitLabel={t(pinSet ? "restrictionsChangePin" : "restrictionsSetPin")}
      disabled={busy}
      onSave={async (pin) => {
        const signal = scope.current?.signal;
        if (!signal) throw new Error("the form has closed");
        setBusy(true);
        onSaving();
        try {
          await setProfileEntryPin(profileID, pin, signal, { adminUnlock: false });
          signal.throwIfAborted();
        } catch (err) {
          setBusy(false);
          throw err;
        }
      }}
      onSaved={async () => {
        try {
          await onSaved();
        } finally {
          setBusy(false);
        }
      }}
    />
  );
}

function SubtitleLanguagesForm({
  profileID,
  languages,
  saving,
  setSaving,
}: SettingsSaveState & {
  profileID: string;
  languages: string[];
}) {
  const t = useT();
  const { refreshSession } = useSession();
  const [saved, setSaved] = useState(languages.join(", "));
  const [draft, setDraft] = useState(saved);
  const [result, setResult] = useState<"saved" | "failed" | null>(null);
  const scope = useFormScope();
  const preferences = draft
    .split(",")
    .map((tag) => tag.trim())
    .filter(Boolean);
  const changed = preferences.join(", ") !== saved;

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const signal = scope.current?.signal;
    if (saving || !changed || !signal || signal.aborted) return;
    setSaving(true);
    setResult(null);
    try {
      const subtitleLanguages = await setProfileSubtitleLanguages(profileID, preferences, signal);
      if (signal.aborted) return;
      const next = subtitleLanguages.join(", ");
      setSaved(next);
      setDraft(next);
      setResult("saved");
      void refreshSession({ profileID, subtitleLanguages }).catch(() => {});
    } catch {
      if (!signal.aborted) setResult("failed");
    } finally {
      setSaving(false);
    }
  }

  return (
    <form onSubmit={submit} className="space-y-2" data-setting="settings.profile.subtitleLanguages">
      <Label htmlFor="profile-subtitle-languages">{t("manageProfileSubtitleLanguages")}</Label>
      <p id="profile-subtitle-languages-help" className="text-sm text-muted-foreground">
        {t("manageProfileSubtitleLanguagesHelp")}
      </p>
      <div className="flex flex-wrap items-center gap-3">
        <Input
          id="profile-subtitle-languages"
          aria-describedby="profile-subtitle-languages-help"
          className="w-full sm:max-w-sm"
          value={draft}
          disabled={saving}
          onChange={(event) => {
            setDraft(event.target.value);
            setResult(null);
          }}
        />
        <Button type="submit" size="sm" disabled={saving || !changed}>
          {t("save")}
        </Button>
      </div>
      {result === "saved" && <p role="status">{t("manageProfileSubtitleLanguagesSaved")}</p>}
      {result === "failed" && <ErrorLine message={t("manageProfileSubtitleLanguagesFailed")} />}
    </form>
  );
}
