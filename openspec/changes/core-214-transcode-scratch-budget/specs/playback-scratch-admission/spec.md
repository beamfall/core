## ADDED Requirements

### Requirement: Live transcodes reserve bounded scratch growth before launch

Core SHALL reserve scratch bytes before starting FFmpeg. The reservation SHALL be at least the
largest offered rung's declared peak bandwidth multiplied by that rung's encode-ahead duration,
plus a bounded playlist/init allowance. Invalid or overflowing estimates SHALL fail closed.

#### Scenario: A high-bitrate session starts

- **WHEN** a session first requests a missing HLS segment
- **THEN** Core reserves its maximum encode-ahead scratch allowance before FFmpeg is permitted to
  launch

#### Scenario: Estimate arithmetic would overflow

- **WHEN** a rung peak or encode-ahead calculation cannot be represented by the accounting domain
- **THEN** admission fails as resource capacity and no encoder starts

### Requirement: Scratch admission preserves filesystem headroom

Core SHALL preserve an operator-configured scratch headroom. When it is omitted, Core SHALL
preserve at least the larger of 5 GiB or ten percent of filesystem capacity. An optional operator
maximum SHALL cap total concurrent reservations independently of reported free space.

#### Scenario: Free space is below the safe boundary

- **WHEN** available filesystem bytes cannot cover configured headroom plus the new reservation
- **THEN** Core refuses the transcode before launching FFmpeg

#### Scenario: A NAS reports an invalid or unavailable capacity

- **WHEN** the scratch capacity probe fails or reports impossible values
- **THEN** Core fails admission closed without a directory walk and without holding the global
  session lock across the probe

### Requirement: Scratch reservations follow cleanup ownership

Core SHALL retain a session's reservation while its directory is live, being removed, or recorded
as cleanup debt. It SHALL release the reservation exactly once after successful directory removal.
A first launch that is cancelled or fails before producing an encoder SHALL release its unused
reservation.

#### Scenario: Cleanup initially fails

- **WHEN** session teardown cannot remove its scratch directory
- **THEN** the reservation remains charged until a later cleanup retry removes the directory

#### Scenario: First launch is cancelled

- **WHEN** admission reserved bytes but the first encoder never launches
- **THEN** the unused reservation is released and a later request may retry admission

### Requirement: Retained output is admitted before publication

Core SHALL account each retained HLS output byte before it reaches scratch. When the current
encode-ahead tranche is exhausted, Core SHALL re-probe capacity and extend the cumulative
reservation before accepting more output. A paused encoder SHALL NOT receive SIGCONT after a
capacity probe shows that headroom or outstanding reservations no longer fit.

#### Scenario: A long session exceeds its initial window

- **WHEN** retained segments consume the initial encode-ahead reservation
- **THEN** the next upload extends the reservation before writing, or fails the encoder run without
  publishing a partial segment

#### Scenario: Another NAS writer consumes free space while playback is paused

- **WHEN** current filesystem capacity no longer covers headroom and pending reservations
- **THEN** Core refuses resume and writes no additional output
