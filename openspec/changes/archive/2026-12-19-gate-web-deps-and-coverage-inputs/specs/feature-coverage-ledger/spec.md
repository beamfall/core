## ADDED Requirements

### Requirement: Coverage inputs are diagnosed before the web smoke

The gate SHALL run the feature-coverage ratchet before the web UI E2E smoke. When the ratchet
fails while required scan roots are absent, `featurecheck` SHALL name the absent roots. Coverage
ceilings SHALL NOT be relaxed for absent roots.

#### Scenario: Missing sibling checkouts

- **WHEN** the gate runs without the sibling client checkouts
- **THEN** the ratchet fails before the web smoke starts and names the absent scan roots
