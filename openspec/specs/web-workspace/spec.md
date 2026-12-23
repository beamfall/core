# web-workspace Specification

## Purpose

Keep navigation and actions consistent across Beamfall web and plugin pages so people can switch tasks without losing playback or their place in the library.

## Requirements

### Requirement: Shared workspace hierarchy
The web client SHALL present a consistent page hierarchy, current destination and action treatment across Viewer, management, setup and authorized plugin surfaces, using the active theme. A decorative motif SHALL remain outside the accessibility tree and pointer handling.

#### Scenario: Return to Home
- **WHEN** a profile opens Home during playback
- **THEN** the localized heading and available Home controls are visible without replacing the active player, rearranging shelves or overriding profile filters

#### Scenario: Contributed workflow on a phone
- **WHEN** a user opens a plugin workflow with long labels at phone width
- **THEN** its actions remain reachable, its content can wrap and the host keeps existing permission and confirmation checks

#### Scenario: Dense controls and accessible presentation
- **WHEN** the user changes theme or requests reduced motion
- **THEN** shared surfaces follow the current theme and decorative transitions respect reduced motion without changing navigation or management actions
