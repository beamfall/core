// Encrypted-library lock: status, passphrase unlock, seal, and the PIN unlock
// added by CORE-3837. Every field is Admin-Session gated server-side
// (internal/graph/graph_libencrypt*.go). No response ever carries the PIN,
// the passphrase, or key material.

import { graphql } from "@/lib/api";

/** One library's lock state (EncryptedLibraryStatusInfo). */
export interface EncryptedLibraryStatus {
  libraryID: string;
  provisioned: boolean;
  sealed: boolean;
  unsealMode?: string;
  /** A PIN is enrolled for this library. */
  pinEnrolled?: boolean;
  /** The PIN can unlock now; a server restart needs the passphrase first. */
  pinArmed?: boolean;
  /** Wrong PINs left before the server removes the PIN. */
  pinAttemptsRemaining?: number;
}

const STATUS_FIELDS =
  "{ libraryID provisioned sealed unsealMode pinEnrolled pinArmed pinAttemptsRemaining }";

const ENCRYPTED_LIBRARY_STATUS_QUERY = `query EncryptedLibraryStatus($libraryID: ID!) { encryptedLibraryStatus(libraryID: $libraryID) ${STATUS_FIELDS} }`;
const UNSEAL_ENCRYPTED_LIBRARY_MUTATION = `mutation UnsealEncryptedLibrary($libraryID: ID!, $passphrase: String) { unsealEncryptedLibrary(libraryID: $libraryID, passphrase: $passphrase) ${STATUS_FIELDS} }`;
const SEAL_ENCRYPTED_LIBRARY_MUTATION = `mutation SealEncryptedLibrary($libraryID: ID!) { sealEncryptedLibrary(libraryID: $libraryID) ${STATUS_FIELDS} }`;
const ENROLL_LIBRARY_PIN_MUTATION = `mutation EnrollLibraryPin($libraryID: ID!, $pin: String!, $passphrase: String) { enrollLibraryPin(libraryID: $libraryID, pin: $pin, passphrase: $passphrase) ${STATUS_FIELDS} }`;
const UNLOCK_LIBRARY_WITH_PIN_MUTATION = `mutation UnlockLibraryWithPin($libraryID: ID!, $pin: String!) { unlockLibraryWithPin(libraryID: $libraryID, pin: $pin) ${STATUS_FIELDS} }`;
const REMOVE_LIBRARY_PIN_MUTATION = `mutation RemoveLibraryPin($libraryID: ID!) { removeLibraryPin(libraryID: $libraryID) ${STATUS_FIELDS} }`;

async function lockCall(
  field: string,
  query: string,
  variables: Record<string, unknown>,
  signal?: AbortSignal,
): Promise<EncryptedLibraryStatus> {
  const data = await graphql<Record<string, EncryptedLibraryStatus>>(query, variables, signal);
  return data[field] as EncryptedLibraryStatus;
}

export function fetchEncryptedLibraryStatus(libraryID: string, signal?: AbortSignal) {
  return lockCall("encryptedLibraryStatus", ENCRYPTED_LIBRARY_STATUS_QUERY, { libraryID }, signal);
}

export function unsealEncryptedLibrary(libraryID: string, passphrase: string) {
  return lockCall("unsealEncryptedLibrary", UNSEAL_ENCRYPTED_LIBRARY_MUTATION, {
    libraryID,
    passphrase,
  });
}

export function sealEncryptedLibrary(libraryID: string) {
  return lockCall("sealEncryptedLibrary", SEAL_ENCRYPTED_LIBRARY_MUTATION, { libraryID });
}

/** Sets or replaces the PIN. The server checks `passphrase` against the library before enrolling. */
export function enrollLibraryPin(libraryID: string, pin: string, passphrase: string) {
  return lockCall("enrollLibraryPin", ENROLL_LIBRARY_PIN_MUTATION, { libraryID, pin, passphrase });
}

export function unlockLibraryWithPin(libraryID: string, pin: string) {
  return lockCall("unlockLibraryWithPin", UNLOCK_LIBRARY_WITH_PIN_MUTATION, { libraryID, pin });
}

export function removeLibraryPin(libraryID: string) {
  return lockCall("removeLibraryPin", REMOVE_LIBRARY_PIN_MUTATION, { libraryID });
}
