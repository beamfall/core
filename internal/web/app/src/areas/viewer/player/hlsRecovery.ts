// Recovery policy for fatal hls.js errors (ADR-0010, ADR-0084). A fatal
// NETWORK_ERROR is retried in place with capped exponential backoff; a fatal
// MEDIA_ERROR gets one plain recoverMediaError() and then one
// swapAudioCodec()+recoverMediaError(); anything past the budget (or any other
// fatal type) destroys the instance. The budget resets once a fragment buffers
// past the furthest point reached, so "consecutive" means without intervening
// forward progress (re-buffering the same fragment is not progress).

// String values of Hls.ErrorTypes, inlined so this module stays free of the
// hls.js runtime (hlsRecovery.test.ts pins them to the real enum).
export const HLS_NETWORK_ERROR = "networkError";
// hls.js ErrorDetails.FRAG_LOAD_ERROR: a media segment request failed.
export const HLS_FRAG_LOAD_ERROR = "fragLoadError";
export const HLS_MEDIA_ERROR = "mediaError";
// hls.js ErrorDetails for a master/media playlist that failed to load or parse.
// startLoad() does not re-request these, so recovery reloads the source.
export const HLS_MANIFEST_ERROR_DETAILS: readonly string[] = [
  "manifestLoadError",
  "manifestLoadTimeOut",
  "manifestParsingError",
];

export function isManifestError(details: unknown): boolean {
  return typeof details === "string" && HLS_MANIFEST_ERROR_DETAILS.includes(details);
}

// After a recovery re-arms loading, no fragment buffering and no playhead
// movement for this long counts as a failed attempt and spends budget.
export const NO_PROGRESS_DEADLINE_MS = 15_000;
// The media budget refills only once playback has run this long since the last
// media recovery, so a decode fault that recurs after re-buffering still
// reaches the codec swap and then destroy.
export const MEDIA_BUDGET_RESET_MS = 30_000;

export const NETWORK_RETRY_DELAYS_MS = [1000, 2000, 4000] as const;
export const MEDIA_RECOVERY_ATTEMPTS = 2;

export interface RecoveryBudget {
  network: number;
  media: number;
}

export type RecoveryStep =
  | { kind: "network"; delayMs: number }
  | { kind: "media"; swapAudioCodec: boolean }
  | { kind: "destroy" };

export function freshRecoveryBudget(): RecoveryBudget {
  return { network: 0, media: 0 };
}

export function resetRecoveryBudget(budget: RecoveryBudget): void {
  budget.network = 0;
  budget.media = 0;
}

export function resetNetworkBudget(budget: RecoveryBudget): void {
  budget.network = 0;
}

// Consumes one attempt from the budget and names the step to take for it.
export function nextRecoveryStep(budget: RecoveryBudget, errorType: unknown): RecoveryStep {
  if (errorType === HLS_NETWORK_ERROR) return nextNetworkStep(budget);
  if (errorType === HLS_MEDIA_ERROR) return nextMediaStep(budget);
  return { kind: "destroy" };
}

function nextNetworkStep(budget: RecoveryBudget): RecoveryStep {
  const delayMs = NETWORK_RETRY_DELAYS_MS[budget.network];
  if (delayMs === undefined) return { kind: "destroy" };
  budget.network += 1;
  return { kind: "network", delayMs };
}

function nextMediaStep(budget: RecoveryBudget): RecoveryStep {
  if (budget.media >= MEDIA_RECOVERY_ATTEMPTS) return { kind: "destroy" };
  const swapAudioCodec = budget.media === 1;
  budget.media += 1;
  return { kind: "media", swapAudioCodec };
}
