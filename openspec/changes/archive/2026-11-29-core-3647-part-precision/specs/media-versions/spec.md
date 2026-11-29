## ADDED Requirements

### Requirement: Precise grouped Media timeline

The scanner SHALL calculate a grouped Media's Part offsets and total runtime by summing the Part durations at millisecond precision. The catalog SHALL preserve the precise total alongside the whole-second duration, which is rounded once after summation.

#### Scenario: Chapter offsets across many Parts
- **WHEN** the scanner imports 40 ordered Parts with fractional runtimes
- **THEN** the last Part's chapter start is within 0.1 seconds of the expected start on the grouped timeline

#### Scenario: Mixed embedded chapter coverage
- **WHEN** at least one Part has embedded chapters and another Part has none
- **THEN** each Part without chapters has a marker titled `Part N`, with N its one-based position, starting at its offset on the grouped timeline

#### Scenario: Standalone Media
- **WHEN** the scanner imports a single file
- **THEN** its embedded chapter positions and existing marker behavior are preserved
