## ADDED Requirements

### Requirement: Automatic sign-in waits for first-run setup

The dev server SHALL read Core's public first-run setup state before an automatic admin sign-in and
SHALL make no sign-in while setup is required. Waiting for setup SHALL NOT turn the automatic
sign-in off.

#### Scenario: Setup is unfinished

- **WHEN** an eligible page load needs a sign-in and Core reports that first-run setup is required
- **THEN** the dev server sends no admin password, sets no cookies and serves the page, so the app
  shows its setup page

#### Scenario: Setup finishes while the dev server runs

- **WHEN** first-run setup has finished since an earlier page load that was skipped, and a browser
  with no Beamfall device cookie loads the app
- **THEN** the dev server signs the browser in without being restarted

#### Scenario: Setup state cannot be read

- **WHEN** Core's setup state cannot be read
- **THEN** the dev server attempts the admin sign-in as it does for a Core whose setup is finished
