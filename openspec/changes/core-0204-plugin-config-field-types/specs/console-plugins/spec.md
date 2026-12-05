## MODIFIED Requirements

### Requirement: Compact plugin list

Console > Plugins SHALL render one card per plugin with its configuration,
permissions, status, actions and lifecycle controls collapsed behind a details
toggle, and SHALL NOT render separate page-level scraper or credential tables.

#### Scenario: Page opens

- **WHEN** an admin opens Console > Plugins
- **THEN** each plugin shows its name, activation switch and state, and its details stay collapsed

## ADDED Requirements

### Requirement: Plugin configuration preserves SDK field types

Console SHALL render configuration controls from the closed plugin SDK field vocabulary. It SHALL
submit `flag` values as JSON booleans, finite `number` values as JSON numbers, and `text`, `date`,
and `url` values as JSON strings. Configuration descriptors SHALL NOT introduce markup, scripts,
or secret fields.

#### Scenario: Boolean plugin configuration

- **WHEN** an admin changes a plugin configuration field declared as `flag`
- **THEN** Console renders a labelled switch and sends a JSON boolean to `setPluginConfig`

#### Scenario: Numeric plugin configuration

- **WHEN** an admin enters a finite number in a plugin configuration field declared as `number`
- **THEN** Console sends a JSON number to `setPluginConfig`

#### Scenario: Invalid typed configuration

- **WHEN** a required field is blank or a numeric field is not a finite number
- **THEN** Console reports the error in the plugin card and does not submit the mutation

