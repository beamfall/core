## Why

Library imports must protect private metadata, preserve operator choices and tolerate unavailable mounts and providers (CORE-5045, CORE-5046, CORE-5048, CORE-5049, CORE-5050, CORE-5051).

## What Changes

Refuse unsafe photo delivery, record the drives a Library's files are on so that an absent drive keeps its files listed without holding up other deletions, import overlay artwork, defer ambiguous matches and bound trust in cached plugin revocations. Exercise the plugin wire contract across releases.

## Impact

Core scan, identification, artwork, media delivery and plugin host. The recorded drives are kept in the existing server and Encrypted Library metadata, without a migration. Catalog migration adds a condition to the search index update trigger.
