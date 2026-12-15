import { type FormEvent, useId, useLayoutEffect, useRef, useState } from "react";
import { AdminGate } from "@/areas/console/AdminGate";
import { useAsync } from "@/areas/console/useAsync";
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
import { isValidEnrollmentPin } from "@/lib/pinPolicy";
import { useSession } from "@/lib/session";

interface SettingsSaveState {
  saving: boolean;
  setSaving: (busy: boolean) => void;
}

type EntryPinResult = "saved" | "failed" | "mismatch" | null;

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
  const [pinResult, setPinResult] = useState<EntryPinResult>(null);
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
                  setPinResult(null);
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
                setResult={setPinResult}
                onSaved={async () => {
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
        {pinResult === "saved" && <p role="status">{t("restrictionsPinSaved")}</p>}
        {pinResult === "failed" && <ErrorLine message={t("restrictionsPinNotSaved")} />}
        {pinResult === "mismatch" && <ErrorLine message={t("restrictionsPinMismatch")} />}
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
  setResult,
  onSaved,
}: {
  profileID: string;
  pinSet: boolean;
  busy: boolean;
  setBusy: (busy: boolean) => void;
  setResult: (result: EntryPinResult) => void;
  onSaved: () => Promise<void>;
}) {
  const t = useT();
  const id = useId();
  const [pin, setPin] = useState("");
  const [confirmation, setConfirmation] = useState("");
  const scope = useFormScope();
  const value = pin.trim();
  const confirmedValue = confirmation.trim();
  const validPin = isValidEnrollmentPin(value);
  const validConfirmation = isValidEnrollmentPin(confirmedValue);
  const invalidPin = value !== "" && !validPin;
  const invalidConfirmation = confirmedValue !== "" && !validConfirmation;
  const helpID = `${id}-policy-help`;

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const signal = scope.current?.signal;
    if (busy || !validPin || !validConfirmation || !signal || signal.aborted) return;
    if (value !== confirmedValue) {
      setResult("mismatch");
      return;
    }
    setPin("");
    setConfirmation("");
    setResult(null);
    setBusy(true);
    try {
      await setProfileEntryPin(profileID, value, signal, { adminUnlock: false });
      if (signal.aborted) return;
      setResult("saved");
      await onSaved();
    } catch {
      if (!signal.aborted) setResult("failed");
    } finally {
      setBusy(false);
    }
  }

  return (
    <form onSubmit={submit} className="space-y-2">
      <fieldset disabled={busy} className="flex flex-wrap items-end gap-3">
        <div className="w-full space-y-1 sm:w-auto">
          <Label htmlFor={`${id}-pin`}>{t("restrictionsNewPin")}</Label>
          <Input
            id={`${id}-pin`}
            type="password"
            autoComplete="new-password"
            value={pin}
            onChange={(event) => setPin(event.target.value)}
            aria-describedby={helpID}
            aria-invalid={invalidPin || undefined}
            required
            className="w-full sm:w-40"
          />
        </div>
        <div className="w-full space-y-1 sm:w-auto">
          <Label htmlFor={`${id}-confirm`}>{t("restrictionsConfirmPin")}</Label>
          <Input
            id={`${id}-confirm`}
            type="password"
            autoComplete="new-password"
            value={confirmation}
            onChange={(event) => setConfirmation(event.target.value)}
            aria-describedby={helpID}
            aria-invalid={invalidConfirmation || undefined}
            required
            className="w-full sm:w-40"
          />
        </div>
        <Button type="submit" size="sm" disabled={!validPin || !validConfirmation}>
          {t(pinSet ? "restrictionsChangePin" : "restrictionsSetPin")}
        </Button>
      </fieldset>
      <p
        id={helpID}
        className={`m-0 text-sm ${invalidPin || invalidConfirmation ? "text-destructive" : "text-muted-foreground"}`}
      >
        {t("pinSetupPolicyHelp")}
      </p>
    </form>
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
