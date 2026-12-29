## ADDED Requirements

### Requirement: Console attention keeps verbose job details on demand

The Console Overview SHALL show a concise explanation for a known image-preview or live guide provider failure. Recognized and verbose job errors SHALL have a collapsed disclosure for the full redacted error. The existing recovery link SHALL remain available independently from the disclosure.

#### Scenario: An image preview fails with a verbose decoder error

- **WHEN** a failed scan reports incomplete required image derivatives
- **THEN** the alert explains that the scan could not create a required image preview and the owner can expand the technical details or open the library folders separately

#### Scenario: A guide provider cannot be resolved

- **WHEN** a failed live guide job reports that its provider is unavailable
- **THEN** the alert names the provider problem in plain language and links to Operations
