# relay-carrier-transport Specification

## Purpose
Choose which transport carries the relay tunnel, so a server reaches the relay over QUIC where UDP gets through and still connects over TLS/TCP where it does not.

## Requirements

### Requirement: The relay carrier prefers QUIC and falls back to TLS/TCP

With the default relay transport (`auto`) the relay client SHALL first try the QUIC carrier at the
relay endpoint and, when that attempt fails without an answer from the relay within 3 seconds,
SHALL connect over TLS/TCP in the same call with a newly minted token. After a fallback that connected it
SHALL NOT try QUIC again for 10 minutes. A configured `tcp` or `quic` transport SHALL use only that
transport.

#### Scenario: Relay reachable over UDP

- **WHEN** the relay client connects with the default transport and the relay's QUIC carrier answers
- **THEN** the carrier session runs over QUIC and no TCP connection is dialled

#### Scenario: UDP does not reach the relay

- **WHEN** the relay client connects with the default transport and the QUIC dial fails or times out
- **THEN** it registers over TLS/TCP, and the token it presents there differs from the one offered over QUIC

#### Scenario: Reconnect after a fallback

- **WHEN** the relay client connects again within 10 minutes of a fallback
- **THEN** it dials TLS/TCP without trying QUIC first

#### Scenario: Relay refuses the carrier over QUIC

- **WHEN** the relay answers the QUIC registration with a refusal frame or by closing the connection
- **THEN** the connect fails with that answer, TLS/TCP is not tried and QUIC is not held off

#### Scenario: Neither transport connects

- **WHEN** the QUIC attempt gets no answer and the TLS/TCP attempt fails too
- **THEN** the next connect tries QUIC first

#### Scenario: Explicit transport

- **WHEN** the configured transport is `quic` and the QUIC dial fails
- **THEN** the connect fails and TLS/TCP is not tried

### Requirement: The transport in use is visible to the operator

The relay client SHALL report which transport its live carrier uses, and the server SHALL include
it in the log line written when the relay carrier connects.

#### Scenario: Fallback in effect

- **WHEN** the carrier connected over TLS/TCP after a failed QUIC attempt
- **THEN** the connect log line names `tcp` as the transport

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
