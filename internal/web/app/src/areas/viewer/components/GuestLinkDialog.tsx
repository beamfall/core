import { type FormEvent, useEffect, useId, useRef, useState } from "react";
import { InlineAlert } from "@/components/layout";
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
import { Label } from "@/components/ui/label";
import { NativeSelect } from "@/components/ui/select";
import { ApiError } from "@/lib/api";
import { verifyAdminSession } from "@/lib/graphql";
import {
  checkGuestPassword,
  createGuestLink,
  GUEST_PASSWORD_MAX,
  type GuestLinkReach,
  type GuestLinkTarget,
  generateGuestPassword,
  guestLinkAddress,
} from "@/lib/guestLinks";
import { useT } from "@/lib/i18n";
import type { StringKey } from "@/strings";
import { copyText } from "../player/useShareLink";

const EXPIRY_CHOICES: { hours: number; label: StringKey }[] = [
  { hours: 24, label: "guestLinkExpiry24h" },
  { hours: 48, label: "guestLinkExpiry48h" },
  { hours: 24 * 7, label: "guestLinkExpiry7d" },
  { hours: 24 * 30, label: "guestLinkExpiry30d" },
];
const DEFAULT_HOURS = 48;
const VIEWER_CHOICES = [1, 2, 3, 4, 5];

type Step = "form" | "unlock" | "done";

// Makes a guest link (CORE-5112): one item, behind a password, for someone with
// no account. The ordinary Share action only copies an address and grants
// nothing. The server wants a current Admin Session, so a refused request asks
// for the admin password here and then goes through again.
export function GuestLinkDialog({
  target,
  title,
  onClose,
}: {
  target: GuestLinkTarget;
  title: string;
  onClose: () => void;
}) {
  const t = useT();
  const id = useId();
  const [step, setStep] = useState<Step>("form");
  const [password, setPassword] = useState(generateGuestPassword);
  const [hours, setHours] = useState(DEFAULT_HOURS);
  const [viewers, setViewers] = useState(1);
  const [adminPassword, setAdminPassword] = useState("");
  const [address, setAddress] = useState<{ href: string; reach: GuestLinkReach }>({
    href: "",
    reach: "anywhere",
  });
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<StringKey | null>(null);
  const closing = useRef(new AbortController());

  useEffect(() => {
    const controller = new AbortController();
    closing.current = controller;
    return () => controller.abort();
  }, []);

  async function create() {
    try {
      const { path } = await createGuestLink({
        ...target,
        password,
        expiresInHours: hours,
        maxViewers: viewers,
      });
      setAddress(await guestLinkAddress(path, closing.current.signal));
      setStep("done");
    } catch (failure) {
      const status = failure instanceof ApiError ? failure.status : 0;
      if (status === 403 && step === "form") {
        setStep("unlock");
        return;
      }
      setStep("form");
      setError(createError(failure));
    }
  }

  async function submit(event: FormEvent) {
    event.preventDefault();
    // The dialog is a portal: keep its submit from a form around the opener.
    event.stopPropagation();
    if (busy) return;
    setBusy(true);
    setError(null);
    try {
      if (step === "unlock") {
        const active = await verifyAdminSession(adminPassword).then(
          (session) => session.active,
          () => false,
        );
        setAdminPassword("");
        if (!active) {
          setError("adminUnlockRejected");
          return;
        }
      }
      await create();
    } finally {
      setBusy(false);
    }
  }

  const passwordCheck = checkGuestPassword(password);
  const valid = step === "unlock" ? adminPassword !== "" : passwordCheck === "ok";

  return (
    <Dialog open onOpenChange={(open) => !open && !busy && onClose()}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>{t("guestLinkDialogTitle", { title })}</DialogTitle>
          <DialogDescription>
            {t(
              step === "form"
                ? "guestLinkDialogLead"
                : step === "unlock"
                  ? "guestLinkUnlockLead"
                  : "guestLinkOnce",
            )}
          </DialogDescription>
        </DialogHeader>
        {step === "done" ? (
          <>
            <div className="flex flex-col gap-4">
              <CopyRow
                id={`${id}-link`}
                label={t("guestLinkAddress")}
                value={address.href}
                copyLabel={t("guestLinkCopyLink")}
              />
              <CopyRow
                id={`${id}-password`}
                label={t("guestLinkPassword")}
                value={password}
                copyLabel={t("guestLinkCopyPassword")}
              />
              <p className="m-0 text-sm text-muted-foreground">{t("guestLinkSeparate")}</p>
              {address.reach !== "anywhere" && (
                <InlineAlert tone="warning">
                  {t(address.reach === "home" ? "guestLinkHomeOnly" : "guestLinkThisComputerOnly")}
                </InlineAlert>
              )}
            </div>
            <DialogFooter>
              <Button onClick={onClose}>{t("dialogClose")}</Button>
            </DialogFooter>
          </>
        ) : (
          <form className="flex flex-col gap-4" onSubmit={(event) => void submit(event)} noValidate>
            {step === "unlock" ? (
              <div className="flex flex-col gap-1">
                <Label htmlFor={`${id}-admin`}>{t("adminPasswordLabel")}</Label>
                <Input
                  id={`${id}-admin`}
                  type="password"
                  autoComplete="current-password"
                  value={adminPassword}
                  disabled={busy}
                  autoFocus
                  onChange={(event) => setAdminPassword(event.target.value)}
                />
              </div>
            ) : (
              <>
                <div className="flex flex-col gap-1">
                  <Label htmlFor={`${id}-password`}>{t("guestLinkPassword")}</Label>
                  <Input
                    id={`${id}-password`}
                    className="font-mono"
                    autoComplete="off"
                    autoCapitalize="none"
                    spellCheck={false}
                    maxLength={GUEST_PASSWORD_MAX}
                    value={password}
                    disabled={busy}
                    aria-describedby={`${id}-hint`}
                    aria-invalid={!valid}
                    onChange={(event) => setPassword(event.target.value)}
                  />
                  <p id={`${id}-hint`} className="m-0 text-sm text-muted-foreground">
                    {t(
                      passwordCheck === "long"
                        ? "guestLinkPasswordTooLong"
                        : "guestLinkPasswordHint",
                    )}
                  </p>
                </div>
                <div className="flex flex-col gap-1">
                  <Label htmlFor={`${id}-expiry`}>{t("guestLinkExpiry")}</Label>
                  <NativeSelect
                    size="default"
                    className="w-full"
                    id={`${id}-expiry`}
                    value={String(hours)}
                    disabled={busy}
                    onValueChange={(value) => setHours(Number(value))}
                  >
                    {EXPIRY_CHOICES.map((choice) => (
                      <option key={choice.hours} value={choice.hours}>
                        {t(choice.label)}
                      </option>
                    ))}
                  </NativeSelect>
                </div>
                <div className="flex flex-col gap-1">
                  <Label htmlFor={`${id}-viewers`}>{t("guestLinkViewers")}</Label>
                  <NativeSelect
                    size="default"
                    className="w-full"
                    id={`${id}-viewers`}
                    value={String(viewers)}
                    disabled={busy}
                    onValueChange={(value) => setViewers(Number(value))}
                  >
                    {VIEWER_CHOICES.map((count) => (
                      <option key={count} value={count}>
                        {count}
                      </option>
                    ))}
                  </NativeSelect>
                </div>
              </>
            )}
            {error && <InlineAlert tone="danger">{t(error)}</InlineAlert>}
            <DialogFooter>
              <Button type="button" variant="outline" disabled={busy} onClick={onClose}>
                {t("cancel")}
              </Button>
              <Button type="submit" disabled={busy || !valid}>
                {t(busy ? "guestLinkCreating" : "guestLinkCreate")}
              </Button>
            </DialogFooter>
          </form>
        )}
      </DialogContent>
    </Dialog>
  );
}

// A 400 says in English why the item was refused; the known reasons have words of their own.
function createError(failure: unknown): StringKey {
  if (!(failure instanceof ApiError)) return "guestLinkCreateFailed";
  if (failure.status !== 400 && failure.status !== 404) return "guestLinkCreateFailed";
  const payload = failure.payload as { error?: unknown } | null | undefined;
  const reason = typeof payload?.error === "string" ? payload.error : "";
  if (/encrypted/i.test(reason)) return "guestLinkCreateEncrypted";
  if (/too many/i.test(reason)) return "guestLinkCreateTooMany";
  return "guestLinkCreateRefused";
}

function CopyRow({
  id,
  label,
  value,
  copyLabel,
}: {
  id: string;
  label: string;
  value: string;
  copyLabel: string;
}) {
  const t = useT();
  const [result, setResult] = useState<"copied" | "failed" | null>(null);
  return (
    <div className="flex flex-col gap-1">
      <Label htmlFor={id}>{label}</Label>
      <div className="flex gap-2">
        <Input
          id={id}
          readOnly
          className="font-mono"
          value={value}
          onFocus={(event) => event.currentTarget.select()}
        />
        <Button
          type="button"
          variant="outline"
          className="shrink-0"
          onClick={() => void copyText(value).then((ok) => setResult(ok ? "copied" : "failed"))}
        >
          {copyLabel}
        </Button>
      </div>
      <p role="status" className="m-0 text-sm text-muted-foreground empty:hidden">
        {result && t(result === "copied" ? "guestLinkCopied" : "guestLinkCopyFailed")}
      </p>
    </div>
  );
}
