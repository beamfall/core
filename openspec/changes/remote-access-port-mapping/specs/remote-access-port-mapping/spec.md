## ADDED Requirements

### Requirement: Opt-in automatic port mapping

The server SHALL ask the gateway for a TCP port mapping only when the operator has turned on
`remoteaccess.port_mapping_enabled`. The setting SHALL be stored in `server_config` and SHALL
default to off. The server SHALL try UPnP IGD first and NAT-PMP second, and SHALL map its listening
port.

#### Scenario: Toggle on

- **WHEN** an admin turns port mapping on and the gateway grants the mapping
- **THEN** the Console shows the state `mapped`, the protocol, the external port, the external
  address and the lease

#### Scenario: Default

- **WHEN** the setting has never been written
- **THEN** the server sends no port-mapping request

#### Scenario: Setting survives restart

- **WHEN** the server starts with the setting on
- **THEN** it requests the mapping without operator action

### Requirement: Lease renewal and expiry

The server SHALL renew a granted mapping at half its lease. When a renewal fails, the server SHALL
retry with bounded backoff and SHALL keep reporting the mapping as `mapped` until the lease runs
out. When the lease runs out without a successful renewal, the state SHALL become `failed` with the
reason `lease_expired`.

#### Scenario: Renewal

- **WHEN** half the lease has passed
- **THEN** the server requests the mapping again and the lease restarts

#### Scenario: Expiry

- **WHEN** every renewal fails until the lease ends
- **THEN** the state is `failed` with reason `lease_expired`

### Requirement: Gateway refusal and absence

When no gateway answers, the state SHALL be `failed` with reason `no_gateway`. When the gateway
refuses the request, the state SHALL be `failed` with reason `gateway_refused` and the gateway's
code. Other gateway errors SHALL report `gateway_error`.

#### Scenario: Refused

- **WHEN** the gateway answers the mapping request with a refusal
- **THEN** the state is `failed` with reason `gateway_refused`

### Requirement: Removal on disable and shutdown

Turning the setting off SHALL delete the mapping from the gateway. Server shutdown SHALL delete
the mapping and SHALL give up after a bounded timeout.

#### Scenario: Disable

- **WHEN** an admin turns port mapping off
- **THEN** the server deletes the mapping and the state is `disabled`

#### Scenario: Gateway does not confirm the removal

- **WHEN** the gateway refuses or does not answer the delete on disable
- **THEN** the state is `disabled` with reason `removal_failed`
- **AND** the server retries the delete with backoff, and again at shutdown, until it succeeds

#### Scenario: Silent gateway at shutdown

- **WHEN** the gateway does not answer the delete during shutdown
- **THEN** shutdown continues once the timeout passes

### Requirement: Reachability self-test

The server SHALL test each remote path by sending only a TLS ClientHello whose ALPN carries a
one-time nonce, and SHALL count a path as reachable only when its own listener receives that nonce.
The probe SHALL NOT send any request, library data or credential. The relay path SHALL be tested
through the relay's public host, so the relay forwards the probe byte-blind.

#### Scenario: Direct path reachable

- **WHEN** the probe to the mapped external address reaches the server's listener
- **THEN** the direct verdict is reachable

#### Scenario: Carrier-grade NAT

- **WHEN** the gateway reports a private or shared (100.64.0.0/10) external address
- **THEN** the direct verdict is unreachable with reason `double_nat`

#### Scenario: Something else answers

- **WHEN** a listener that is not this server completes or rejects the handshake
- **THEN** the verdict is unreachable with reason `wrong_responder`

### Requirement: Loopback-limited direct verdict

The direct probe runs from inside the network through the gateway's loopback (NAT hairpin). Each
verdict whose probe ran SHALL name its method, `relay_dial_back`, `gateway_loopback` or `relay`, and the Console SHALL
say a direct pass was checked through the router's loopback, not from outside.

#### Scenario: Direct pass is labelled

- **WHEN** the direct probe reaches the server's listener
- **THEN** the verdict has method `gateway_loopback`
- **AND** the Console says it was checked from inside the network through the router's loopback

### Requirement: Direct verdict verified from outside by relay dial-back

When the relay carrier is connected, the direct path SHALL first be tested from outside: the server
asks the relay to dial its mapped external address and port with the nonce-only ClientHello
(CORE-2030). A pass SHALL carry method `relay_dial_back` and the Console SHALL say it was verified
from outside.

#### Scenario: Relay dial-back reaches the mapped port

- **WHEN** the relay is connected and its dial-back reaches the server's listener with the nonce
- **THEN** the direct verdict is reachable with method `relay_dial_back`
- **AND** the Console says it was verified from outside the network

### Requirement: Relay dial-back is confined to the requester

The relay SHALL dial only the requesting connection's own public source address and SHALL
rate-limit dial-back requests.

#### Scenario: Dial-back targets the requester's own address

- **WHEN** a server connection asks the relay for a dial-back
- **THEN** the relay dials that connection's public source address and no other host
- **AND** requests beyond the rate limit are refused

### Requirement: Gateway loopback fallback for the direct verdict

When the relay cannot run the dial-back probe (an older relay, a refused target, rate limiting),
the gateway loopback check SHALL run instead.

#### Scenario: Relay cannot run the probe

- **WHEN** the relay is not able to run the dial-back probe
- **THEN** the direct verdict comes from the gateway loopback check with method `gateway_loopback`

### Requirement: Unverified direct verdict without hairpin

When a mapping is active and the direct probe is refused or times out, the direct verdict SHALL
carry reason `hairpin_unverified`, not `connection_refused` or `timeout`: a gateway without hairpin
fails the same way while outside clients can connect. The Console SHALL show it as not verified and
say how to confirm reachability.

#### Scenario: Router without NAT hairpin

- **WHEN** a mapping is active and the direct probe is refused or times out
- **THEN** the direct verdict is unreachable with reason `hairpin_unverified` and method
  `gateway_loopback`
- **AND** the Console shows it as not verified, says the check runs from inside the network and the
  router may not loop connections back, and tells the owner to check from a device outside the
  network or rely on the relay result

#### Scenario: Relay path failure

- **WHEN** the relay probe is refused or times out
- **THEN** the relay verdict keeps reason `connection_refused` or `timeout` with method `relay`

### Requirement: Reachability reason codes

Each unreachable path SHALL carry one reason code: `not_mapped`, `double_nat`,
`hairpin_unverified`, `connection_refused`, `timeout`, `wrong_responder`, `relay_not_configured`, `relay_disconnected`
or `probe_error`.

#### Scenario: No mapping yet

- **WHEN** the reachability check runs while no mapping is held
- **THEN** the direct verdict is unreachable with reason `not_mapped`

### Requirement: Audited admin mutations

`setRemoteAccessPortMapping` and `checkRemoteAccessReachability` SHALL require the admin role. The
toggle SHALL record a `config_update` activity row.

#### Scenario: Non-admin

- **WHEN** a non-admin session calls `setRemoteAccessPortMapping`
- **THEN** the call is rejected and the setting is unchanged
