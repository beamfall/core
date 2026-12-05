## ADDED Requirements

### Requirement: The public proxy runs with least runtime privilege

The public Compose profile SHALL drop every Linux capability from the Caddy container and add only
`NET_BIND_SERVICE`. It SHALL set `no-new-privileges` and SHALL NOT publish Caddy's administration
port. Beamfall itself SHALL remain loopback-published by default and reachable from Caddy only on
the fixed proxy network whose CIDR is declared in `BEAMFALL_KNOWN_PROXIES`.

#### Scenario: Operator enables public HTTPS

- **WHEN** an operator layers the public profile over any supported hardware Compose overlay
- **THEN** only Caddy ports 80 and 443 are publicly published and the proxy has only `NET_BIND_SERVICE`

#### Scenario: Relayed Internet request reaches Beamfall

- **WHEN** Caddy relays an Internet request over the fixed proxy network
- **THEN** Beamfall recognizes Caddy as a declared proxy without treating the relayed client as LAN

### Requirement: The public proxy root filesystem is immutable

The public Compose profile SHALL run Caddy with a read-only image filesystem. It SHALL mount only
the certificate/state path `/data` and runtime config path `/config` as writable persistent named
volumes, SHALL mount the Caddyfile read-only, and SHALL provide `/tmp` as a bounded tmpfs with
execution, device and set-id semantics disabled. Runtime-managed pseudo-filesystems such as `/dev`
and `/dev/shm` MAY remain writable, but SHALL remain ephemeral rather than persistent storage.

#### Scenario: Caddy provisions or renews a certificate

- **WHEN** Caddy writes certificate state or generated runtime configuration
- **THEN** those writes succeed only under `/data` or `/config` and survive container recreation

#### Scenario: A compromised proxy attempts persistence outside its state paths

- **WHEN** a process attempts to persist a file outside `/data` or `/config`
- **THEN** the read-only image filesystem prevents persistence, while writes to `/tmp` or
  runtime-managed pseudo-filesystems remain ephemeral
