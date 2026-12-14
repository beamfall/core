## ADDED Requirements

### Requirement: Nested schema lists every marshaled field

The published nested schema SHALL describe the JSON a result type actually writes. A result type
with its own JSON marshaler SHALL declare the type it writes, and the schema SHALL list that type's
fields, including fields the result struct does not export.

#### Scenario: Restricted plugin defaults

- **WHEN** a plugin's Library defaults are restricted
- **THEN** the `plugins` result carries `libraryDefaults` and the nested schema lists it
