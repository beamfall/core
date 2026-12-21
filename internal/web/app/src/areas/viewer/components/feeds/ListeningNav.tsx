import {
  Compass,
  Ellipsis,
  History,
  Keyboard,
  LayoutGrid,
  ListMusic,
  Radio,
  Rss,
  Timer,
} from "lucide-react";
import { useEffect, useRef, useState } from "react";
import { Link, useLocation, useNavigate } from "react-router";
import { Menu } from "@/components/ui/astryx-primitives";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogTitle } from "@/components/ui/dialog";
import { useT } from "@/lib/i18n";
import { nodePath } from "@/lib/nodePath";
import type { StringKey } from "@/strings";

export const listeningViews = [
  { id: "discover", key: "2", label: "listenDiscover", icon: Compass },
  { id: "new", key: "3", label: "listenReleases", icon: Radio },
  { id: "progress", key: "4", label: "episodeStarted", icon: Timer },
  { id: "queue", key: "u", label: "listenQueue", icon: ListMusic },
  { id: "history", key: "h", label: "historyTitle", icon: History },
] as const;
export type ListeningView = (typeof listeningViews)[number]["id"];

export function listeningView(search: string) {
  const id = new URLSearchParams(search).get("listen");
  return listeningViews.find((view) => view.id === id);
}

export function ListeningNav({
  nodeID,
  libraryID,
  extra = [],
}: {
  nodeID: string;
  libraryID: string;
  extra?: { path: string; label: StringKey }[];
}) {
  const t = useT();
  const navigate = useNavigate();
  const { pathname, search } = useLocation();
  const base = nodePath(nodeID, "/feeds", libraryID);
  const library = nodePath(nodeID, "/all", libraryID);
  const current = pathname === base ? listeningView(search)?.id : undefined;
  const selectedExtra = extra.find((item) => nodePath(nodeID, item.path, libraryID) === pathname);
  const linkClass =
    "inline-flex min-h-10 items-center gap-2 rounded-lg px-2.5 text-sm font-medium text-[var(--text-secondary)] hover:bg-[var(--bg-raised)] aria-[current=page]:bg-[var(--bg-raised)] aria-[current=page]:text-[var(--accent-text)]";
  const rail = useRef<HTMLElement>(null);
  useEffect(() => {
    const nav = rail.current;
    const active = nav?.querySelector<HTMLElement>('[aria-current="page"]');
    if (!active || !nav) return;
    const bounds = nav.getBoundingClientRect();
    const link = active.getBoundingClientRect();
    if (link.left < bounds.left) nav.scrollLeft += link.left - bounds.left;
    if (link.right > bounds.right) nav.scrollLeft += link.right - bounds.right;
  }, [pathname, search]);
  const [help, setHelp] = useState(false);
  useEffect(() => {
    function onKey(event: KeyboardEvent) {
      if (
        event.defaultPrevented ||
        event.repeat ||
        event.isComposing ||
        event.metaKey ||
        event.ctrlKey ||
        event.altKey ||
        help
      )
        return;
      if (
        event.target instanceof Element &&
        event.target.closest(
          'input,select,textarea,[contenteditable]:not([contenteditable="false"]),[role="textbox"],[role="combobox"],[role="slider"],[role="menu"],[role="listbox"],[role="dialog"],[role="alertdialog"],video,audio',
        )
      )
        return;
      if (document.querySelector('dialog[open], [aria-modal="true"], [role="menu"]:not([hidden])'))
        return;
      const key = event.key.toLowerCase();
      const view = listeningViews.find((item) => item.key === key);
      if (!view && key !== "1" && key !== "?") return;
      event.preventDefault();
      if (key === "?") setHelp(true);
      else navigate(view ? base + "?listen=" + view.id : library);
    }
    window.addEventListener("keydown", onKey, true);
    return () => window.removeEventListener("keydown", onKey, true);
  }, [navigate, base, library, help]);
  return (
    <nav
      ref={rail}
      data-listening-nav=""
      aria-label={t("listenNav")}
      className="flex min-w-0 max-w-full items-center gap-1 overflow-x-auto whitespace-nowrap border-b border-[var(--border-hairline)] pb-2 [scrollbar-width:thin] [&>*]:shrink-0"
    >
      <Link
        className={linkClass}
        to={library}
        aria-keyshortcuts="1"
        aria-current={pathname === library ? "page" : undefined}
      >
        <LayoutGrid aria-hidden className="size-4" />
        {t("libraryPivotLibrary")}
      </Link>
      <Link
        className={linkClass}
        to={base}
        aria-current={pathname === base && !current ? "page" : undefined}
      >
        <Rss aria-hidden className="size-4" />
        {t("feedsPivot")}
      </Link>
      {listeningViews.map(({ id, key, label, icon: Icon }) => (
        <Link
          key={id}
          to={base + "?listen=" + id}
          aria-current={current === id ? "page" : undefined}
          aria-keyshortcuts={key}
          className={linkClass}
        >
          <Icon aria-hidden className="size-4" />
          {t(label)}
        </Link>
      ))}
      {extra.length > 0 && (
        <Menu.Root>
          <Menu.Trigger className={linkClass} aria-label={t("libraryPivotsLabel")}>
            <Ellipsis aria-hidden className="size-4" />
            {selectedExtra && t(selectedExtra.label)}
          </Menu.Trigger>
          <Menu.Portal>
            <Menu.Positioner
              side="bottom"
              align="end"
              sideOffset={6}
              className="bf-card-menu-layer"
            >
              <Menu.Popup className="bf-card-menu" data-register="viewer">
                {extra.map((pivot) => (
                  <Menu.LinkItem
                    key={pivot.path}
                    className="bf-card-menu-item"
                    render={<Link to={nodePath(nodeID, pivot.path, libraryID)} />}
                  >
                    {t(pivot.label)}
                  </Menu.LinkItem>
                ))}
              </Menu.Popup>
            </Menu.Positioner>
          </Menu.Portal>
        </Menu.Root>
      )}
      <Button
        size="sm"
        variant="ghost"
        className="ms-auto"
        aria-label={t("keyboardShortcuts")}
        title={t("keyboardShortcuts")}
        onClick={() => setHelp(true)}
      >
        <Keyboard aria-hidden />
      </Button>
      <Dialog open={help} onOpenChange={setHelp}>
        <DialogContent>
          <DialogTitle>{t("keyboardShortcuts")}</DialogTitle>
          <dl className="divide-y divide-[var(--border-hairline)]">
            {[
              { key: "1", label: "libraryPivotLibrary" } as const,
              ...listeningViews,
              { key: "?", label: "shortcutHelp" } as const,
            ].map(({ key, label }) => (
              <div key={key} className="flex items-center justify-between py-2">
                <dt>{t(label)}</dt>
                <dd>
                  <kbd className="rounded-md border border-[var(--border-hairline)] px-2 py-1 font-mono">
                    {key.toUpperCase()}
                  </kbd>
                </dd>
              </div>
            ))}
            <div className="flex justify-between py-2">
              <dt>{t("shortcutPlayPause")}</dt>
              <dd>{t("keySpace")} / K</dd>
            </div>
            <div className="flex justify-between py-2">
              <dt>{t("shortcutJump")}</dt>
              <dd>J / L</dd>
            </div>
            <div className="flex justify-between py-2">
              <dt>{t("shortcutMute")}</dt>
              <dd>M</dd>
            </div>
          </dl>
        </DialogContent>
      </Dialog>
    </nav>
  );
}
