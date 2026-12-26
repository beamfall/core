# store-statement-reuse Specification

## Purpose

Let each monitored store connection reuse the prepared form of SQL it runs repeatedly, within a fixed bound and without changing results, errors or corruption handling for callers.

## Requirements

### Requirement: Repeated SQL is prepared once per connection

Each monitored store connection SHALL keep the prepared form of a single data statement that it
runs repeatedly, and SHALL reuse it when the same SQL text runs again on that connection. It SHALL
NOT keep scripts, schema statements, `PRAGMA`, SQL above the length limit, or SQL it has not run
before recently. It MAY treat any SQL that contains a semicolon, or that starts with a comment, as
not reusable.

#### Scenario: Repeated statement

- **WHEN** a connection runs the same `SELECT`, `INSERT`, `UPDATE`, `DELETE`, `REPLACE` or `WITH`
  statement several times
- **THEN** it prepares the statement for keeping on the second run and reuses it from the third

#### Scenario: One-off generated SQL

- **WHEN** a connection runs many statements whose text differs each time
- **THEN** it keeps none of them, and the statements it already kept stay available

#### Scenario: Script

- **WHEN** the SQL text holds more than one statement
- **THEN** every statement in it runs, and none is kept

### Requirement: Kept statements are bounded and closed

A connection SHALL keep no more than a fixed number of prepared statements, with no more than a
fixed total length of SQL text. At either limit it SHALL close the least recently used statements
that are not in use before keeping another. Closing the
connection SHALL close every statement it kept, including when the pool discards the connection.

#### Scenario: More repeated statements than the limit

- **WHEN** a connection repeatedly runs more distinct statements than it may keep
- **THEN** it never holds more than the limit, and an evicted statement still runs correctly

#### Scenario: Long generated lists

- **WHEN** a connection repeatedly runs statements with parameter lists of many different lengths
- **THEN** the total SQL text it keeps stays within the limit

#### Scenario: Connection discarded

- **WHEN** the pool closes or discards a connection
- **THEN** the statements kept for it are closed with it

### Requirement: Reuse does not change what a caller sees

Reuse SHALL NOT change results, error text, cancellation or corruption handling. A kept statement
whose rows are still open SHALL NOT be reused, reset or closed until those rows close. A kept
statement that fails SHALL be closed and not reused.

#### Scenario: Same SQL while rows are open

- **WHEN** a transaction runs a statement again while rows from its earlier run are still open
- **THEN** both sets of rows return their complete, correct results

#### Scenario: Schema change

- **WHEN** a migration changes a table that a kept statement reads
- **THEN** the next run of that statement uses the new schema

#### Scenario: Cancelled context

- **WHEN** a kept statement runs with a context that is cancelled before or during the run
- **THEN** the caller gets the context error, and a later run of the same SQL succeeds

#### Scenario: Corruption

- **WHEN** a kept statement reports database corruption
- **THEN** the store records the corruption and refuses later writes, as it does for any statement
