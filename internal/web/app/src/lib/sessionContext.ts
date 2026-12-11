import { createContext, useContext } from "react";
import type { NavigationManifest } from "@/lib/graphql/types";
import type { SessionState } from "./session";

/**
 * The SessionProvider's context. It lives apart from session.tsx so a
 * component can read the manifest through {@link useManifest} without
 * depending on the session module itself.
 */
export const SessionContext = createContext<SessionState | null>(null);

/**
 * The loaded navigation manifest, or null before it loads or when no
 * SessionProvider is mounted.
 */
export function useManifest(): NavigationManifest | null {
  return useContext(SessionContext)?.manifest ?? null;
}
