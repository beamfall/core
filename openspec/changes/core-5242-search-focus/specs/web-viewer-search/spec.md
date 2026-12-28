## ADDED Requirements

### Requirement: Person searches prioritize names and visible credits

Full-page search SHALL default to Watch when available and there is no explicit search mode. All and Listen remain available. Global keyword search SHALL match people by name. An unambiguous exact person match SHALL appear first with a preview of their visible credits in the selected scope.

#### Scenario: Search for Steve Carell

- **WHEN** a viewer searches for Steve Carell with no explicit mode
- **THEN** the exact person and visible film and TV credits appear before other results, audio is excluded from the default Watch scope, and fuzzy biography terms do not return unrelated people

#### Scenario: Deliberately search audio

- **WHEN** the viewer selects All or Listen
- **THEN** the chosen scope is applied and can be restored from the URL

#### Scenario: A person has credits in more than one library

- **WHEN** a featured person has visible credits in Films and TV
- **THEN** the card says Films & TV. When only one library contributes visible credits, the card says only that library's name.
