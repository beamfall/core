import { getExpectedProfile } from "@/lib/api";
import type { CapabilityProfile } from "./capabilityProfile";

// The quality step the viewer last picked (CORE-1971, Plex parity), kept per
// Profile on this device (CORE-3714): another Profile in the same browser keeps
// its own step. It is a convenience: a blocked or cleared store means Auto. The
// step is kept as the rendition id the menu marks and the bandwidth sent as
// capabilityProfile.maxStreamingBitrate, so the server caps every later
// playback at that step, never above an admin cap.
//
// A step stored before CORE-3714 has no Profile: it stays in effect until a
// Profile picks again, and that pick replaces it.
const QUALITY_CHOICE_KEY = "beamfall.quality";

function choiceKey(): string {
  const profileID = getExpectedProfile();
  return profileID ? `${QUALITY_CHOICE_KEY}.${profileID}` : QUALITY_CHOICE_KEY;
}

export interface QualityChoice {
  id: string;
  maxBitrate: number;
}

function validChoice(value: unknown): QualityChoice | null {
  if (!value || typeof value !== "object") return null;
  const { id, maxBitrate } = value as Partial<QualityChoice>;
  if (typeof id !== "string" || !id) return null;
  if (typeof maxBitrate !== "number" || !Number.isSafeInteger(maxBitrate) || maxBitrate <= 0) {
    return null;
  }
  return { id, maxBitrate };
}

export function readQualityChoice(): QualityChoice | null {
  try {
    const key = choiceKey();
    const raw =
      window.localStorage.getItem(key) ??
      (key === QUALITY_CHOICE_KEY ? null : window.localStorage.getItem(QUALITY_CHOICE_KEY));
    return raw ? validChoice(JSON.parse(raw)) : null;
  } catch {
    return null;
  }
}

/** Remember a step for this tab's Profile, or forget it (Auto) when choice is null. */
export function writeQualityChoice(choice: QualityChoice | null): void {
  try {
    const key = choiceKey();
    const valid = validChoice(choice);
    if (valid) window.localStorage.setItem(key, JSON.stringify(valid));
    else window.localStorage.removeItem(key);
    // The pick replaces a step stored before steps were kept per Profile.
    if (key !== QUALITY_CHOICE_KEY) window.localStorage.removeItem(QUALITY_CHOICE_KEY);
  } catch {
    // Remembering the choice is optional.
  }
}

/** The profile with the remembered step's ceiling, or unchanged under Auto. */
export function withQualityCeiling(profile: CapabilityProfile): CapabilityProfile {
  const choice = readQualityChoice();
  return choice ? { ...profile, maxStreamingBitrate: choice.maxBitrate } : profile;
}
