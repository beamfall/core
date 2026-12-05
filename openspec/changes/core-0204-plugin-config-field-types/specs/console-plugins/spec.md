## MODIFIED Requirements

### Requirement: Compact plugin list

Console > Plugins SHALL render one card per plugin with its configuration,
permissions, status, actions and lifecycle controls collapsed behind a details
toggle, and SHALL NOT render separate page-level scraper or credential tables.
Configuration controls SHALL be rendered by the host from the closed plugin SDK
field vocabulary. The host SHALL submit `flag` values as JSON booleans,
`number` values as finite JSON numbers, and `text`, `date`, and `url` values as
JSON strings. Plugin configuration descriptors SHALL NOT introduce markup,
scripts, or secret fields.

#### Scenario: Page opens

- **WHEN** an admin opens Console > Plugins
- **THEN** each plugin shows its name, activation switch and state, and its details stay collapsed

#### Scenario: Boolean plugin configuration

- **WHEN** an admin changes a plugin configuration field declared as `flag`
- **THEN** Console renders a labelled switch and sends a JSON boolean to `setPluginConfig`

#### Scenario: Numeric plugin configuration

- **WHEN** an admin enters a finite number in a plugin configuration field declared as `number`
- **THEN** Console sends a JSON number to `setPluginConfig`

#### Scenario: Invalid typed configuration

- **WHEN** a required field is blank or a numeric field is not a finite number
- **THEN** Console reports the error in the plugin card and does not submit the mutation

