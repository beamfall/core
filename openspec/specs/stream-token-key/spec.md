# stream-token-key Specification

## Purpose

How Core protects the durable signing key for stream tokens across restarts.

## Requirements

### Requirement: Windows stream key file protection

On Windows Core SHALL create the stream token key with a protected file DACL granting explicit full control only to the process user and Local System. Core SHALL validate the opened regular file's owner and DACL before reading it and refuse unknown or unsafe permissions and reparse points.

#### Scenario: Concurrent first boots and restart

- **WHEN** multiple servers initialize an empty data directory on NTFS
- **THEN** they converge on one privately published key and a subsequent restart loads the same key

#### Scenario: Unsafe stream key

- **WHEN** an existing stream key grants access to an additional principal
- **THEN** startup fails without disclosing or overwriting the key
