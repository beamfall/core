## Why

CORE-5188. Windows synthesizes POSIX permissions. A private NTFS relay token can fail the carrier's mode check before authentication.

## What Changes

- Validate Windows relay tokens using the process user's and Local System's explicit protected file ACL, following Core's private-file policy.
- Read only from the regular file handle that passed validation. Refuse reparse points, unknown permissions and empty secrets before dialing.
- Keep the existing POSIX mode check and the carrier protocol.

## Impact

Windows carrier dialing, connection staging and saved relay token reads share the same policy. Core does not repair existing file permissions.

The same Windows mode mismatch prevents restart with a Core-generated
stream-token.key. Apply the same private file policy to its creation and reads
while keeping the existing exclusive, atomic first-boot publication.
