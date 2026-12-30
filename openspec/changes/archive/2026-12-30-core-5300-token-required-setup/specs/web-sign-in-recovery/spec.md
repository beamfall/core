## MODIFIED Requirements

### Requirement: A rebindable LAN hostname refusal says how to proceed

When admin sign-in is refused because the browser reached the server by a rebindable
LAN hostname over plain HTTP, the refusal SHALL carry the code `lan_hostname_not_allowed`.
For a browser on the same LAN it SHALL also carry the server's IP URL(s) in `lanUrls`, derived
from the address that accepted the connection. No URL SHALL be offered over TLS, through a
proxy or relay, or on a subnet the browser cannot reach. The refusal itself SHALL be unchanged.

#### Scenario: LAN browser used a hostname

- **WHEN** a browser on the server's subnet signs in as admin through a rebindable hostname over HTTP
- **THEN** the answer is `403` with `code` `lan_hostname_not_allowed` and the server's IP URL in
  `lanUrls`, and the page links it

#### Scenario: Browser not on the LAN

- **WHEN** the same admin sign-in refusal is sent to a browser that is not on a shared subnet
- **THEN** `lanUrls` is empty

## ADDED Requirements

### Requirement: Setup discovery keeps LAN hints separate from the write

While first-run setup is pending, the setup status endpoint SHALL offer eligible LAN URLs for
rebindable HTTP hostnames under the same reachability constraints. A first-run setup POST with no token SHALL return
a plain `400` with the diagnostic `setup token required`. It SHALL create no owner and
include neither the sign-in refusal code nor LAN URLs.

#### Scenario: Setup posted through a hostname

- **WHEN** a browser on the server's subnet posts otherwise valid first-run setup through a
  rebindable hostname over HTTP, with no setup token while setup is pending
- **THEN** the answer is a plain `400` with `setup token required`, without a refusal code or
  LAN URLs, and no owner is created

#### Scenario: LAN browser checks setup status

- **WHEN** a browser on the server's subnet checks setup status through a rebindable hostname over
  HTTP while setup is pending
- **THEN** the answer requires a setup token and includes eligible server IP URLs in `lanUrls`
