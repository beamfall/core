import {
  Captions,
  Check,
  Eye,
  EyeOff,
  FilePenLine,
  Flag,
  Link2,
  ListPlus,
  MoreHorizontal,
  PencilLine,
  SlidersHorizontal,
  UserPlus,
} from "lucide-react";
import { useEffect, useRef, useState } from "react";
import { Link } from "react-router";
import { Menu } from "@/components/ui/astryx-primitives";
import { buttonVariants } from "@/components/ui/button";
import { useT } from "@/lib/i18n";
import { useSession } from "@/lib/session";
import { useItemHide } from "../actions";
import { mediaPath } from "../lib/mediaAddress";
import { useSubtitleSearchAvailable } from "../lib/subtitleSearch";
import { AddToPlaylistDialog } from "./AddToPlaylistDialog";
import { EditMediaDetailsDialog } from "./EditMediaDetailsDialog";
import { GuestLinkDialog } from "./GuestLinkDialog";
import { ReportItemProblemDialog } from "./ReportItemProblemDialog";
import { SubtitleSearchDialog } from "./SubtitleSearchDialog";

const COPIED_RESET_MS = 2000;

// The More menu on a Media detail page (CORE-2436): the actions that do not
// earn a button of their own beside Play. Built on the Base UI menu like the
// card menu, so arrow keys, Escape and focus return come from the primitive.
// Add to playlist opens the existing manager-gated dialog (CORE-1635); Hide
// takes the item out of this Profile's browsing (CORE-2836). Search online
// for subtitles shows only when the server has a provider enabled and this
// viewer may use it (CORE-1690); a download calls onSubtitleAdded. Edit
// details opens the metadata editor for the admin, the manager on the adult
// Profile that Manage also requires (CORE-2905). Report a problem files
// this Profile's problem report for the admins (CORE-4256). Share with a guest
// makes a password link for someone with no account (CORE-5112).
export function MediaDetailMoreMenu({
  mediaID,
  title,
  artwork,
  playable = false,
  onSubtitleAdded,
  onEdited,
}: {
  mediaID: string;
  title: string;
  artwork?: Partial<Record<string, string>>;
  /** Whether the server can play this Media, which a guest link needs. */
  playable?: boolean;
  onSubtitleAdded?: () => void;
  onEdited?: () => void;
}) {
  const t = useT();
  const { isManager, session } = useSession();
  const canEdit = isManager && session?.profile === "adult";
  const [editOpen, setEditOpen] = useState(false);
  const [copied, setCopied] = useState(false);
  const [addOpen, setAddOpen] = useState(false);
  const [subtitlesOpen, setSubtitlesOpen] = useState(false);
  const [reportOpen, setReportOpen] = useState(false);
  const [guestOpen, setGuestOpen] = useState(false);
  const [opened, setOpened] = useState(false);
  const hide = useItemHide({ mediaID }, title, { enabled: opened });
  const subtitleSearch = useSubtitleSearchAvailable(opened);
  const resetRef = useRef<ReturnType<typeof setTimeout> | null>(null);

  useEffect(() => {
    return () => {
      if (resetRef.current !== null) clearTimeout(resetRef.current);
    };
  }, []);

  function copyLink() {
    const clipboard = navigator.clipboard;
    if (!clipboard) return;
    const path = mediaPath("media", mediaID);
    const href = new URL(`${import.meta.env.BASE_URL}${path.slice(1)}`, window.location.origin)
      .href;
    void clipboard.writeText(href).then(
      () => {
        setCopied(true);
        if (resetRef.current !== null) clearTimeout(resetRef.current);
        resetRef.current = setTimeout(() => setCopied(false), COPIED_RESET_MS);
      },
      () => setCopied(false),
    );
  }

  return (
    <>
      {hide.failed && (
        <span role="status" className="bf-card-action-error">
          {t("itemActionFailed")}
        </span>
      )}
      <Menu.Root onOpenChange={(open) => open && setOpened(true)}>
        <Menu.Trigger
          className={`${buttonVariants({ variant: "ghost", size: "lg" })} bf-detail-secondary bf-detail-more`}
          aria-label={t("cardMoreActions", { title })}
        >
          <MoreHorizontal aria-hidden />
        </Menu.Trigger>
        <Menu.Portal>
          <Menu.Positioner side="bottom" align="end" sideOffset={6} className="bf-card-menu-layer">
            <Menu.Popup className="bf-card-menu" data-register="viewer">
              <Menu.Item className="bf-card-menu-item" onClick={() => setAddOpen(true)}>
                <ListPlus aria-hidden="true" size={15} />
                {t("addToPlaylist")}
              </Menu.Item>
              {subtitleSearch && (
                <Menu.Item className="bf-card-menu-item" onClick={() => setSubtitlesOpen(true)}>
                  <Captions aria-hidden="true" size={15} />
                  {t("subtitleSearchOnline")}
                </Menu.Item>
              )}
              <Menu.Item
                className="bf-card-menu-item"
                disabled={hide.pending || hide.hidden === null}
                onClick={() => void hide.toggle()}
              >
                {hide.hidden ? (
                  <Eye aria-hidden="true" size={15} />
                ) : (
                  <EyeOff aria-hidden="true" size={15} />
                )}
                {t(hide.hidden ? "itemUnhide" : "itemHide")}
              </Menu.Item>
              {canEdit && (
                <Menu.Item className="bf-card-menu-item" onClick={() => setEditOpen(true)}>
                  <PencilLine aria-hidden="true" size={15} />
                  {t("itemMetadataEditDetails")}
                </Menu.Item>
              )}
              {canEdit && (
                <Menu.Item
                  className="bf-card-menu-item"
                  render={<Link to={`/manage/items/${encodeURIComponent(mediaID)}`} />}
                >
                  <FilePenLine aria-hidden="true" size={15} />
                  {t("assignEditMetadata")}
                </Menu.Item>
              )}
              {canEdit && (
                <Menu.Item
                  className="bf-card-menu-item"
                  render={<Link to={`/manage/items/${encodeURIComponent(mediaID)}/markers`} />}
                >
                  <SlidersHorizontal aria-hidden="true" size={15} />
                  {t("markersEdit")}
                </Menu.Item>
              )}
              {canEdit && playable && (
                <Menu.Item className="bf-card-menu-item" onClick={() => setGuestOpen(true)}>
                  <UserPlus aria-hidden="true" size={15} />
                  {t("guestLinkMenu")}
                </Menu.Item>
              )}
              <Menu.Item className="bf-card-menu-item" onClick={() => setReportOpen(true)}>
                <Flag aria-hidden="true" size={15} />
                {t("itemReportMenu")}
              </Menu.Item>
              <Menu.Item className="bf-card-menu-item" closeOnClick={false} onClick={copyLink}>
                {copied ? (
                  <Check aria-hidden="true" size={15} />
                ) : (
                  <Link2 aria-hidden="true" size={15} />
                )}
                <span aria-live="polite">{copied ? t("cardLinkCopied") : t("cardCopyLink")}</span>
              </Menu.Item>
            </Menu.Popup>
          </Menu.Positioner>
        </Menu.Portal>
      </Menu.Root>
      {addOpen && (
        <AddToPlaylistDialog mediaID={mediaID} title={title} onClose={() => setAddOpen(false)} />
      )}
      {subtitlesOpen && (
        <SubtitleSearchDialog
          mediaID={mediaID}
          title={title}
          onClose={() => setSubtitlesOpen(false)}
          onDownloaded={onSubtitleAdded}
        />
      )}
      {reportOpen && (
        <ReportItemProblemDialog
          mediaID={mediaID}
          title={title}
          onClose={() => setReportOpen(false)}
        />
      )}
      {guestOpen && (
        <GuestLinkDialog target={{ mediaID }} title={title} onClose={() => setGuestOpen(false)} />
      )}
      {editOpen && (
        <EditMediaDetailsDialog
          mediaID={mediaID}
          title={title}
          artwork={artwork}
          onChanged={onEdited}
          onClose={() => setEditOpen(false)}
        />
      )}
    </>
  );
}
