import { type ReactNode, useCallback, useEffect, useRef, useState } from "react";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { useT } from "@/lib/i18n";
import { appHandoff, shareDestination, shareOrigin } from "@/lib/shareAddress";

const TOAST_MS = 2500;

// Legacy copy for non-secure origins (plain-HTTP LAN servers), where
// navigator.clipboard is undefined.
function execCopy(text: string): boolean {
  const area = document.createElement("textarea");
  area.value = text;
  area.setAttribute("readonly", "");
  area.style.cssText = "position:fixed;top:0;left:0;opacity:0;";
  document.body.appendChild(area);
  try {
    area.select();
    return document.execCommand("copy");
  } catch {
    return false;
  } finally {
    area.remove();
  }
}

export async function copyText(text: string): Promise<boolean> {
  try {
    if (navigator.clipboard?.writeText) {
      await navigator.clipboard.writeText(text);
      return true;
    }
  } catch {
    // fall through to the legacy path
  }
  return execCopy(text);
}

function sharePortalContainer() {
  if (typeof document === "undefined") return undefined;
  const stage = document.fullscreenElement;
  return stage instanceof HTMLElement ? stage : undefined;
}

/**
 * Shares a link without ever failing silently: native share sheet, then the
 * clipboard, then a manual-copy dialog. `node` must be rendered by the caller.
 */
export function useShareLink(title: string): { share: (href: string) => void; node: ReactNode } {
  const t = useT();
  const [copied, setCopied] = useState(false);
  const [manual, setManual] = useState<string | null>(null);
  const timer = useRef<number | undefined>(undefined);
  useEffect(() => () => window.clearTimeout(timer.current), []);

  const share = useCallback(
    (href: string) => {
      void (async () => {
        if (typeof navigator.share === "function") {
          try {
            await navigator.share({ title, url: href });
            return;
          } catch (error) {
            if (error instanceof DOMException && error.name === "AbortError") return;
          }
        }
        if (await copyText(href)) {
          setCopied(true);
          window.clearTimeout(timer.current);
          timer.current = window.setTimeout(() => setCopied(false), TOAST_MS);
        } else {
          setManual(href);
        }
      })();
    },
    [title],
  );

  const node = (
    <>
      {copied && (
        <div className="bf-remote-message" role="status">
          <p className="bf-remote-message-text">{t("shareLinkCopied")}</p>
        </div>
      )}
      <Dialog open={manual !== null} onOpenChange={(open) => !open && setManual(null)}>
        <DialogContent portalContainer={sharePortalContainer()}>
          <DialogHeader>
            <DialogTitle>{t("shareLinkTitle")}</DialogTitle>
            <DialogDescription>{t("shareLinkManual")}</DialogDescription>
          </DialogHeader>
          <Input
            readOnly
            value={manual ?? ""}
            aria-label={t("shareLinkTitle")}
            onFocus={(event) => event.currentTarget.select()}
            ref={(el) => el?.select()}
          />
          <DialogFooter>
            <Button type="button" onClick={() => setManual(null)}>
              {t("shareLinkClose")}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </>
  );
  return { share, node };
}

// Resolve on demand so the URL follows carrier changes. The second click
// gives the platform share sheet a fresh user gesture after discovery.
export function useRemoteShare(title: string) {
  const t = useT();
  const { share, node } = useShareLink(title);
  const [path, setPath] = useState("");
  const [origin, setOrigin] = useState<string | null>();
  useEffect(() => {
    if (!shareDestination(path)) return;
    const controller = new AbortController();
    const finish = (value: string | null) => {
      if (!controller.signal.aborted) setOrigin(value);
    };
    void shareOrigin(controller.signal).then(finish, () => finish(null));
    return () => controller.abort();
  }, [path]);
  const open = useCallback((destination: string) => {
    setOrigin(shareDestination(destination) ? undefined : null);
    setPath(destination);
  }, []);
  const handoff = origin && appHandoff(origin, path);
  return {
    open,
    node: (
      <>
        {node}
        <Dialog
          open={!!path}
          onOpenChange={(visible) => {
            if (!visible) setPath("");
          }}
        >
          <DialogContent portalContainer={sharePortalContainer()}>
            <DialogHeader>
              <DialogTitle>{t("share")}</DialogTitle>
              <DialogDescription>
                {origin === undefined
                  ? t("loading")
                  : origin
                    ? t("shareApprovedOnly")
                    : t("shareUnavailable")}
              </DialogDescription>
            </DialogHeader>
            {origin && (
              <Input
                readOnly
                aria-label={t("shareLinkTitle")}
                value={origin + "/web" + path}
                onFocus={(e) => e.currentTarget.select()}
              />
            )}
            <DialogFooter>
              {handoff && (
                <a className="self-center underline underline-offset-2" href={handoff}>
                  {t("shareOpenApp")}
                </a>
              )}
              {origin ? (
                <Button
                  onClick={() => {
                    setPath("");
                    share(origin + "/web" + path);
                  }}
                >
                  {t("share")}
                </Button>
              ) : (
                <Button onClick={() => setPath("")}>{t("shareLinkClose")}</Button>
              )}
            </DialogFooter>
          </DialogContent>
        </Dialog>
      </>
    ),
  };
}
