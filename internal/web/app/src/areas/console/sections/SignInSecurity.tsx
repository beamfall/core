import { type FormEvent, useEffect, useId, useRef, useState } from "react";
import { HelpTip } from "@/components/beamfall/workbench";
import {
  AlertDialog,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import {
  ApiError,
  fetchOIDCStatus,
  fetchSetupStatus,
  linkOIDCSubject,
  type OIDCStatus,
  type SignInSecurityMode,
  unlinkOIDCSubject,
} from "@/lib/api";
import { fetchProfilesAdmin, setSignInSecurityMode } from "@/lib/graphql";
import type { ProfileAdminInfo } from "@/lib/graphql/types";
import { useT } from "@/lib/i18n";
import type { StringKey } from "@/strings";
import { Section } from "../Section";

// Sign-in security (CORE-1110, ADR-0007): switch between Home (the owner may
// sign a browser in with the admin password) and Strict (only paired devices
// sign in; recovery is `beamfall pairing-code` on the host). The server needs
// a MANAGER device and the admin password re-entered in the same request; a
// wrong password is throttled like every other admin re-auth. The password is
// a CREDENTIAL: never logged, never echoed, cleared after every attempt.

const MODES: { mode: SignInSecurityMode; label: StringKey; detail: StringKey }[] = [
  { mode: "home", label: "setupSecurityHome", detail: "setupSecurityHomeDetail" },
  { mode: "strict", label: "setupSecurityStrict", detail: "setupSecurityStrictDetail" },
];

function refusalMessage(err: unknown): StringKey {
  if (!(err instanceof ApiError)) return "couldNotReachServer";
  switch (err.status) {
    case 401:
      return "adminUnlockRejected";
    case 403:
      return "signinSecurityNotManager";
    case 429:
      return "tooManyAttempts";
    default:
      return "signinSecurityFailed";
  }
}

function oidcLinkErrorKey(err: unknown): StringKey {
  if (!(err instanceof ApiError)) return "couldNotReachServer";
  switch (err.status) {
    case 403:
      return "oidcAdminRequired";
    case 404:
      return "oidcProfileNotFound";
    case 409:
      return "oidcSubjectConflict";
    default:
      return "oidcLinkFailed";
  }
}

export function SignInSecurity() {
  const t = useT();
  const passwordID = useId();
  const errorID = useId();
  const hintID = useId();
  const oidcProfileID = useId();
  const oidcSubjectID = useId();
  const oidcIssuerID = useId();
  const errorRef = useRef<HTMLParagraphElement>(null);
  // Set when the strict confirmation hands off to apply(): the dialog's own
  // focus restore would otherwise race the alert's focus and win.
  const confirmedRef = useRef(false);
  const [current, setCurrent] = useState<SignInSecurityMode | null>(null);
  const [selected, setSelected] = useState<SignInSecurityMode>("home");
  const [password, setPassword] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<StringKey | null>(null);
  // Bumped per refusal so the alert takes focus once it is committed; a
  // requestAnimationFrame can fire before React has rendered the alert.
  const [refusals, setRefusals] = useState(0);
  const [saved, setSaved] = useState(false);
  // A failed probe leaves the mode unknown: show the error with a retry and
  // keep the switch and Save disabled rather than guessing Home. Bumping
  // loadAttempt re-runs the probe.
  const [loadFailed, setLoadFailed] = useState(false);
  const [loadAttempt, setLoadAttempt] = useState(0);
  // Home to Strict removes password sign-in, so a locked-out owner's only way
  // back is a pairing code minted on the server (CORE-1608). Confirm first.
  const [confirmStrict, setConfirmStrict] = useState(false);

  const [oidcStatus, setOidcStatus] = useState<OIDCStatus | null>(null);
  const [oidcProfiles, setOidcProfiles] = useState<ProfileAdminInfo[]>([]);
  const [oidcProfile, setOidcProfile] = useState("");
  const [oidcSubject, setOidcSubject] = useState("");
  const [oidcIssuer, setOidcIssuer] = useState("");
  const [oidcBusy, setOidcBusy] = useState(false);
  const [oidcNotice, setOidcNotice] = useState<StringKey | null>(null);
  const [oidcError, setOidcError] = useState<StringKey | null>(null);

  useEffect(() => {
    let cancelled = false;
    setLoadFailed(false);
    void fetchSetupStatus().then((status) => {
      if (cancelled) return;
      if (status.securityMode === null) {
        setLoadFailed(true);
        return;
      }
      setCurrent(status.securityMode);
      setSelected(status.securityMode);
    });
    void fetchOIDCStatus().then((status) => {
      if (!cancelled) setOidcStatus(status);
    });
    return () => {
      cancelled = true;
    };
  }, [loadAttempt]);

  useEffect(() => {
    if (!oidcStatus?.enabled) return;
    const controller = new AbortController();
    void fetchProfilesAdmin(controller.signal)
      .then((list) => {
        if (controller.signal.aborted) return;
        setOidcProfiles(list);
        setOidcProfile((prev) => prev || list[0]?.id || "");
      })
      .catch(() => undefined);
    return () => controller.abort();
  }, [oidcStatus?.enabled]);

  useEffect(() => {
    if (refusals > 0) errorRef.current?.focus();
  }, [refusals]);

  function onSubmit(e: FormEvent) {
    e.preventDefault();
    if (busy || !password) return;
    if (current === "home" && selected === "strict") {
      setConfirmStrict(true);
      return;
    }
    void apply();
  }

  async function apply() {
    setBusy(true);
    setError(null);
    setSaved(false);
    try {
      const next = await setSignInSecurityMode(selected, password);
      setCurrent(next);
      setSelected(next);
      setSaved(true);
    } catch (err) {
      setError(refusalMessage(err));
      setRefusals((n) => n + 1);
    } finally {
      setPassword("");
      setBusy(false);
    }
  }

  async function onLinkOIDC(e: FormEvent) {
    e.preventDefault();
    const subject = oidcSubject.trim();
    const issuer = oidcIssuer.trim() || undefined;
    if (oidcBusy || !oidcProfile || !subject) return;
    setOidcBusy(true);
    setOidcNotice(null);
    setOidcError(null);
    try {
      await linkOIDCSubject(oidcProfile, subject, issuer);
      setOidcSubject("");
      setOidcNotice("oidcLinkSaved");
    } catch (err) {
      setOidcError(oidcLinkErrorKey(err));
    } finally {
      setOidcBusy(false);
    }
  }

  async function onUnlinkOIDC() {
    const subject = oidcSubject.trim();
    const issuer = oidcIssuer.trim() || undefined;
    if (oidcBusy || !subject) return;
    setOidcBusy(true);
    setOidcNotice(null);
    setOidcError(null);
    try {
      const res = await unlinkOIDCSubject(subject, issuer);
      if (res.removed) setOidcSubject("");
      setOidcNotice(res.removed ? "oidcUnlinkRemoved" : "oidcUnlinkNone");
    } catch (err) {
      setOidcError(oidcLinkErrorKey(err));
    } finally {
      setOidcBusy(false);
    }
  }

  return (
    <Section
      heading="signinSecurityHeading"
      lead="signinSecurityLead"
      collapsible
      defaultOpen={loadFailed}
    >
      {loadFailed && (
        <div
          role="alert"
          className="mb-4 flex max-w-xl items-center gap-3 text-sm text-destructive"
        >
          <span>{t("couldNotReachServer")}</span>
          <Button
            type="button"
            variant="outline"
            size="sm"
            onClick={() => setLoadAttempt((n) => n + 1)}
          >
            {t("tryAgain")}
          </Button>
        </div>
      )}
      <form onSubmit={onSubmit} className="grid max-w-xl gap-5" noValidate>
        <fieldset
          className="m-0 grid gap-3 border-0 p-0"
          disabled={current === null}
          data-setting="console.access.signinSecurity"
        >
          <legend className="sr-only">{t("signinSecurityHeading")}</legend>
          {MODES.map(({ mode, label, detail }) => (
            <div key={mode} className="flex items-start gap-1">
              <label className="flex items-start gap-2 text-sm">
                <input
                  type="radio"
                  name="signin-security-mode"
                  value={mode}
                  checked={selected === mode}
                  onChange={() => setSelected(mode)}
                  className="mt-0.5 size-4 shrink-0 accent-[var(--accent)]"
                />
                <span className="grid gap-0.5">
                  <span className="flex items-center gap-2 font-medium text-foreground">
                    {t(label)}
                    {mode === "home" && (
                      <span className="text-xs font-normal text-[var(--accent-fg)]">
                        {t("setupSecurityRecommended")}
                      </span>
                    )}
                  </span>
                  <span className="text-xs text-muted-foreground">{t(detail)}</span>
                </span>
              </label>
              {mode === "strict" && <HelpTip label={t(label)} text="accessHelpStrictTip" />}
            </div>
          ))}
        </fieldset>
        <div className="space-y-1.5" data-setting="console.access.adminPassword">
          <Label htmlFor={passwordID}>{t("adminPasswordLabel")}</Label>
          <Input
            id={passwordID}
            type="password"
            value={password}
            onChange={(e) => setPassword(e.target.value)}
            autoComplete="current-password"
            required
            aria-invalid={error != null}
            aria-describedby={error ? `${hintID} ${errorID}` : hintID}
          />
          <p id={hintID} className="text-xs text-muted-foreground">
            {t("accessHelpAdminPasswordHint")}
          </p>
        </div>
        <Button
          type="submit"
          disabled={busy || !password || current === null || selected === current}
        >
          {t("signinSecuritySave")}
        </Button>
        {saved && (
          <p role="status" className="text-sm text-muted-foreground">
            {t("signinSecuritySaved")}
          </p>
        )}
        {error && (
          <p
            ref={errorRef}
            id={errorID}
            role="alert"
            tabIndex={-1}
            className="text-sm text-destructive outline-none"
          >
            {t(error)}
          </p>
        )}
      </form>
      <AlertDialog open={confirmStrict} onOpenChange={setConfirmStrict}>
        <AlertDialogContent
          finalFocus={() => {
            if (!confirmedRef.current) return true;
            confirmedRef.current = false;
            return false;
          }}
        >
          <AlertDialogHeader>
            <AlertDialogTitle>{t("signinSecurityStrictConfirmTitle")}</AlertDialogTitle>
            <AlertDialogDescription>
              {t("signinSecurityStrictConfirmBody")} <code>beamfall pairing-code</code>
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>{t("cancel")}</AlertDialogCancel>
            <Button
              type="button"
              onClick={() => {
                confirmedRef.current = true;
                setConfirmStrict(false);
                void apply();
              }}
            >
              {t("signinSecurityStrictConfirm")}
            </Button>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
      <div className="mt-6 border-t border-border pt-6" data-setting="console.access.oidc">
        <h3 className="m-0 text-sm font-medium text-foreground">{t("oidcConsoleHeading")}</h3>
        {oidcStatus === null ? null : !oidcStatus.enabled ? (
          <p className="mt-1 text-xs text-muted-foreground">{t("oidcStatusNotConfigured")}</p>
        ) : (
          <div className="mt-2 grid max-w-xl gap-4">
            <p className="m-0 text-xs text-muted-foreground">
              {t("oidcStatusConfigured", {
                provider: oidcStatus.providerName || "SSO",
                issuer: oidcStatus.issuer || "",
              })}
            </p>
            <form onSubmit={onLinkOIDC} className="grid gap-3" noValidate>
              <div className="space-y-1.5">
                <Label htmlFor={oidcProfileID}>{t("oidcProfileLabel")}</Label>
                <Select value={oidcProfile} onValueChange={setOidcProfile}>
                  <SelectTrigger id={oidcProfileID}>
                    <SelectValue placeholder={t("oidcProfilePlaceholder")} />
                  </SelectTrigger>
                  <SelectContent>
                    {oidcProfiles.map((p) => (
                      <SelectItem key={p.id} value={p.id}>
                        {p.name}
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
              </div>
              <div className="space-y-1.5">
                <Label htmlFor={oidcSubjectID}>{t("oidcSubjectLabel")}</Label>
                <Input
                  id={oidcSubjectID}
                  value={oidcSubject}
                  placeholder={t("oidcSubjectPlaceholder")}
                  autoComplete="off"
                  onChange={(e) => setOidcSubject(e.target.value)}
                />
              </div>
              <div className="space-y-1.5">
                <Label htmlFor={oidcIssuerID}>{t("oidcIssuerOverrideLabel")}</Label>
                <Input
                  id={oidcIssuerID}
                  value={oidcIssuer}
                  placeholder={oidcStatus.issuer || ""}
                  autoComplete="off"
                  onChange={(e) => setOidcIssuer(e.target.value)}
                />
              </div>
              <div className="flex flex-wrap gap-2">
                <Button type="submit" disabled={oidcBusy || !oidcProfile || !oidcSubject.trim()}>
                  {t("oidcLinkAction")}
                </Button>
                <Button
                  type="button"
                  variant="outline"
                  disabled={oidcBusy || !oidcSubject.trim()}
                  onClick={() => void onUnlinkOIDC()}
                >
                  {t("oidcUnlinkAction")}
                </Button>
              </div>
              {oidcNotice && (
                <p role="status" className="text-sm text-muted-foreground">
                  {t(oidcNotice)}
                </p>
              )}
              {oidcError && (
                <p role="alert" className="text-sm text-destructive">
                  {t(oidcError)}
                </p>
              )}
            </form>
          </div>
        )}
      </div>
    </Section>
  );
}
