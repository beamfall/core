## Why

CORE-5188. Windows synthesizes POSIX permissions. A private NTFS relay token can fail the carrier's mode check before authentication.

## What Changes

- Validate Windows relay tokens using the process user's and Local System's explicit protected file ACL, following Core's private-file policy.
- Read only from the regular file handle that passed validation. Refuse reparse points, unknown permissions and empty secrets before dialing.
- Keep the existing POSIX mode check and the carrier protocol.

## Impact

Only Windows carrier secret loading and its test fixtures change. Operators provision the private file. Core does not repair permissions.
