import { type FormEvent, useLayoutEffect, useRef, useState } from "react";
import { AdminGate } from "@/areas/console/AdminGate";
import { useAsync } from "@/areas/console/useAsync";
import { PinSetupForm } from "@/components/beamfall/PinSetupForm";
import { ErrorLine, ManageSection } from "@/components/beamfall/workbench";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { NativeSelect } from "@/components/ui/select";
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

export function ProfileSettings({ saving, setSaving }: SettingsSaveState) {
  const t = useT();
  const [open, setOpen] = useState(false);
  return (
    <ManageSection
      title={t("manageProfileSettings")}
      actions={
        <Button
          variant="outline"
          size="sm"
          aria-expanded={open}
          data-setting="manage.profile.openSettings"
          disabled={saving}
          onClick={() => setOpen(!open)}
        >
          {t(open ? "consoleProfilesDone" : "manageProfileSettingsOpen")}
        </Button>
      }
    >
      {open && (
        <AdminGate
          copy={{
            title: "manageLockedTitle",
            lead: "manageLockedLead",
            submit: "manageUnlockSubmit",
          }}
        >
          <SettingsForms saving={saving} setSaving={setSaving} />
        </AdminGate>
      )}
    </ManageSection>
  );
}

function SettingsForms({ saving, setSaving }: SettingsSaveState) {
  const t = useT();
  const { session, refreshProfiles } = useSession();
  const { data, loading, failed, refresh } = useAsync(fetchProfileEntryPins);
  const current = useAsync(fetchCurrentSession);
  const adults = data?.filter(
    (profile) => profile.kind === "adult" && typeof profile.entryPinSet === "boolean",
  );
  const [selectedID, setSelectedID] = useState("");
  // The roster refresh can hide the form after its write succeeds.
  const [pinSaved, setPinSaved] = useState(false);
  const selected = adults?.find((profile) => profile.id === (selectedID || session?.profileID));

  return (
    <div className="space-y-6">
      <section className="space-y-3" aria-labelledby="profile-entry-pin-heading">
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
        {!failed && adults && adults.length > 0 && (
          <>
            <div className="space-y-1">
              <Label htmlFor="entry-pin-profile">{t("profile")}</Label>
              <NativeSelect
                id="entry-pin-profile"
                data-setting="manage.profile.entryPin"
                size="default"
                className="block max-w-full"
                value={selected?.id ?? ""}
                disabled={saving}
                onChange={(event) => {
                  setSelectedID(event.target.value);
                  setPinSaved(false);
                }}
              >
                {!selected && (
                  <option value="" disabled>
                    {t("manageProfileChoose")}
                  </option>
                )}
                {adults.map((profile) => (
                  <option key={profile.id} value={profile.id}>
                    {profile.name}
                  </option>
                ))}
              </NativeSelect>
            </div>
            {selected && (
              <EntryPinForm
                key={selected.id}
                profileID={selected.id}
                pinSet={selected.entryPinSet === true}
                busy={saving}
                setBusy={setSaving}
                onSaved={async () => {
                  setPinSaved(true);
                  await Promise.all([
                    refresh(),
                    refreshProfiles(selected.id).catch(() => undefined),
                  ]);
                }}
              />
            )}
          </>
        )}
        {!loading && !failed && adults?.length === 0 && (
          <p className="text-sm text-muted-foreground">{t("manageProfileEntryPinUnavailable")}</p>
        )}
        {pinSaved && <p role="status">{t("restrictionsPinSaved")}</p>}
      </section>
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
  onSaved,
}: {
  profileID: string;
  pinSet: boolean;
  busy: boolean;
  setBusy: (busy: boolean) => void;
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
    <form onSubmit={submit} className="space-y-2" data-setting="manage.profile.subtitleLanguages">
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
