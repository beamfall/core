// Auth / enrollment operations: the Admin Session GraphQL verbs and the
// non-GraphQL REST enrollment surfaces (device enroll, browser→MANAGER
// promotion, logout, manager-gated pairing-code minting). The REST calls ride
// the same CSRF + same-origin-cookie boundary as the GraphQL client
// (internal/web/static/app.js, internal/web/server.go routes).
//
// GraphQL operation strings are copied VERBATIM from app.js (contract-tested
// server-side). The REST helpers build on the foundation client's postJSON,
// which throws ApiError (carrying .status) on a non-2xx response — callers
// inspect that status the way the vanilla app inspects response.status.

import { getJSON, graphql, postJSON, postKeepalive, type SignInSecurityMode } from "@/lib/api";
import { rebindCompatibility } from "@/lib/compat";
import type { AdminSessionInfo } from "./types";

/**
 * Outcome of the compatibility rebind that follows a successful credential
 * step. The credential (pairing code, admin password) is CONSUMED server-side
 * the moment the server accepts it, so a handshake failure afterwards must
 * never read as a credential failure: callers commit the success (redirect /
 * unlock) and surface "rebind-failed" as its own recoverable notice. The next
 * full load re-runs the handshake through the session spine regardless.
 */
export type RebindOutcome = "bound" | "rebind-failed";

async function settleRebind(): Promise<RebindOutcome> {
  try {
    await rebindCompatibility();
    return "bound";
  } catch {
    return "rebind-failed";
  }
}

// --- Admin Session (GraphQL) ----------------------------------------------

const ADMIN_SESSION_QUERY = "query AdminSession { adminSession { active expiresAt } }";

/** AdminSession — whether an Admin Session is currently active. */
export async function fetchAdminSession(signal?: AbortSignal): Promise<AdminSessionInfo> {
  const data = await graphql<{ adminSession: AdminSessionInfo }>(ADMIN_SESSION_QUERY, {}, signal);
  return data.adminSession;
}

const VERIFY_ADMIN_SESSION_MUTATION =
  "mutation VerifyAdminSession($password: String!, $createFirst: Boolean) { verifyAdminSession(password: $password, createFirst: $createFirst) { active expiresAt } }";

/** An accepted admin credential plus the outcome of the handshake after it. */
export interface VerifiedAdminSession extends AdminSessionInfo {
  /** Absent only in fixtures that predate the split; callers read it as bound. */
  rebind?: RebindOutcome;
}

/**
 * VerifyAdminSession — open an Admin Session with the admin password. Rejects
 * only when the credential step itself fails; `rebind` reports the handshake
 * that follows, which the caller surfaces separately (the session is live).
 *
 * `createFirst` (CORE-1132) asks the server to choose `password` as the admin
 * password when none exists yet; it never replaces one and is otherwise an
 * ordinary unlock. Only the Console gate's set-password step passes it.
 */
export async function verifyAdminSession(
  password: string,
  signal?: AbortSignal,
  createFirst?: boolean,
): Promise<VerifiedAdminSession> {
  const data = await graphql<{ verifyAdminSession: AdminSessionInfo }>(
    VERIFY_ADMIN_SESSION_MUTATION,
    createFirst ? { password, createFirst: true } : { password },
    signal,
  );
  const info = data.verifyAdminSession;
  const rebind = info.active ? await settleRebind() : "bound";
  return { ...info, rebind };
}

const END_ADMIN_SESSION_MUTATION = "mutation EndAdminSession { endAdminSession { active } }";

/** EndAdminSession — close the active Admin Session. */
export async function endAdminSession(signal?: AbortSignal): Promise<AdminSessionInfo> {
  const data = await graphql<{ endAdminSession: AdminSessionInfo }>(
    END_ADMIN_SESSION_MUTATION,
    {},
    signal,
  );
  await rebindCompatibility();
  return data.endAdminSession;
}

// --- Enrollment + pairing (REST: internal/web/server.go) ------------------

/**
 * Enroll this browser as a device with a pairing code (POST /api/web/enroll).
 * Resolves with the rebind outcome once the server accepts the code (the code
 * is consumed and the cookies are set at that point); rejects with an ApiError
 * (`.status` 401 = invalid code) only when the enrollment itself fails — the
 * same status the vanilla app branches on.
 */
export async function enroll(code: string, deviceName: string): Promise<RebindOutcome> {
  await postJSON("/api/web/enroll", { code, deviceName });
  return settleRebind();
}

/**
 * Browser→MANAGER promotion: redeem a manager pairing code for this
 * already-enrolled device (POST /api/web/promote). Cookies are untouched — the
 * role changes server-side. Rejects with an ApiError (`.status` 401 = invalid
 * code, 403 = not a manager code) on failure.
 */
export async function promote(code: string, signal?: AbortSignal): Promise<void> {
  await postJSON("/api/web/promote", { code }, signal);
  await rebindCompatibility();
}

/**
 * Renew a lapsed session from this browser's device-secret cookies
 * (POST /api/web/session/renew). Resolves true when the server issued a new
 * session (the compatibility binding is then refreshed, best effort) and
 * false on any refusal, so a caller can fall back to the enroll screen.
 */
export async function renewSession(signal?: AbortSignal): Promise<boolean> {
  try {
    await postJSON("/api/web/session/renew", {}, signal);
  } catch {
    return false;
  }
  await settleRebind();
  return true;
}

/**
 * Sign this browser in with the server admin password
 * (POST /api/web/admin-signin). The server enrolls it as a manager device on
 * the owner profile and sets the cookies. Rejects with an ApiError (`.status`
 * 401 = sign-in failed, 429 = throttled, 403 = needs HTTPS or the local
 * network) when the sign-in itself fails.
 */
export async function adminSignIn(password: string, deviceName: string): Promise<RebindOutcome> {
  await postJSON("/api/web/admin-signin", { password, deviceName });
  return settleRebind();
}

/**
 * Switch the sign-in security mode (POST /api/web/signin-security, CORE-1110).
 * Needs a MANAGER device and the admin password in the same request. Rejects
 * with an ApiError (`.status` 401 = wrong password, 403 = not a manager,
 * 429 = throttled) on failure.
 */
export async function setSignInSecurityMode(
  mode: SignInSecurityMode,
  adminPassword: string,
): Promise<SignInSecurityMode> {
  const data = await postJSON<{ securityMode?: string }>("/api/web/signin-security", {
    mode,
    adminPassword,
  });
  return data.securityMode === "strict" ? "strict" : "home";
}

/** Sign out: drop the session cookie (POST /api/web/logout). */
export async function logout(): Promise<void> {
  await postJSON("/api/web/logout", {});
}

/** The minted pairing-code payload (POST /api/pairing-codes response). */
export interface PairingCode {
  code: string;
  expiresAt: string;
}

/**
 * Mint a pairing code (POST /api/pairing-codes). The same REST endpoint the
 * Manager apps use; minting is manager-gated server-side. `deviceRole` is the
 * role the code enrolls ("viewer" or "manager").
 */
export async function mintPairingCode(deviceRole: string): Promise<PairingCode> {
  return postJSON<PairingCode>("/api/pairing-codes", { deviceRole });
}

// --- Device-initiated pairing requests (CORE-0317, CORE-2064) ---------------

/** A device that tapped this server and is waiting for an admin to approve it.
 * `deviceName` and `platform` are chosen by the requesting device: untrusted
 * text, rendered as text only. */
export interface PairingRequest {
  code: string;
  deviceName: string;
  platform: string;
  requestedRole: string;
  /** True when the request came from the local network. */
  lan: boolean;
  requestedAt: string;
  expiresAt: string;
}

/** The pending requests (GET /api/pairing-requests, admin session). Rejects
 * with an ApiError: 401/403 = not an admin session, 404 = a server without
 * device-initiated pairing. */
export async function fetchPairingRequests(signal?: AbortSignal): Promise<PairingRequest[]> {
  const data = await getJSON<{ requests?: PairingRequest[] | null }>("/api/pairing-requests", {
    signal,
  });
  return data.requests ?? [];
}

/** A pending request this browser made (POST /api/pairing-requests, CORE-2070).
 * `requestSecret` is the browser's private handle on it: keep it in memory
 * only, never in storage, a URL or a log. */
export interface JoinRequest {
  autoApproved?: boolean;
  code: string;
  requestSecret: string;
  expiresAt: string;
  /** How long the code lasts from the moment the server answered. The browser
   * times the code by this, not by comparing `expiresAt` with its own clock. */
  expiresInSeconds: number;
  pollIntervalSeconds: number;
}

/** Ask the server to let this browser join as a viewer. Rejects with an
 * ApiError: 404 = a server without device-initiated pairing, 429 = throttled,
 * 401 = the server is not taking requests (remote enrollment or Viewer codes off). */
export async function requestToJoin(
  deviceName: string,
  signal?: AbortSignal,
): Promise<JoinRequest> {
  return postJSON<JoinRequest>(
    "/api/pairing-requests",
    { deviceName, platform: "web", requestedRole: "viewer" },
    signal,
  );
}

/** Replace a pending request's code and secret
 * (POST /api/pairing-requests/regenerate). 401 = expired or already decided. */
export async function regenerateJoinRequest(
  requestSecret: string,
  signal?: AbortSignal,
): Promise<JoinRequest> {
  return postJSON<JoinRequest>("/api/pairing-requests/regenerate", { requestSecret }, signal);
}

/** Withdraw a pending request this browser no longer wants
 * (POST /api/pairing-requests/cancel), so it does not wait out its lifetime in
 * the administrator's list. Fire-and-forget and keepalive, so it survives the
 * page going away; the server's expiry covers a request that never arrives. */
export function cancelJoinRequest(requestSecret: string): void {
  postKeepalive("/api/pairing-requests/cancel", { requestSecret });
}

export type JoinPoll =
  { status: "pending" } | { status: "denied" } | { status: "approved"; rebind: RebindOutcome };

/** Poll a pending request (POST /api/pairing-requests/poll). The CSRF header
 * postJSON sends makes it a browser poll: on approval the server sets the same
 * credential cookies /api/web/enroll sets, so the browser is bound exactly as
 * typed enrollment binds it, and the compatibility rebind follows. The body's
 * enrollment is never read. Rejects with an ApiError: 401 = expired or spent,
 * 429 = throttled. */
export async function pollJoinRequest(
  requestSecret: string,
  signal?: AbortSignal,
): Promise<JoinPoll> {
  const data = await postJSON<{ status?: string }>(
    "/api/pairing-requests/poll",
    { requestSecret },
    signal,
  );
  if (data.status === "approved") return { status: "approved", rebind: await settleRebind() };
  if (data.status === "denied") return { status: "denied" };
  return { status: "pending" };
}

/** Approve (POST /api/pairing-requests/approve) or deny (.../deny) one pending
 * request. An approval that names no `deviceRole` grants Viewer, whatever the
 * device asked for; manager is granted only when named here.
 * Rejects with an ApiError; 404 = the request is gone or expired. */
export async function decidePairingRequest(
  decision: "approve" | "deny",
  code: string,
  options: { profileID?: string; deviceRole?: string } = {},
): Promise<void> {
  await postJSON(`/api/pairing-requests/${decision}`, { code, ...options });
}
