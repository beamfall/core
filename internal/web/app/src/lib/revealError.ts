import type { StringKey } from "@/strings";

/**
 * The calm, fixed copy for a refused unlock of restricted content (ADR-0004).
 * A Profile with no PIN, or a managed Profile, has no reveal path: say so
 * rather than blaming the PIN that was typed (CORE-1608).
 */
export function revealErrorKey(err: unknown): StringKey {
  const message = err instanceof Error ? err.message.toLowerCase() : "";
  if (message.includes("throttled")) return "tooManyAttempts";
  if (message.includes("no reveal path")) return "revealNoPin";
  return "pinIncorrect";
}
