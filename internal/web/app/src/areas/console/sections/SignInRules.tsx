import { useEffect, useState } from "react";
import { ControlRow, ErrorState, Fieldset } from "@/components/beamfall/workbench";
import { Button } from "@/components/ui/button";
import { NativeSelect } from "@/components/ui/select";
import { Switch } from "@/components/ui/switch";
import { fetchConsoleConfig, setConsoleConfig } from "@/lib/graphql";
import { useT } from "@/lib/i18n";
import { Section } from "../Section";
import { useAsync } from "../useAsync";

// How devices join and how long they stay signed in, on Profiles & access
// (CORE-5036). Both are set once and rarely, so each folds behind its status.
export function SignInRules() {
  return (
    <>
      <ViewerAccessConfig />
      <SessionsConfig />
    </>
  );
}

// The Viewer pairing-code switch (CORE-0393) and the LAN Viewer auto-join
// switch (CORE-2067), Normal controls saved on toggle. The section heading
// already names the group, so the legend is for assistive tech only.
function ViewerAccessConfig() {
  const t = useT();
  const { data, failed, loading, refresh, mutate } = useAsync(fetchConsoleConfig);
  const [saveFailed, setSaveFailed] = useState(false);

  const [saving, setSaving] = useState(false);
  // Only Core can say the window has closed. Local clock skew must
  // never take away the administrator's End setup action.
  const until = Date.parse(data?.lanViewerSetupUntil ?? "");
  const active = Number.isFinite(until);
  // A lost start reply followed by a failed read leaves a stale, closed
  // snapshot. Ending setup is idempotent, so keep that action available.
  const offerEnd = active || (!!data && (loading || failed));
  useEffect(() => {
    if (!offerEnd || saving || loading) return;
    const remaining = until - Date.now();
    const delay = remaining > 0 ? Math.min(remaining, 60_000) : 30_000;
    const timer = window.setTimeout(() => void refresh(), delay);
    return () => window.clearTimeout(timer);
  }, [offerEnd, until, saving, loading, refresh]);

  async function save(patch: {
    viewerPairingCodesDisabled?: boolean;
    lanViewerAutoJoin?: boolean;
    lanViewerSetup?: boolean;
  }) {
    setSaving(true);
    setSaveFailed(false);
    try {
      mutate(await setConsoleConfig(patch));
    } catch {
      setSaveFailed(true);
      if (patch.lanViewerSetup !== undefined) await refresh();
    } finally {
      setSaving(false);
    }
  }

  const state = (on: boolean) => t(on ? "foldOn" : "foldOff");

  return (
    <Section
      heading="signInJoinHeading"
      collapsible
      defaultOpen={failed || saveFailed}
      status={
        failed
          ? undefined
          : active
            ? t("viewerSetupStatus", {
                time: new Date(until).toLocaleTimeString([], {
                  hour: "numeric",
                  minute: "2-digit",
                }),
              })
            : data
              ? t("signInJoinStatus", {
                  codes: state(!data.viewerPairingCodesDisabled),
                  network: state(data.lanViewerAutoJoin ?? false),
                })
              : undefined
      }
    >
      {failed && <ErrorState message="consoleConfigUnavailable" onRetry={() => void refresh()} />}
      {(!failed || offerEnd) && (
        <Fieldset title="signInJoinHeading" hideTitle>
          <ControlRow
            label="viewerPairingCodesAllowed"
            setting="console.config.pairingCodes"
            help="viewerPairingCodesAllowedHelp"
            control={
              <Switch
                aria-label={t("viewerPairingCodesAllowed")}
                checked={data ? !data.viewerPairingCodesDisabled : false}
                disabled={!data || saving || offerEnd}
                onCheckedChange={(v) => void save({ viewerPairingCodesDisabled: !v })}
              />
            }
          />
          {!data?.lanViewerAutoJoin && !data?.viewerPairingCodesDisabled && (
            <ControlRow
              label="viewerSetup"
              help="viewerSetupHelp"
              control={
                <Button
                  type="button"
                  disabled={!data || saving}
                  onClick={() => void save({ lanViewerSetup: !offerEnd })}
                >
                  {t(offerEnd ? "viewerSetupEnd" : "viewerSetupStart")}
                </Button>
              }
            />
          )}
          <ControlRow
            label="lanViewerAutoJoin"
            setting="console.config.lanViewerAutoJoin"
            help={active ? undefined : "lanViewerAutoJoinHelp"}
            control={
              <Switch
                aria-label={t("lanViewerAutoJoin")}
                checked={data?.lanViewerAutoJoin ?? false}
                disabled={!data || saving || offerEnd}
                onCheckedChange={(v) => void save({ lanViewerAutoJoin: v })}
              />
            }
          />
          {saveFailed ? (
            <p role="alert" className="text-sm text-destructive">
              {t("curationSaveFailed")}
            </p>
          ) : null}
        </Fieldset>
      )}
    </Section>
  );
}

// 0 is the server's "never expires" value for both lifetimes.
const SESSION_DAY_CHOICES = [7, 30, 90, 365, 0];
const ADMIN_MINUTE_CHOICES = [15, 60, 480, 1440, 10080, 0];

// The saved value always appears as a choice, so a lifetime set through the
// API to something off the list is shown instead of being silently replaced.
function withSaved(choices: number[], saved: number): number[] {
  if (choices.includes(saved)) return choices;
  const timed = [...choices.filter((choice) => choice !== 0), saved].sort((a, b) => a - b);
  return [...timed, 0];
}

// Session lifetimes (CORE-2303): how long a device stays signed in and how
// long the Console stays unlocked. Saved on change; both offer Never expire.
function SessionsConfig() {
  const t = useT();
  const { data, failed, setData } = useAsync(fetchConsoleConfig);
  const [saveFailed, setSaveFailed] = useState(false);

  async function save(patch: { sessionLifetimeDays?: number; adminSessionMinutes?: number }) {
    setSaveFailed(false);
    try {
      setData(await setConsoleConfig(patch));
    } catch {
      setSaveFailed(true);
    }
  }

  function minutesLabel(minutes: number): string {
    if (minutes % 1440 === 0) return t("sessionLengthDays", { count: minutes / 1440 });
    if (minutes % 60 === 0) return t("sessionLengthHours", { count: minutes / 60 });
    return t("sessionLengthMinutes", { count: minutes });
  }

  const days = data?.sessionLifetimeDays ?? 30;
  const minutes = data?.adminSessionMinutes ?? 15;

  const length = (value: number, label: string) => (value === 0 ? t("sessionNeverExpire") : label);

  return (
    <Section
      heading="sessionsHeading"
      collapsible
      defaultOpen={failed || saveFailed}
      status={
        data
          ? t("foldSessionLengths", {
              signedIn: length(days, t("sessionLengthDays", { count: days })),
              unlocked: length(minutes, minutesLabel(minutes)),
            })
          : undefined
      }
    >
      {failed ? (
        <ErrorState message="consoleConfigUnavailable" />
      ) : (
        <Fieldset title="sessionsHeading" hideTitle>
          <ControlRow
            label="sessionLifetimeLabel"
            setting="console.config.sessionLifetime"
            help="sessionLifetimeHelp"
            control={
              <NativeSelect
                aria-label={t("sessionLifetimeLabel")}
                size="default"
                value={String(days)}
                disabled={!data}
                onChange={(event) => void save({ sessionLifetimeDays: Number(event.target.value) })}
              >
                {withSaved(SESSION_DAY_CHOICES, days).map((choice) => (
                  <option key={choice} value={choice}>
                    {choice === 0
                      ? t("sessionNeverExpire")
                      : t("sessionLengthDays", { count: choice })}
                  </option>
                ))}
              </NativeSelect>
            }
          />
          <ControlRow
            label="adminSessionLengthLabel"
            setting="console.config.adminSession"
            help="adminSessionLengthHelp"
            control={
              <NativeSelect
                aria-label={t("adminSessionLengthLabel")}
                size="default"
                value={String(minutes)}
                disabled={!data}
                onChange={(event) => void save({ adminSessionMinutes: Number(event.target.value) })}
              >
                {withSaved(ADMIN_MINUTE_CHOICES, minutes).map((choice) => (
                  <option key={choice} value={choice}>
                    {choice === 0 ? t("sessionNeverExpire") : minutesLabel(choice)}
                  </option>
                ))}
              </NativeSelect>
            }
          />
          <p className="text-sm text-muted-foreground">{t("sessionNeverExpireWarning")}</p>
          {saveFailed ? (
            <p role="alert" className="text-sm text-destructive">
              {t("couldNotSaveSessionLength")}
            </p>
          ) : null}
        </Fieldset>
      )}
    </Section>
  );
}
