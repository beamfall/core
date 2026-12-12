## ADDED Requirements

### Requirement: The compat matrix blocks a release

`make release-gate` SHALL validate `docs/release/compat-matrix.json`. When a results file is supplied,
every blocking device SHALL report every smoke check as pass, and every checklist device SHALL be pass
or waived with a reason. Results that omit a device or name an unknown one SHALL be refused.

#### Scenario: A blocking smoke fails

- **WHEN** a results file reports a failed check for a blocking device
- **THEN** the release gate fails

#### Scenario: A checklist device is waived without a reason

- **WHEN** a results file waives a checklist device with no reason
- **THEN** the release gate fails
