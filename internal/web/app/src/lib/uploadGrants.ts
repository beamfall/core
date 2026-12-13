import { ApiError, deleteJSON, getJSON } from "@/lib/api";

/** A device upload grant (CORE-3807) as the Console lists it. The token is never served back. */
export interface UploadGrantInfo {
  id: string;
  libraryID: string;
  deviceID: string;
  profileID: string;
  createdAt: string;
  expiresAt: string;
}

/** The live device upload grants. Needs the Admin Session window. */
export async function fetchUploadGrants(signal?: AbortSignal): Promise<UploadGrantInfo[]> {
  const reply = await getJSON<{ grants?: UploadGrantInfo[] | null }>("/api/media/upload-grants", {
    signal,
  });
  return reply.grants ?? [];
}

/** Revokes one grant. One already gone (expired, revoked, server restarted) counts as revoked. */
export async function revokeUploadGrant(id: string): Promise<void> {
  try {
    await deleteJSON(`/api/media/upload-grants/${encodeURIComponent(id)}`);
  } catch (err) {
    if (err instanceof ApiError && err.status === 404) return;
    throw err;
  }
}
