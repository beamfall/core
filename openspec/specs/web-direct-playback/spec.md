# web-direct-playback Specification

## Purpose

Keep the next episode available when a viewer opens or reloads a direct link, while respecting their queue, access and autoplay choices.

## Requirements

### Requirement: Direct watch links preserve ordered video playback

On direct entry or reload the Web player SHALL request the viewer's unambiguous ordered successor before starting playback once. Only a server-issued eligible successor may advance. Existing queue choices, Watch Party ownership and autoplay preferences SHALL take precedence.

#### Scenario: An episode opens without navigation state

- **WHEN** the current viewer has an unambiguous playable next item in the same ordered container
- **THEN** the player requests it with the initial playback decision and keeps Dismiss available at credits

#### Scenario: No safe next item

- **WHEN** the item stands alone, ordering is unavailable or ambiguous, or the next item is locked or absent
- **THEN** the player starts without inferring a successor

#### Scenario: Entry changes during a read

- **WHEN** the route or viewer changes during lookup
- **THEN** the previous result cannot supply a queue to the new entry
