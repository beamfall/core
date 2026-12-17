import { Check, CircleAlert, CircleCheck, Eye, EyeOff, LoaderCircle } from "lucide-react";
import { type FormEvent, useEffect, useId, useRef, useState } from "react";
import {
  FieldButton,
  FieldHint,
  FieldInput,
  FieldLabel,
  FieldLegend,
  GlassCard,
  OptionRadio,
  OptionRow,
  PageShell,
  PrimaryAction,
  SecondaryAction,
  SurfaceHeading,
} from "@/components/beamfall/surface";
import { InlineAlert } from "@/components/layout";
import { ApiDeadlineError, ApiError } from "@/lib/api";
import { browseServerFolders, fetchJobs, fetchPlugins } from "@/lib/graphql";
import type { FolderEntryInfo, JobInfo, PluginSummary } from "@/lib/graphql/types";
import { useI18n } from "@/lib/i18n";
import { jobProgressDetail, jobStatusLabel } from "@/lib/jobDisplay";
import { isLiveSourcePlugin, libraryTypeOptions } from "@/lib/libraryTypes";
import { cn } from "@/lib/utils";
import type { StringKey } from "@/strings";
import { FolderPicker } from "./FolderPicker";
import {
  bootstrapResume,
  bootstrapSetup,
  createFirstLibrary,
  FirstLibraryError,
  type FirstLibraryProgress,
  MIN_ADMIN_PASSWORD_LENGTH,
  SetupTokenError,
} from "./orchestrate";

// First-run setup wizard (WEB-1, ADR-0007 §2; closed under ADR-0080). A short,
// token-gated first-run flow that ORCHESTRATES existing server mutations — it
// never duplicates them. CORE-1114 restyle: a full-bleed branded
// backdrop (static CSS; animated effects belong in Oscillux), one centred step
// with a segmented progress bar, selectable tiles for choices, and the cinema token
// palette via the app's shadcn semantic classes.
//
// Visual step order: token → admin password and owner name → first Library →
// first scan (CORE-1605). The owner enters only a password, a name and a
// folder. Everything else keeps its default and moves to the post-setup
// checklist in Console Overview: sign-in security stays Home, every installed
// plugin stays on, no provider key is saved, update awareness stays off, and
// migrating from another server waits until the owner asks for it. We collect
// token + admin password + owner name, fire ONE POST /api/setup, then
// createLibrary + setLibraryRoots + scanLibrary over the now-MANAGER session,
// then present the live first scan before handing off to the app.
//
// Resumability (ADR-0080): on mount the wizard probes the server. The setup
// token is single-use and in-memory, so if it was already consumed (reload or
// server restart mid-setup), the token/account step is skipped and the wizard
// resumes at the first Library.

// The steps the progress bar counts. The token step (index 0) is a gate in
// front of them, not one of them, so the total is the same whether a browser
// sees it, skips it on the LAN, or resumes after a reload (CORE-1604).
const RAIL_KEYS: StringKey[] = ["setupRailAdminPassword", "setupRailLibrary", "setupRailScan"];

// Step indices, named so the step-boundary logic in onNext/render reads
// intention rather than magic numbers.
const STEP_ACCOUNT = 1;
const STEP_LIBRARY = 2;
const STEP_SCAN = 3;

// The GraphQL catch-all names the field that failed ("scanLibrary
// unavailable"), and a few transport messages are internal too. None of them
// is shown to the owner.
const INTERNAL_ERROR = /^[a-z][A-Za-z]* unavailable$|graphql|admin session required/i;

function consumeSetupToken(): string {
  if (typeof window === "undefined") return "";

  const url = new URL(window.location.href);
  const token = url.searchParams.get("token") ?? "";
  if (!url.searchParams.has("token")) return token;

  url.searchParams.delete("token");
  window.history.replaceState(null, "", `${url.pathname}${url.search}${url.hash}`);
  return token;
}

export function SetupWizard() {
  const { t, locale } = useI18n();
  // Visual step index (0..3). The bootstrap POST fires when we leave the
  // account step (index 1) forward, because that's the first point where token
  // + admin password + owner name are all collected.
  const [step, setStep] = useState(0);

  // Step 1 — token (a CREDENTIAL: autoComplete=off; startup may include it
  // only inside the one-click setup URL).
  const initialTokenRef = useRef<string | null>(null);
  if (initialTokenRef.current === null) initialTokenRef.current = consumeSetupToken();
  const [token, setToken] = useState(initialTokenRef.current);
  // Step 2 — admin password (CREDENTIAL: type=password).
  const [adminPassword, setAdminPassword] = useState("");
  const [adminPasswordConfirm, setAdminPasswordConfirm] = useState("");
  const [showPassword, setShowPassword] = useState(false);
  // Step 2 — first Library.
  const [libraryType, setLibraryType] = useState("filmtv/films");
  const [libraryName, setLibraryName] = useState("");
  const [rootPath, setRootPath] = useState("");
  const [scanJob, setScanJob] = useState<JobInfo | null>(null);
  const [firstLibraryProgress, setFirstLibraryProgress] = useState<FirstLibraryProgress>({
    rootsSet: false,
  });
  // Folder picker (WEB-6): a directories-only browse of the server filesystem,
  // opened from the root field. pickerNode is the current directory with its
  // subfolders; null while closed.
  const [pickerNode, setPickerNode] = useState<FolderEntryInfo | null>(null);
  const [pickerBusy, setPickerBusy] = useState(false);
  const [pickerError, setPickerError] = useState<string | null>(null);
  // Step 1 — owner profile name, collected with the admin password.
  const [profileName, setProfileName] = useState(t("setupProfileDefault"));
  // The installed plugins, which the Library types come from.
  const [plugins, setPlugins] = useState<PluginSummary[]>([]);
  // The empty-state message waits for the first plugin list, so it does not flash.
  const [pluginsLoaded, setPluginsLoaded] = useState(false);

  // True once POST /api/setup has succeeded — drives the "unlocked" banner and
  // guards against re-bootstrapping when navigating back/forward.
  const [bootstrapped, setBootstrapped] = useState(false);
  // Gates the wizard body until the resume probe settles, so a fresh load never
  // briefly shows the token step before bouncing a resumed server forward.
  const [probing, setProbing] = useState(true);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  // The field a validation error belongs to, so it carries aria-invalid and
  // takes focus; null for errors that are not about one field.
  const [errorField, setErrorField] = useState<string | null>(null);
  // When the token POST returns 401, we bounce the user back to step 1 and show
  // the invalid-token message inline there.
  const [tokenError, setTokenError] = useState<string | null>(null);
  // True when the server says this browser needs no setup token (a LAN browser
  // while setup is pending, CORE-1105): the wizard starts at the admin step.
  const [tokenStepSkipped, setTokenStepSkipped] = useState(false);
  const firstStep = tokenStepSkipped ? STEP_ACCOUNT : 0;
  // A same-network address that needs no token, offered on the token step.
  const [lanUrl, setLanUrl] = useState<string | null>(null);

  const errorRef = useRef<HTMLDivElement>(null);
  const formRef = useRef<HTMLFormElement>(null);
  const browseRef = useRef<HTMLButtonElement>(null);
  const tokenID = useId();
  const adminID = useId();
  const adminConfirmID = useId();
  const adminHintID = useId();
  const libNameID = useId();
  const rootID = useId();
  const profileID = useId();
  const profileHintID = useId();
  const errorID = useId();

  useEffect(
    () => () => {
      initialTokenRef.current = "";
    },
    [],
  );

  // Resume probe (ADR-0080). On mount, ask the server whether setup already ran
  // and, if so, which provisioning steps remain. The one-time token is gone
  // after a reload/restart, so we cannot re-bootstrap — we resume forward.
  useEffect(() => {
    let cancelled = false;
    void bootstrapResume()
      .then((resume) => {
        if (cancelled) return;
        if (!resume.alreadyBootstrapped) {
          // Fresh server: run the wizard from the token step, or from the admin
          // step when this browser needs no token and none was handed to it.
          if (resume.tokenRequired === false && !initialTokenRef.current) {
            setTokenStepSkipped(true);
            setStep(STEP_ACCOUNT);
          }
          setLanUrl(resume.lanUrls?.[0] ?? null);
          setProbing(false);
          return;
        }
        if (resume.firstLibraryProgress) {
          setFirstLibraryProgress(resume.firstLibraryProgress);
        }
        // The token was already consumed. If setup is fully complete, the
        // wizard is not replayable — hand off to the app root (the session
        // spine re-routes an unenrolled browser to /enroll).
        if (resume.state?.complete) {
          window.location.assign(import.meta.env.BASE_URL);
          return;
        }
        // Resume at the first Library, the only provisioning step left.
        setBootstrapped(true);
        setStep(STEP_LIBRARY);
        setProbing(false);
      })
      .catch(() => {
        if (cancelled) return;
        // Probe itself failed (offline / unexpected): fall back to the fresh
        // flow rather than dead-ending. fetchSetupRequired already swallows
        // most errors to false, so this is a belt-and-suspenders guard.
        setProbing(false);
      });
    return () => {
      cancelled = true;
    };
  }, []);

  // Each step remounts the form. A step with a text field autofocuses it; on
  // the scan step focus would fall to <body>, so it goes to the step heading,
  // which screen readers then announce.
  useEffect(() => {
    if (probing) return;
    const form = formRef.current;
    if (!form || form.contains(document.activeElement)) return;
    form.querySelector<HTMLElement>("[data-step-heading]")?.focus();
  }, [step, probing]);

  // After the bootstrap succeeds the browser holds a MANAGER session, so load
  // the installed plugins for the Library types. Every installed plugin is on
  // until the owner turns one off in the Console, so every type is offered.
  useEffect(() => {
    if (!bootstrapped) return;
    let cancelled = false;
    void fetchPlugins()
      .then((list) => {
        if (!cancelled) {
          setPlugins(list);
          setPluginsLoaded(true);
        }
      })
      .catch(() => {
        if (!cancelled) setPluginsLoaded(true);
      });
    return () => {
      cancelled = true;
    };
  }, [bootstrapped]);

  // The types come from the shared list Console uses too (CORE-1156).
  // A live-source plugin reads an address, not a folder, so it has no place in
  // this folder step; its Library is set up in the Console (CORE-3984).
  const libraryTypes = libraryTypeOptions(
    plugins.filter((plugin) => !isLiveSourcePlugin(plugin)),
    t,
    locale,
  );
  const selectedType = libraryTypes.find((s) => s.key === libraryType);

  // Keep the selected type valid once the plugin list loads.
  useEffect(() => {
    if (libraryTypes.length > 0 && !libraryTypes.some((s) => s.key === libraryType)) {
      setLibraryType(libraryTypes[0].key);
    }
  }, [libraryTypes, libraryType]);

  useEffect(() => {
    const scanJobID = scanJob?.id;
    if (step !== STEP_SCAN || !scanJobID) return;
    let cancelled = false;
    let refreshing = false;
    let pollErrorAnnounced = false;
    async function refreshScan() {
      if (refreshing) return;
      refreshing = true;
      try {
        const jobs = await fetchJobs();
        const live = jobs.find((job) => job.id === scanJobID);
        if (!cancelled) {
          if (live) setScanJob(live);
          if (pollErrorAnnounced) {
            pollErrorAnnounced = false;
            setError(null);
          }
        }
      } catch {
        if (!cancelled) {
          // Announced (role=alert) without stealing focus: the poll retries on
          // its own and clears the message once the server answers.
          pollErrorAnnounced = true;
          setErrorField(null);
          setError(t("setupScanConnectionLost"));
        }
      } finally {
        refreshing = false;
      }
    }
    void refreshScan();
    const timer = window.setInterval(() => void refreshScan(), 2000);
    return () => {
      cancelled = true;
      window.clearInterval(timer);
    };
  }, [scanJob?.id, step, t]);

  function announceError(message: string) {
    setError(message);
    setErrorField(null);
    requestAnimationFrame(() => errorRef.current?.focus());
  }

  // Back on the token step the field takes focus; its alert is linked through
  // aria-describedby, so it is read with the field.
  function focusTokenField() {
    requestAnimationFrame(() => document.getElementById(tokenID)?.focus());
  }

  // A validation error belongs to one field: mark it invalid and put the
  // caret there so the fix is one keystroke away.
  function fieldError(message: string, fieldID: string) {
    setError(message);
    setErrorField(fieldID);
    requestAnimationFrame(() => document.getElementById(fieldID)?.focus());
  }

  // Server failures name the cause the browser can see and the next move.
  function failureMessage(err: unknown): string {
    if (err instanceof TypeError || err instanceof ApiDeadlineError) return t("setupOffline");
    if (err instanceof ApiError && err.status === 429) return t("tooManyAttempts");
    return t("setupFailed");
  }

  // Run the bootstrap once we have token + admin password + profile name.
  async function runBootstrap(): Promise<boolean> {
    setBusy(true);
    setError(null);
    try {
      await bootstrapSetup({
        token: token.trim(),
        deviceName: t("webBrowser"),
        profileName: profileName.trim() || t("setupProfileDefault"),
        adminPassword,
        // Home keeps admin-password sign-in; the owner can switch to Strict
        // later in Console › Access (CORE-1110, CORE-1605).
        securityMode: "home",
      });
      setBootstrapped(true);
      return true;
    } catch (err) {
      if (
        err instanceof ApiError &&
        err.status === 400 &&
        /at least \d+ characters/.test(err.message)
      ) {
        // An older or stricter server refused the password: back to its step.
        setStep(STEP_ACCOUNT);
        fieldError(t("setupAdminPasswordTooShort"), adminID);
        return false;
      }
      if (err instanceof SetupTokenError) {
        // Wrong/consumed token: bounce to step 1 with the inline message and
        // do NOT advance.
        setTokenError(t("setupTokenInvalid"));
        setTokenStepSkipped(false);
        setStep(0);
        focusTokenField();
        return false;
      }
      announceError(
        err instanceof ApiError && err.status === 403 ? t("setupNeedsSecure") : failureMessage(err),
      );
      return false;
    } finally {
      initialTokenRef.current = "";
      setToken("");
      setBusy(false);
    }
  }

  // Create the first Library. Runs on leaving the Library step; on success the
  // wizard advances to the first scan, which owns the final hand-off.
  async function runLibraryCreation(): Promise<boolean> {
    setBusy(true);
    setError(null);
    try {
      if (!selectedType) throw new Error(t("setupPluginsEmpty"));
      const scan = await createFirstLibrary({
        title: libraryName.trim() || selectedType.label,
        pluginID: selectedType.pluginID,
        familyScope: selectedType.familyScope,
        rootPath: rootPath.trim(),
        progress: firstLibraryProgress,
      });
      setFirstLibraryProgress({
        libraryID: scan.libraryID,
        rootsSet: true,
        rootPath: rootPath.trim(),
      });
      setScanJob({
        id: scan.scanJobID,
        kind: "scan",
        status: scan.scanStatus,
        progress: { current: 0, total: 0, unit: "" },
      });
      return true;
    } catch (err) {
      if (err instanceof FirstLibraryError) setFirstLibraryProgress(err.progress);
      // The folder stays editable: fix the path and press Continue again.
      fieldError(libraryErrorMessage(err), rootID);
      return false;
    } finally {
      setBusy(false);
    }
  }

  // The server's folder check names the path and what is wrong with it
  // (CORE-1598), so that reason is shown as it is. Internal messages are not.
  function libraryErrorMessage(err: unknown): string {
    const cause = err instanceof FirstLibraryError ? err.cause : err;
    if (cause instanceof TypeError || cause instanceof ApiDeadlineError) return t("setupOffline");
    if (err instanceof FirstLibraryError && err.scanFailed) return t("setupLibraryScanFailed");
    const reason = err instanceof Error ? err.message.trim() : "";
    if (!reason || INTERNAL_ERROR.test(reason)) return t("setupLibraryCreateFailedGeneric");
    return t("setupLibraryCreateFailed", {
      reason: /[.!?]$/.test(reason) ? reason : `${reason}.`,
    });
  }

  // Final hand-off: leave the wizard so SessionProvider re-bootstraps the
  // freshly-minted MANAGER session. Setup completion is "first browse", and
  // this is the door to it.
  function finishSetup() {
    window.location.assign(import.meta.env.BASE_URL);
  }

  // Per-step validation; returns the inline message and the field it is
  // about, or null when the step is valid.
  function validate(current: number): { message: string; field: string } | null {
    switch (current) {
      case 0:
        return token.trim() || tokenStepSkipped
          ? null
          : { message: t("setupTokenRequired"), field: tokenID };
      case STEP_ACCOUNT:
        if (!adminPassword.trim()) {
          return { message: t("setupAdminPasswordRequired"), field: adminID };
        }
        // Counted in characters, as the server counts them.
        if ([...adminPassword].length < MIN_ADMIN_PASSWORD_LENGTH) {
          return { message: t("setupAdminPasswordTooShort"), field: adminID };
        }
        if (adminPassword !== adminPasswordConfirm) {
          return { message: t("setupAdminPasswordMismatch"), field: adminConfirmID };
        }
        return null;
      case STEP_LIBRARY:
        return rootPath.trim() ? null : { message: t("setupLibraryRootRequired"), field: rootID };
      default:
        return null;
    }
  }

  async function onNext(e: FormEvent) {
    e.preventDefault();
    if (busy) return;
    setTokenError(null);

    if (isLast) {
      finishSetup();
      return;
    }

    const invalid = validate(step);
    if (invalid) {
      if (step === 0) {
        setTokenError(invalid.message);
        focusTokenField();
      } else fieldError(invalid.message, invalid.field);
      return;
    }
    setError(null);

    // Leaving the account step forward is the bootstrap boundary.
    if (step === STEP_ACCOUNT && !bootstrapped) {
      // Every attempt consumes the in-memory token; after a failed one, ask for
      // it again on its own step instead of posting an empty token.
      if (!tokenStepSkipped && !token.trim()) {
        setTokenError(t("setupTokenAgain"));
        setStep(0);
        focusTokenField();
        return;
      }
      const ok = await runBootstrap();
      if (!ok) return;
      setStep(STEP_LIBRARY);
      return;
    }

    // Leaving the Library step creates the first Library, then advances to the
    // first scan.
    if (step === STEP_LIBRARY) {
      const ok = await runLibraryCreation();
      if (!ok) return;
      setStep(STEP_SCAN);
      return;
    }

    setStep((s) => Math.min(s + 1, STEP_SCAN));
  }

  function onBack() {
    if (busy) return;
    setError(null);
    setStep((s) => Math.max(s - 1, firstStep));
  }

  // Load a directory into the picker. An undefined path lists the filesystem
  // root. Failures (unreadable/missing) keep the previous view and show an
  // inline message, so the picker never dead-ends.
  async function loadPickerFolder(path?: string): Promise<boolean> {
    setPickerBusy(true);
    setPickerError(null);
    try {
      const node = await browseServerFolders(path);
      setPickerNode(node);
      return true;
    } catch {
      setPickerError(t("setupLibraryPickerError"));
      return false;
    } finally {
      setPickerBusy(false);
    }
  }

  async function openPicker() {
    // Seed from the typed path when present so the picker opens where the
    // operator was. A typed path the server can't open falls back to the
    // filesystem root with a note, so Browse never silently does nothing.
    const seed = rootPath.trim();
    if ((await loadPickerFolder(seed || undefined)) || !seed) return;
    if (await loadPickerFolder(undefined)) {
      setPickerError(t("setupLibraryPickerSeedError", { path: seed }));
    }
  }

  function closePicker() {
    setPickerNode(null);
    setPickerError(null);
    requestAnimationFrame(() => browseRef.current?.focus());
  }

  function usePickerFolder() {
    if (pickerNode) setRootPath(pickerNode.path);
    closePicker();
  }

  const isScanStep = step === STEP_SCAN;
  const scanStopped = scanJob?.status === "failed" || scanJob?.status === "canceled";
  // The field the current error is about, wired to aria-invalid and the alert.
  const invalidProps = (fieldID: string) =>
    error && errorField === fieldID ? { "aria-invalid": true, "aria-describedby": errorID } : {};
  const scanTotal = scanJob?.progress?.total ?? 0;
  const scanFraction =
    scanTotal > 0 ? Math.min(1, (scanJob?.progress?.current ?? 0) / scanTotal) : null;
  const isLast = isScanStep;
  // The scan step's heading says what the scan is doing now, so it never reads
  // "filling up" beside a finished or stopped scan (CORE-1605).
  const scanHeading: { title: StringKey; lead: StringKey } =
    scanJob?.status === "completed"
      ? { title: "setupScanTitleDone", lead: "setupScanLeadDone" }
      : scanStopped
        ? { title: "setupScanTitleStopped", lead: "setupScanStopped" }
        : { title: "setupScanTitle", lead: "setupScanLead" };

  // Hold the body blank while the resume probe runs so a resumed server never
  // flashes the token step before bouncing forward.
  if (probing) {
    return <main className="theme-cinema min-h-screen bg-background" />;
  }

  // The token step is not counted, so on it no segment is current and no
  // count shows; every later step reads "Step n of 3".
  const visibleIndex = step - 1;

  return (
    <PageShell width="wide" suffix={t("setupBrandSuffix")}>
      {/* Progress: one segment per visible step; names stay for assistive tech. */}
      <div className="mb-5 flex items-center gap-4">
        <ol className="m-0 flex flex-1 list-none gap-1.5 p-0" aria-label={t("setupBrandSuffix")}>
          {RAIL_KEYS.map((key, i) => (
            <li
              key={key}
              aria-current={i === visibleIndex ? "step" : undefined}
              className={cn(
                "h-1 flex-1 rounded-full bg-foreground/10 transition-colors duration-200",
                i < visibleIndex && "bg-primary/70",
                i === visibleIndex && "bg-primary",
              )}
            >
              <span className="sr-only">{t(key)}</span>
            </li>
          ))}
        </ol>
        {visibleIndex >= 0 && (
          <span className="shrink-0 text-dense tabular-nums text-muted-foreground">
            {t("setupStepCount", { n: visibleIndex + 1, total: RAIL_KEYS.length })}
          </span>
        )}
      </div>

      {/* Unlocked banner — shown once the bootstrap POST succeeds */}
      {bootstrapped && (
        <div className="mb-4 flex items-center gap-2 text-dense text-primary">
          <Check aria-hidden className="size-3.5 shrink-0" />
          {t("setupUnlockedBanner")}
        </div>
      )}

      <GlassCard asChild>
        <form key={step} ref={formRef} onSubmit={onNext} noValidate>
          {step === 0 && (
            <section>
              <SurfaceHeading focusTarget title={t("setupTokenTitle")} lead={t("setupTokenLead")} />
              <FieldLabel htmlFor={tokenID}>{t("setupToken")}</FieldLabel>
              <FieldInput
                id={tokenID}
                value={token}
                onChange={(e) => {
                  setToken(e.target.value);
                  setTokenError(null);
                }}
                className="font-mono"
                autoComplete="off"
                autoCapitalize="off"
                autoCorrect="off"
                spellCheck={false}
                autoFocus
                required
                aria-invalid={tokenError != null}
                aria-describedby={tokenError ? errorID : undefined}
              />
              {tokenError && (
                <InlineAlert
                  ref={errorRef}
                  id={errorID}
                  tone="danger"
                  tabIndex={-1}
                  className="mt-2 outline-none"
                >
                  {tokenError}
                </InlineAlert>
              )}
              {lanUrl && (
                <p className="mb-0 mt-4 text-dense leading-snug text-muted-foreground">
                  <a href={lanUrl} className="text-primary underline-offset-4 hover:underline">
                    {t("setupTokenLanLink", { url: lanUrl })}
                  </a>
                </p>
              )}
            </section>
          )}

          {step === STEP_ACCOUNT && (
            <section>
              <SurfaceHeading
                focusTarget
                title={t("setupAccountTitle")}
                lead={t("setupAdminPasswordLead")}
              />
              <FieldLabel htmlFor={adminID}>{t("setupAdminPassword")}</FieldLabel>
              <div className="flex items-stretch gap-2">
                <FieldInput
                  id={adminID}
                  type={showPassword ? "text" : "password"}
                  value={adminPassword}
                  onChange={(e) => setAdminPassword(e.target.value)}
                  className="min-w-0 flex-1"
                  autoComplete="new-password"
                  required
                  autoFocus
                  {...invalidProps(adminID)}
                  aria-describedby={
                    error && errorField === adminID ? `${adminHintID} ${errorID}` : adminHintID
                  }
                />
                <FieldButton
                  className="px-3"
                  onClick={() => setShowPassword((v) => !v)}
                  aria-pressed={showPassword}
                  aria-label={t(showPassword ? "setupPasswordHide" : "setupPasswordShow")}
                >
                  {showPassword ? (
                    <EyeOff aria-hidden className="size-4" />
                  ) : (
                    <Eye aria-hidden className="size-4" />
                  )}
                </FieldButton>
              </div>
              <FieldHint id={adminHintID}>{t("setupAdminPasswordHint")}</FieldHint>
              <FieldLabel htmlFor={adminConfirmID} className="mt-4">
                {t("setupAdminPasswordConfirm")}
              </FieldLabel>
              <FieldInput
                id={adminConfirmID}
                type={showPassword ? "text" : "password"}
                value={adminPasswordConfirm}
                onChange={(e) => setAdminPasswordConfirm(e.target.value)}
                autoComplete="new-password"
                required
                {...invalidProps(adminConfirmID)}
              />
              <FieldLabel htmlFor={profileID} className="mt-4">
                {t("setupProfileName")}
              </FieldLabel>
              <FieldInput
                id={profileID}
                value={profileName}
                onChange={(e) => setProfileName(e.target.value)}
                placeholder={t("setupProfileDefault")}
                autoComplete="off"
                aria-describedby={profileHintID}
              />
              <FieldHint id={profileHintID}>{t("setupProfileLead")}</FieldHint>
            </section>
          )}

          {step === STEP_LIBRARY && (
            <section>
              <SurfaceHeading
                focusTarget
                title={t("setupLibraryTitle")}
                lead={t("setupLibraryLead")}
              />
              <fieldset className="m-0 mb-5 border-0 p-0">
                <FieldLegend>{t("setupLibraryType")}</FieldLegend>
                {pluginsLoaded && libraryTypes.length === 0 && (
                  <p className="m-0 text-sm text-muted-foreground">{t("setupPluginsEmpty")}</p>
                )}
                {/* One column of full-width rows at phone width, two from sm up (CORE-0256). */}
                <div className="grid grid-cols-1 gap-x-4 sm:grid-cols-2">
                  {libraryTypes.map((spec) => {
                    const sel = spec.key === libraryType;
                    const Icon = spec.icon;
                    return (
                      <OptionRow key={spec.key} className="items-center py-2 max-sm:min-h-[44px]">
                        <OptionRadio
                          name="setup-library-type"
                          value={spec.key}
                          checked={sel}
                          onChange={() => setLibraryType(spec.key)}
                          className="mt-0"
                          aria-label={spec.label}
                        />
                        <Icon
                          aria-hidden
                          className={cn(
                            "size-4 shrink-0",
                            sel ? "text-primary" : "text-muted-foreground",
                          )}
                        />
                        <span className="min-w-0 text-sm leading-snug">{spec.label}</span>
                      </OptionRow>
                    );
                  })}
                </div>
              </fieldset>
              <FieldLabel htmlFor={rootID}>{t("setupLibraryRoot")}</FieldLabel>
              <div className="flex items-stretch gap-2">
                <FieldInput
                  id={rootID}
                  data-beamfall-library-root="true"
                  value={rootPath}
                  onChange={(e) => setRootPath(e.target.value)}
                  className="min-w-0 flex-1 font-mono"
                  autoComplete="off"
                  spellCheck={false}
                  required
                  autoFocus
                  {...invalidProps(rootID)}
                />
                <FieldButton
                  ref={browseRef}
                  onClick={() => void openPicker()}
                  aria-expanded={pickerNode != null}
                >
                  {t("setupLibraryBrowse")}
                </FieldButton>
              </div>

              {pickerNode == null && pickerError && (
                <InlineAlert tone="danger" className="mt-2">
                  {pickerError}
                </InlineAlert>
              )}
              {pickerNode != null && (
                <FolderPicker
                  node={pickerNode}
                  busy={pickerBusy}
                  error={pickerError}
                  onOpenFolder={(path) => void loadPickerFolder(path)}
                  onUse={usePickerFolder}
                  onClose={closePicker}
                  labels={{
                    use: t("setupLibraryPickerUse"),
                    loading: t("setupLibraryPickerLoading"),
                    empty: t("setupLibraryPickerEmpty"),
                    close: t("setupLibraryPickerClose"),
                  }}
                />
              )}

              <FieldLabel htmlFor={libNameID} className="mt-5">
                {t("setupLibraryName")}
              </FieldLabel>
              <FieldInput
                id={libNameID}
                value={libraryName}
                onChange={(e) => setLibraryName(e.target.value)}
                placeholder={selectedType?.label}
              />
            </section>
          )}

          {isScanStep && (
            <section>
              <SurfaceHeading focusTarget title={t(scanHeading.title)} lead={t(scanHeading.lead)} />
              <div className="flex items-start gap-3">
                {scanJob?.status === "completed" ? (
                  <CircleCheck aria-hidden className="mt-0.5 size-5 shrink-0 text-primary" />
                ) : scanStopped ? (
                  <CircleAlert
                    aria-hidden
                    className="mt-0.5 size-5 shrink-0 text-(--state-danger)"
                  />
                ) : (
                  <LoaderCircle
                    aria-hidden
                    className="mt-0.5 size-5 shrink-0 text-primary motion-safe:animate-spin"
                  />
                )}
                <div>
                  <p className="m-0 text-sm font-semibold">
                    {t("setupScanStatus", {
                      status: scanJob ? jobStatusLabel(scanJob.status, t) : t("jobStatusQueued"),
                    })}
                  </p>
                  <p className="m-0 mt-0.5 text-dense text-muted-foreground">
                    {scanJob && jobProgressDetail(scanJob, t)
                      ? jobProgressDetail(scanJob, t)
                      : t("setupScanWaiting")}
                  </p>
                </div>
              </div>
              {scanFraction != null && (
                <div
                  className="mt-4 h-1.5 overflow-hidden rounded-full bg-foreground/10"
                  aria-hidden
                >
                  <div
                    className="h-full rounded-full bg-primary transition-[width] duration-200"
                    style={{ width: `${Math.round(scanFraction * 100)}%` }}
                  />
                </div>
              )}
            </section>
          )}

          {error && step !== 0 && (
            <InlineAlert
              ref={errorRef}
              id={errorID}
              tone="danger"
              tabIndex={-1}
              className="mt-5 outline-none"
            >
              {error}
            </InlineAlert>
          )}
          <div className="mt-6 flex items-center gap-2">
            {step > firstStep && !bootstrapped && (
              <SecondaryAction onClick={onBack} disabled={busy}>
                {t("setupBack")}
              </SecondaryAction>
            )}
            {step === STEP_LIBRARY && (
              <SecondaryAction onClick={finishSetup} disabled={busy} className="ml-auto">
                {t("setupLibrarySkip")}
              </SecondaryAction>
            )}
            <PrimaryAction
              type="submit"
              disabled={busy}
              className={cn("min-w-[148px]", step !== STEP_LIBRARY && "ml-auto")}
            >
              {busy && <LoaderCircle aria-hidden className="size-4 motion-safe:animate-spin" />}
              {busy ? t("setupWorking") : isLast ? t("setupBrowseReady") : t("setupContinue")}
            </PrimaryAction>
          </div>
        </form>
      </GlassCard>
    </PageShell>
  );
}
