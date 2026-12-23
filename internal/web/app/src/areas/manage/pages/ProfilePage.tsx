import { useState } from "react";
import { PinEntryForm } from "@/components/beamfall/PinEntryForm";
import { EmptyLine, ErrorLine, ManageSection, StatusBadge } from "@/components/beamfall/workbench";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { useT } from "@/lib/i18n";
import { useSession } from "@/lib/session";
import { ProfileSettings } from "./ProfileSettings";

// Profile picker (ADR-0004, ported from index.html profile-view): switch the
// session's bound Profile. Managed Profiles carry a quiet hint (they have no
// reveal path — the hint explains its absence). The current binding is marked
// and never re-switched. Switching always relocks server-side; the session
// spine reloads everything on success.
export function ProfilePage({
  onSwitch,
  error,
  pinPromptTarget = "",
  pinPromptError = "",
}: {
  onSwitch: (id: string, pin?: string) => Promise<void>;
  error: string;
  /** A Profile whose PIN prompt reopens after a refused switch reloaded the session. */
  pinPromptTarget?: string;
  /** Why the last PIN for that Profile was refused; shown where the PIN is typed. */
  pinPromptError?: string;
}) {
  const t = useT();
  const { profiles, session, isManager } = useSession();
  const [pinProfileID, setPinProfileID] = useState(pinPromptTarget);
  const [busy, setBusy] = useState(false);
  const [savingSettings, setSavingSettings] = useState(false);

  const currentID = session?.profileID ?? "";
  const pinProfile = profiles.find((profile) => profile.id === pinProfileID);

  async function switchTo(id: string, pin?: string) {
    setPinProfileID("");
    setBusy(true);
    try {
      await onSwitch(id, pin);
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="space-y-5">
      <ManageSection>
        {profiles.length === 0 ? (
          <EmptyLine message={t("profileUnavailable")} />
        ) : (
          <ul className="space-y-1.5">
            {profiles.map((profile) => {
              const current = profile.id === currentID;
              return (
                <li key={profile.id}>
                  <Button
                    type="button"
                    variant={current ? "secondary" : "outline"}
                    size="sm"
                    className="w-full justify-start gap-2"
                    disabled={busy || savingSettings}
                    aria-current={current ? "true" : undefined}
                    onClick={() => {
                      if (current) return;
                      if (profile.kind === "adult" && profile.entryPinSet === true) {
                        setPinProfileID(profile.id);
                      } else {
                        void switchTo(profile.id);
                      }
                    }}
                  >
                    <span className="font-semibold">{profile.name}</span>
                    {profile.kind === "managed" && (
                      <StatusBadge state="restricted">{t("managed")}</StatusBadge>
                    )}
                    {current && <span className="ml-auto text-xs text-[var(--accent-fg)]">●</span>}
                  </Button>
                </li>
              );
            })}
          </ul>
        )}
        <ErrorLine message={error} />
      </ManageSection>
      {isManager && session?.profile === "adult" && (
        <ProfileSettings saving={savingSettings} setSaving={setSavingSettings} />
      )}
      {pinProfile && (
        <ProfileSwitchPin
          name={pinProfile.name}
          error={pinProfile.id === pinPromptTarget ? pinPromptError : ""}
          onClose={() => setPinProfileID("")}
          onSubmit={(pin) => void switchTo(pinProfile.id, pin)}
        />
      )}
    </div>
  );
}

function ProfileSwitchPin({
  name,
  error,
  onClose,
  onSubmit,
}: {
  name: string;
  error: string;
  onClose: () => void;
  onSubmit: (pin: string) => void;
}) {
  const t = useT();
  return (
    <Dialog open onOpenChange={(open) => !open && onClose()}>
      <DialogContent showCloseButton={false}>
        <DialogHeader>
          <DialogTitle>{t("whosWatchingPinTitle", { name })}</DialogTitle>
          <DialogDescription>{t("whosWatchingPinLead")}</DialogDescription>
        </DialogHeader>
        <PinEntryForm
          submitLabel={t("whosWatchingContinue")}
          error={error}
          onSubmitPin={onSubmit}
          onCancel={onClose}
        />
      </DialogContent>
    </Dialog>
  );
}
