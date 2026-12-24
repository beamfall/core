import { useCallback, useEffect, useRef, useState } from "react";
import { useLocation } from "react-router";
import { AssignDialog } from "@/components/assign/AssignDialog";
import { AudiobookTools } from "@/components/assign/AudiobookTools";
import { formatOrdinal, ordinalLabels } from "@/components/assign/assignOrdinals";
import { MediaMetadataEditor } from "@/components/beamfall/MediaMetadataEditor";
import { EmptyLine, ErrorLine, ManageSection } from "@/components/beamfall/workbench";
import { Button } from "@/components/ui/button";
import { getIdentityEpochSignal } from "@/lib/api";
import { clearMediaOrdinal } from "@/lib/graphql";
import type { MediaMetadataInfo } from "@/lib/graphql/types";
import { useI18n } from "@/lib/i18n";
import { useSession } from "@/lib/session";
import { useUnsavedGroup } from "@/lib/unsavedEdits";
import { clearViewerCache } from "@/lib/viewerCache";
import type { ItemPanelProps } from "./types";

const FORMS = ["metadata", "audiobook"] as const;

// Details tab (CORE-1715): wraps the shared MediaMetadataEditor with the
// adult-manager AssignDialog and the operator ordinal readout/clear.
export function DetailsPanel({ mediaID, onDirtyChange, onWritten, refresh }: ItemPanelProps) {
  const { t } = useI18n();
  const report = useUnsavedGroup(FORMS, onDirtyChange);
  const { hash } = useLocation();
  const { session, isManager } = useSession();
  const [info, setInfo] = useState<MediaMetadataInfo | null>(null);
  const [assignmentRevision, setAssignmentRevision] = useState(0);
  const [ordinalStatus, setOrdinalStatus] = useState("");
  const [ordinalError, setOrdinalError] = useState("");
  const [ordinalBusy, setOrdinalBusy] = useState(false);
  const activeMediaID = useRef("");

  useEffect(() => {
    activeMediaID.current = mediaID;
    setInfo(null);
    setOrdinalStatus("");
    setOrdinalError("");
    return () => {
      activeMediaID.current = "";
    };
  }, [mediaID]);

  const canAssign = isManager && session?.profile === "adult" && info?.mediaID === mediaID;

  const onInfoLoaded = useCallback((next: MediaMetadataInfo | null) => {
    setInfo((current) => {
      if (!activeMediaID.current) return null;
      if (next && next.mediaID !== activeMediaID.current) return current;
      return next;
    });
  }, []);

  const onClearOrdinal = async () => {
    if (!canAssign || ordinalBusy) return;
    const epoch = getIdentityEpochSignal();
    const sameIdentity = () => !epoch?.aborted && epoch === getIdentityEpochSignal();
    setOrdinalStatus("");
    setOrdinalError("");
    setOrdinalBusy(true);
    try {
      await clearMediaOrdinal(mediaID);
      if (!sameIdentity()) return;
      clearViewerCache();
      if (activeMediaID.current !== mediaID) return;
      setInfo((current) =>
        current?.mediaID === mediaID ? { ...current, operatorOrdinal: null } : current,
      );
      setOrdinalStatus(t("assignOrdinalCleared"));
    } catch {
      if (sameIdentity() && activeMediaID.current === mediaID) {
        setOrdinalError(t("assignClearOrdinalFailed"));
      }
    } finally {
      setOrdinalBusy(false);
    }
  };

  return (
    <div className="space-y-4">
      <ManageSection>
        {!mediaID ? (
          <EmptyLine message={t("itemMetadataEmpty")} />
        ) : (
          <MediaMetadataEditor
            key={`${mediaID}:${assignmentRevision}`}
            mediaID={mediaID}
            focusArtwork={hash === "#item-metadata-artwork"}
            lockArtworkOnPin
            onInfoLoaded={onInfoLoaded}
            onChanged={onWritten}
            onLocksChanged={onWritten}
            onDirtyChange={report.metadata}
            refresh={refresh}
            detailsActions={
              canAssign && info ? (
                <AssignDialog
                  key={mediaID}
                  selection={[{ mediaID, title: info.title, year: info.year }]}
                  onChanged={() => {
                    setAssignmentRevision((r) => r + 1);
                    onWritten?.();
                  }}
                />
              ) : undefined
            }
          />
        )}
      </ManageSection>

      {canAssign && info && (
        <ManageSection title={t("assignOrdinal")}>
          <section className="space-y-3" aria-labelledby="item-metadata-ordinal">
            <h3 id="item-metadata-ordinal" className="sr-only">
              {t("assignOrdinal")}
            </h3>
            {info.operatorOrdinal ? (
              <>
                <p>{formatOrdinal(info.operatorOrdinal, ordinalLabels([], t))}</p>
                <Button
                  type="button"
                  variant="outline"
                  disabled={ordinalBusy}
                  onClick={() => void onClearOrdinal()}
                >
                  {t("assignClearOrdinal")}
                </Button>
              </>
            ) : (
              <EmptyLine message={t("assignNoOperatorOrdinal")} />
            )}
            {ordinalStatus && (
              <p role="status" className="text-sm">
                {ordinalStatus}
              </p>
            )}
            <ErrorLine message={ordinalError} />
          </section>
        </ManageSection>
      )}

      {canAssign && info && (
        <AudiobookTools
          key={`${mediaID}:${assignmentRevision}`}
          mediaID={mediaID}
          onWritten={onWritten}
          onDirtyChange={report.audiobook}
        />
      )}
    </div>
  );
}
