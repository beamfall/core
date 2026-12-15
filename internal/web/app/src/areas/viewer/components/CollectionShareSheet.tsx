import { useEffect, useId, useState } from "react";
import { InlineAlert } from "@/components/layout";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Switch } from "@/components/ui/switch";
import { fetchCollectionShares, fetchHouseholdProfiles, setCollectionShares } from "@/lib/graphql";
import { useT } from "@/lib/i18n";

type Profile = { id: string; name: string };

// The owner's share sheet for a private Collection (CORE-2988): pick the
// household Profiles that may view it and whether shared screens (Ambient
// displays, player Devices) may show it. Grantees only ever read; the owner
// alone edits. Save replaces the whole set, which applies on the next read.
export function CollectionShareSheet({
  collectionID,
  name,
  ownerProfileID,
  onClose,
}: {
  collectionID: string;
  name: string;
  ownerProfileID?: string;
  onClose: () => void;
}) {
  const t = useT();
  const ambientID = useId();
  const [profiles, setProfiles] = useState<Profile[] | null>(null);
  const [selected, setSelected] = useState<ReadonlySet<string>>(() => new Set());
  const [ambient, setAmbient] = useState(false);
  const [loadFailed, setLoadFailed] = useState(false);
  const [saving, setSaving] = useState(false);
  const [saveFailed, setSaveFailed] = useState(false);

  useEffect(() => {
    let live = true;
    Promise.all([fetchHouseholdProfiles(), fetchCollectionShares(collectionID)])
      .then(([household, shares]) => {
        if (!live) return;
        setProfiles(
          household
            .filter((profile) => profile.kind !== "player" && profile.id !== ownerProfileID)
            .map(({ id, name }) => ({ id, name })),
        );
        setSelected(new Set(shares.profileIDs));
        setAmbient(shares.ambient);
      })
      .catch(() => {
        if (live) setLoadFailed(true);
      });
    return () => {
      live = false;
    };
  }, [collectionID, ownerProfileID]);

  const toggle = (id: string, on: boolean) =>
    setSelected((current) => {
      const next = new Set(current);
      if (on) next.add(id);
      else next.delete(id);
      return next;
    });

  const save = async () => {
    setSaving(true);
    setSaveFailed(false);
    try {
      const known = new Set(profiles?.map((profile) => profile.id));
      await setCollectionShares({
        id: collectionID,
        profileIDs: [...selected].filter((id) => known.has(id)),
        ambient,
      });
      onClose();
    } catch {
      setSaveFailed(true);
    } finally {
      setSaving(false);
    }
  };

  return (
    <Dialog
      open
      onOpenChange={(next) => {
        if (!next) onClose();
      }}
    >
      <DialogContent data-register="viewer">
        <DialogHeader>
          <DialogTitle>{t("viewerCollectionShareTitle", { name })}</DialogTitle>
          <DialogDescription>{t("viewerCollectionShareLead")}</DialogDescription>
        </DialogHeader>
        {loadFailed ? (
          <InlineAlert tone="danger">{t("viewerCollectionShareLoadFailed")}</InlineAlert>
        ) : profiles === null ? (
          <p className="m-0 text-sm text-[var(--text-muted)]" role="status">
            {t("loading")}
          </p>
        ) : (
          <div className="flex flex-col gap-5">
            <fieldset className="flex flex-col gap-3">
              <legend className="mb-2 text-sm text-[var(--text-muted)]">
                {t("viewerCollectionShareProfiles")}
              </legend>
              {profiles.length === 0 ? (
                <p className="m-0 text-sm text-[var(--text-muted)]">
                  {t("viewerCollectionShareNoProfiles")}
                </p>
              ) : (
                profiles.map((profile) => (
                  <ProfileRow
                    key={profile.id}
                    profile={profile}
                    checked={selected.has(profile.id)}
                    disabled={saving}
                    onChange={(on) => toggle(profile.id, on)}
                  />
                ))
              )}
            </fieldset>
            <div className="flex items-start justify-between gap-4">
              <label htmlFor={ambientID} className="flex flex-col gap-1 text-sm">
                <span>{t("viewerCollectionShareAmbient")}</span>
                <span className="text-xs text-[var(--text-muted)]">
                  {t("viewerCollectionShareAmbientHint")}
                </span>
              </label>
              <Switch
                id={ambientID}
                checked={ambient}
                disabled={saving}
                onCheckedChange={(value) => setAmbient(value === true)}
              />
            </div>
          </div>
        )}
        {saveFailed && <InlineAlert tone="danger">{t("viewerCollectionShareFailed")}</InlineAlert>}
        <DialogFooter>
          <Button onClick={() => void save()} disabled={saving || profiles === null}>
            {t("viewerCollectionShareSave")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

function ProfileRow({
  profile,
  checked,
  disabled,
  onChange,
}: {
  profile: Profile;
  checked: boolean;
  disabled: boolean;
  onChange: (on: boolean) => void;
}) {
  const id = useId();
  return (
    <label htmlFor={id} className="flex items-center gap-3 text-sm">
      <Checkbox
        id={id}
        checked={checked}
        disabled={disabled}
        onCheckedChange={(value) => onChange(value === true)}
      />
      {profile.name}
    </label>
  );
}
