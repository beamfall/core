## ADDED Requirements

### Requirement: Detect silent QUIC carrier loss

Core SHALL configure outbound QUIC carriers with an eight-second maximum idle
timeout and two-second keepalive period. An idle application SHALL NOT by itself
cause a healthy connection to be closed.

#### Scenario: Silent relay restart

- **WHEN** the relay disappears without delivering a connection close
- **THEN** the connector uses QUIC idle detection to trigger the existing jittered reconnect path

#### Scenario: Healthy idle carrier

- **WHEN** no application data is sent but the peer continues to acknowledge probes
- **THEN** the carrier remains usable across idle timeout intervals subject to normal credential expiry

### Requirement: Reset retry delay after useful service

Core SHALL reset carrier retry backoff after at least ten seconds of continuous
registered service and jitter the next dial over zero to 250 milliseconds.

#### Scenario: Repeated successful connections

- **WHEN** the relay restarts after each 14-second session
- **THEN** each disconnect qualifies for the short jittered delay

#### Scenario: Rapidly flapping relay

- **WHEN** successive registrations end in less than ten seconds
- **THEN** the normal exponential retry window continues to grow up to its existing cap
