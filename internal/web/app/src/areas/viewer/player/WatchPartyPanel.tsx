import { Check, Copy, Minus, Plus, RotateCcw, Users } from "lucide-react";
import { type FormEvent, type ReactNode, useEffect, useId, useState } from "react";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { useT } from "@/lib/i18n";
import { formatClockTime } from "../lib/transport";
import {
  DISPLAY_TRIM_STEP_MS,
  MAX_DISPLAY_TRIM_MS,
  setDisplayTrimMS,
  useDisplayTrimMS,
} from "./displayTrim";
import type { WatchPartyPlayback } from "./useWatchParty";
import {
  clearWatchPartyNotice,
  decidePartyRequest,
  endParty,
  followLeadParty,
  inviteToParty,
  issuePartyJoinCode,
  joinWatchPartyWithCode,
  normalizeWatchPartyCode,
  revokePartyJoinCode,
  useWatchPartyState,
  type WatchPartyRequest,
  type WatchPartyState,
} from "./watchPartyStore";
import { driftLevel, followerDriftLevel } from "./watchPartySync";

// The player bar's Watch Party control (CORE-1677): start a party from the
// title playing, invite a household Profile by name, see who is in it, leave.
// A host can also end it for everyone (CORE-1763), chooses at start whether
// everyone or only the host controls playback, and decides members' requests
// in a host-only party (CORE-1765). A lead party (CORE-2245) is the third
// choice at start: this screen plays the sound and the others follow it. Its
// lead sees how many screens follow; a follower sees whom it follows and sets
// this screen's display delay.

/** Who controls a party started here: everyone, the host, or this screen as the lead. */
type PartyControl = "relaxed" | "host" | "lead";

/** How many screens follow the lead: every member but the lead itself. */
function followerCount(party: WatchPartyState): number {
  return Math.max(0, party.members.length - 1);
}

/** How long a hand-off or end notice stays on the stage. */
const NOTICE_MS = 6000;

export function WatchPartyPanel({
  party,
  open,
  onOpenChange,
  onStart,
  onLeave,
  onJoinedMedia,
}: {
  party: WatchPartyState;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onStart: (relaxed: boolean, lead?: boolean) => Promise<boolean>;
  onLeave: () => void;
  onJoinedMedia?: (mediaID: string) => void;
}) {
  const t = useT();
  const panelID = useId();
  const inputID = useId();
  const joinCodeID = useId();
  const [name, setName] = useState("");
  const [inviting, setInviting] = useState(false);
  const [joinCode, setJoinCode] = useState("");
  const [joiningCode, setJoiningCode] = useState(false);
  const [codeBusy, setCodeBusy] = useState(false);
  const [copiedCode, setCopiedCode] = useState(false);
  const [control, setControl] = useState<PartyControl>("relaxed");
  const active = party.status === "active";
  const busy = party.status === "starting" || party.status === "joining";
  const leading = active && party.lead && party.isHost;
  const following = active && party.lead && !party.isHost;

  useEffect(() => {
    if (!copiedCode) return;
    const timer = setTimeout(() => setCopiedCode(false), 2000);
    return () => clearTimeout(timer);
  }, [copiedCode]);

  useEffect(() => {
    if (!party.joinCode) setCopiedCode(false);
  }, [party.joinCode]);

  function start() {
    if (control === "lead") void onStart(false, true);
    else void onStart(control === "relaxed");
  }

  async function invite(event: FormEvent) {
    event.preventDefault();
    if (!name.trim() || inviting) return;
    setInviting(true);
    if (await inviteToParty(name)) setName("");
    setInviting(false);
  }

  async function joinByCode(event: FormEvent) {
    event.preventDefault();
    const code = normalizeWatchPartyCode(joinCode);
    if (!code || busy || joiningCode) return;
    setJoiningCode(true);
    try {
      const item = await joinWatchPartyWithCode(code);
      if (item) {
        setJoinCode("");
        onJoinedMedia?.(item);
      }
    } finally {
      setJoiningCode(false);
    }
  }

  const error =
    party.error === "home-network"
      ? t("watchPartyHomeNetworkOnly")
      : party.error === "failed"
        ? t("watchPartyFailed", { reason: party.errorDetail })
        : party.error === "leave-failed"
          ? t("watchPartyLeaveError")
          : "";

  const partyLabel =
    active && party.members.length > 0
      ? `${t("watchPartyButton")} · ${party.members.length}`
      : t("watchPartyButton");

  return (
    <div className="relative ml-auto">
      <Button
        variant={active ? "default" : "outline"}
        size={active && party.members.length > 0 ? "sm" : "icon-sm"}
        aria-label={partyLabel}
        title={partyLabel}
        aria-expanded={open}
        aria-controls={panelID}
        onClick={() => onOpenChange(!open)}
      >
        <Users aria-hidden className="size-4" />
        {active && party.members.length > 0 && (
          <span aria-hidden="true" className="tabular-nums">
            {party.members.length}
          </span>
        )}
      </Button>
      {open && (
        <section
          id={panelID}
          aria-label={t("watchPartyButton")}
          className="absolute right-0 top-full mt-2 flex w-[min(20rem,calc(100vw-2rem))] flex-col gap-3 rounded-lg border border-on-scrim/15 bg-[color-mix(in_oklab,var(--on-scrim)_6%,var(--scrim))] p-4 text-sm text-on-scrim shadow-lg"
        >
          {party.status === "starting" && party.partyID && party.error === "leave-failed" ? (
            <Button variant="outline" size="sm" onClick={() => void onLeave()}>
              {t("watchPartyLeave")}
            </Button>
          ) : !active ? (
            <>
              <p className="m-0 text-on-scrim/75">{t("watchPartyIntro")}</p>
              <fieldset className="m-0 flex flex-col gap-1 border-0 p-0">
                <legend className="mb-1 p-0 text-on-scrim/75">{t("watchPartyControl")}</legend>
                {(
                  [
                    { value: "relaxed", label: t("watchPartyRelaxed") },
                    { value: "host", label: t("watchPartyHostOnly") },
                    { value: "lead", label: t("watchPartyLead") },
                  ] as const
                ).map((option) => (
                  <label key={option.value} className="flex items-center gap-2">
                    <input
                      type="radio"
                      name={`${panelID}-control`}
                      checked={control === option.value}
                      disabled={busy}
                      onChange={() => setControl(option.value)}
                    />
                    {option.label}
                  </label>
                ))}
                {control === "lead" && (
                  <p className="m-0 mt-1 text-on-scrim/60">{t("watchPartyLeadHint")}</p>
                )}
              </fieldset>
              <Button size="sm" disabled={busy} onClick={start}>
                {busy ? t("watchPartyStarting") : t("watchPartyStart")}
              </Button>
              <form
                className="flex flex-col gap-1 border-t border-on-scrim/15 pt-3"
                onSubmit={(event) => void joinByCode(event)}
              >
                <label htmlFor={joinCodeID} className="text-on-scrim/75">
                  {t("watchPartyJoinCodeLabel")}
                </label>
                <div className="flex gap-2">
                  <Input
                    id={joinCodeID}
                    value={joinCode}
                    placeholder={t("watchPartyJoinCodePlaceholder")}
                    autoComplete="off"
                    maxLength={7}
                    className="font-mono uppercase tracking-wider"
                    disabled={busy || joiningCode}
                    onChange={(event) => setJoinCode(normalizeWatchPartyCode(event.target.value))}
                  />
                  <Button
                    type="submit"
                    variant="outline"
                    size="sm"
                    disabled={!normalizeWatchPartyCode(joinCode) || busy || joiningCode}
                  >
                    {joiningCode ? t("watchPartyJoining") : t("watchPartyJoinCodeAction")}
                  </Button>
                </div>
              </form>
              {party.leadOffer && !busy && (
                <div className="flex flex-col gap-2 border-t border-on-scrim/15 pt-3">
                  <p className="m-0 text-on-scrim/75">{t("watchPartyFollowOffer")}</p>
                  <Button variant="outline" size="sm" onClick={() => void followLeadParty()}>
                    {t("watchPartyFollow")}
                  </Button>
                </div>
              )}
            </>
          ) : following ? (
            <>
              <div>
                <h2 className="m-0 mb-1 text-xs font-medium uppercase tracking-wide text-on-scrim/60">
                  {leadNameOf(party)
                    ? t("watchPartyFollowing", { name: leadNameOf(party) })
                    : t("watchPartyFollowingLead")}
                </h2>
                <p className="m-0 text-on-scrim/75">{t("watchPartyFollowMuted")}</p>
              </div>
              <DisplayTrimControl />
              <div className="flex gap-2">
                <Button variant="outline" size="sm" onClick={() => void onLeave()}>
                  {t("watchPartyLeave")}
                </Button>
              </div>
            </>
          ) : (
            <>
              {leading && (
                <div data-party-lead>
                  <h2 className="m-0 mb-1 text-xs font-medium uppercase tracking-wide text-on-scrim/60">
                    {t("watchPartyLeading")}
                  </h2>
                  <p className="m-0 text-on-scrim/75">
                    {t("watchPartyFollowerCount", { count: followerCount(party) })}
                  </p>
                </div>
              )}
              <div>
                <h2 className="m-0 mb-1 text-xs font-medium uppercase tracking-wide text-on-scrim/60">
                  {t("watchPartyMembers")}
                </h2>
                <ul className="m-0 flex list-none flex-col gap-1 p-0">
                  {party.members.map((member) => (
                    <li key={member}>{member}</li>
                  ))}
                  {party.invited.map((member) => (
                    <li key={`invited-${member}`} className="text-on-scrim/60">
                      {t("watchPartyInvited", { name: member })}
                    </li>
                  ))}
                </ul>
              </div>
              {party.isHost && (
                <div className="flex flex-col gap-2 border-t border-on-scrim/15 pt-3">
                  <h2 className="m-0 text-xs font-medium uppercase tracking-wide text-on-scrim/60">
                    {t("watchPartyShareCodeHeading")}
                  </h2>
                  {party.joinCode ? (
                    <>
                      <div className="flex items-center justify-between gap-2">
                        <code
                          className="rounded bg-on-scrim/10 px-2 py-1 font-mono text-sm font-semibold tracking-widest text-on-scrim"
                          data-party-join-code={party.joinCode}
                        >
                          {party.joinCode}
                        </code>
                        <Button
                          type="button"
                          variant="outline"
                          size="sm"
                          onClick={() => {
                            void navigator.clipboard?.writeText(party.joinCode).catch(() => {});
                            setCopiedCode(true);
                          }}
                        >
                          {copiedCode ? (
                            <Check aria-hidden className="size-3.5" />
                          ) : (
                            <Copy aria-hidden className="size-3.5" />
                          )}
                          {copiedCode ? t("watchPartyJoinCodeCopied") : t("watchPartyJoinCodeCopy")}
                        </Button>
                      </div>
                      <div className="flex gap-2">
                        <Button
                          type="button"
                          variant="outline"
                          size="sm"
                          disabled={codeBusy}
                          onClick={() => {
                            setCodeBusy(true);
                            void issuePartyJoinCode().finally(() => setCodeBusy(false));
                          }}
                        >
                          {t("watchPartyJoinCodeRotate")}
                        </Button>
                        <Button
                          type="button"
                          variant="outline"
                          size="sm"
                          disabled={codeBusy}
                          onClick={() => {
                            setCodeBusy(true);
                            void revokePartyJoinCode().finally(() => setCodeBusy(false));
                          }}
                        >
                          {t("watchPartyJoinCodeRevoke")}
                        </Button>
                      </div>
                    </>
                  ) : (
                    <Button
                      type="button"
                      variant="outline"
                      size="sm"
                      disabled={codeBusy}
                      onClick={() => {
                        setCodeBusy(true);
                        void issuePartyJoinCode().finally(() => setCodeBusy(false));
                      }}
                    >
                      {t("watchPartyJoinCodeCreate")}
                    </Button>
                  )}
                </div>
              )}
              {party.isHost && party.requests.length > 0 && (
                <PartyRequests requests={party.requests} />
              )}
              <form className="flex flex-col gap-1" onSubmit={(event) => void invite(event)}>
                <label htmlFor={inputID} className="text-on-scrim/75">
                  {t("watchPartyInviteLabel")}
                </label>
                <div className="flex gap-2">
                  <Input
                    id={inputID}
                    value={name}
                    placeholder={t("watchPartyInvitePlaceholder")}
                    autoComplete="off"
                    onChange={(event) => setName(event.target.value)}
                  />
                  <Button type="submit" size="sm" disabled={!name.trim() || inviting}>
                    {t("watchPartyInvite")}
                  </Button>
                </div>
              </form>
              <div className="flex gap-2">
                <Button variant="outline" size="sm" onClick={() => void onLeave()}>
                  {t("watchPartyLeave")}
                </Button>
                {party.isHost && (
                  <Button variant="outline" size="sm" onClick={() => void endParty()}>
                    {t("watchPartyEnd")}
                  </Button>
                )}
              </div>
            </>
          )}
          {error && (
            <p className="m-0 text-[var(--state-danger)]" role="alert">
              {error}
            </p>
          )}
        </section>
      )}
    </div>
  );
}

// The wire names a party's members, not which of them leads. When every
// member carries one name (screens of one Profile), that is the lead's name.
function leadNameOf(party: WatchPartyState): string {
  const names = new Set(party.members);
  return names.size === 1 ? (party.members[0] ?? "") : "";
}

/** "+20 ms", "0 ms", "−10 ms": this screen's display delay trim. */
export function formatDisplayTrim(trimMS: number): string {
  return trimMS === 0 ? "0 ms" : formatDrift(trimMS);
}

/**
 * This screen's display delay, stepped 10 ms at a time with a reset. A control
 * at its limit stays focusable (aria-disabled), so stepping to the end of the
 * range never drops keyboard focus.
 */
function DisplayTrimControl() {
  const t = useT();
  const hintID = useId();
  const trim = useDisplayTrimMS();
  const step = (label: string, disabled: boolean, to: number, icon: ReactNode) => (
    <Button
      type="button"
      variant="outline"
      size="icon-sm"
      aria-label={label}
      aria-disabled={disabled || undefined}
      className="aria-disabled:cursor-default aria-disabled:opacity-50"
      onClick={disabled ? undefined : () => setDisplayTrimMS(to)}
    >
      {icon}
    </Button>
  );
  return (
    <fieldset className="m-0 flex flex-col gap-1 border-0 p-0" aria-describedby={hintID}>
      <legend className="mb-1 p-0 text-on-scrim/75">{t("watchPartyTrimLabel")}</legend>
      <div className="flex items-center gap-1.5">
        {step(
          t("watchPartyTrimLess"),
          trim <= -MAX_DISPLAY_TRIM_MS,
          trim - DISPLAY_TRIM_STEP_MS,
          <Minus aria-hidden />,
        )}
        <output
          className="min-w-[4.5rem] text-center text-sm font-medium tabular-nums"
          aria-live="polite"
          data-display-trim={trim}
        >
          {formatDisplayTrim(trim)}
        </output>
        {step(
          t("watchPartyTrimMore"),
          trim >= MAX_DISPLAY_TRIM_MS,
          trim + DISPLAY_TRIM_STEP_MS,
          <Plus aria-hidden />,
        )}
        {step(t("reset"), trim === 0, 0, <RotateCcw aria-hidden />)}
      </div>
      <p id={hintID} className="m-0 text-xs text-on-scrim/60">
        {t("watchPartyTrimHint")}
      </p>
    </fieldset>
  );
}

/** The host's pending member requests, each with Approve and Decline. */
function PartyRequests({ requests }: { requests: WatchPartyRequest[] }) {
  const t = useT();
  return (
    <div>
      <h2 className="m-0 mb-1 text-xs font-medium uppercase tracking-wide text-on-scrim/60">
        {t("watchPartyRequests")}
      </h2>
      <ul className="m-0 flex list-none flex-col gap-2 p-0">
        {requests.map((request) => {
          const vars = { name: request.from, position: formatClockTime(request.positionMS / 1000) };
          return (
            <li key={request.id} className="flex flex-col gap-1" data-party-request={request.id}>
              <span>
                {request.paused
                  ? t("watchPartyRequestPause", vars)
                  : t("watchPartyRequestPlay", vars)}
              </span>
              <div className="flex gap-2">
                <Button size="sm" onClick={() => void decidePartyRequest(request.id, true)}>
                  {t("watchPartyApprove")}
                </Button>
                <Button
                  variant="outline"
                  size="sm"
                  onClick={() => void decidePartyRequest(request.id, false)}
                >
                  {t("watchPartyDecline")}
                </Button>
              </div>
            </li>
          );
        })}
      </ul>
    </div>
  );
}

/** Formats a drift as a signed duration, for example "+120 ms" or "−1.2 s". */
export function formatDrift(driftMS: number): string {
  const sign = driftMS < 0 ? "−" : "+";
  const magnitude = Math.abs(driftMS);
  return magnitude >= 1000
    ? `${sign}${(magnitude / 1000).toFixed(1)} s`
    : `${sign}${Math.round(magnitude)} ms`;
}

/** The stage's sync indicator: how far this player is from the party timeline. */
export function WatchPartySyncIndicator({
  playback,
  driftMS,
  needsTap,
  onResume,
}: {
  playback: WatchPartyPlayback;
  driftMS: number | null;
  needsTap: boolean;
  onResume: () => void;
}) {
  const t = useT();
  const party = useWatchPartyState();
  useEffect(() => {
    if (!party.notice) return;
    const timer = setTimeout(clearWatchPartyNotice, NOTICE_MS);
    return () => clearTimeout(timer);
  }, [party.notice]);
  if (playback !== "off" && needsTap) {
    return (
      <div className="absolute right-4 top-16 z-20">
        <Button size="sm" onClick={onResume}>
          {t("watchPartyTapToJoin")}
        </Button>
      </div>
    );
  }
  if (party.notice) {
    const name = party.noticeName;
    const label =
      party.notice === "ended"
        ? t("watchPartyEnded", { name })
        : party.isHost
          ? t("watchPartyYouHost")
          : t("watchPartyHandedOff", { name });
    return (
      <p
        className="pointer-events-none absolute right-4 top-16 z-20 m-0 rounded-md bg-scrim/70 px-3 py-1 text-sm text-on-scrim"
        role="status"
        data-party-notice={party.notice}
      >
        {label}
      </p>
    );
  }
  if (playback === "off") return null;
  let label: string;
  let level = "in-sync";
  if (party.lead && party.isHost) {
    // The lead is the timeline: it shows how many screens follow it.
    label = t("watchPartyFollowerCount", { count: followerCount(party) });
  } else if (playback === "waiting") label = t("watchPartyWaiting");
  else if (playback === "paused") label = t("watchPartyPausedForAll");
  else {
    level = party.lead ? followerDriftLevel(driftMS ?? 0) : driftLevel(driftMS ?? 0);
    const drift = formatDrift(driftMS ?? 0);
    label =
      level === "in-sync"
        ? t("watchPartyInSync")
        : level === "adjusting"
          ? t("watchPartyAdjusting", { drift })
          : t("watchPartyResyncing", { drift });
  }
  const dot =
    level === "in-sync"
      ? "bg-[var(--state-direct)]"
      : level === "adjusting"
        ? "bg-[var(--state-warning)]"
        : "bg-[var(--state-danger)]";
  return (
    <p
      className="pointer-events-none absolute right-4 top-16 z-20 m-0 flex items-center gap-2 rounded-md bg-scrim/70 px-3 py-1 text-sm text-on-scrim"
      role="status"
      data-drift-level={level}
    >
      <span className="sr-only">{t("watchPartySyncStatus")}: </span>
      <span aria-hidden className={`inline-block size-2 rounded-full ${dot}`} />
      {label}
    </p>
  );
}
