# Connect a server to a relay with one command

Ticket: CORE-1390 (queue:core:main).

## Why

The relay's setup tool hands each home one connection file. It holds the relay's address, the home's
hostname, the relay's certificate authority and the home's secret. Core cannot read it: the operator
has to split it by hand into two files and three settings, with the right paths and permissions, and
learns about a mistake only from the Console after a restart. A publicly trusted relay certificate
(`--relay-tls-bundle`) has to be issued for the server's own key, and Core has no command that
produces the request for one.

## What Changes

- `beamfall relay connect <file or ->` reads the connection file or its one-line code, signs in to
  the relay once to prove it works, then saves it in the data directory.
- `beamfall relay status` shows the saved relay and hostname, never the secret.
- `beamfall relay disconnect` removes the saved connection.
- `beamfall relay certificate-request` prints a certificate signing request for the relay hostname,
  signed by the server's existing key.
- `serve` uses the saved connection when no relay endpoint is set by flag or environment.

## Non-goals

- Changing the carrier protocol, the token file, TLS checks or the pinned identity.
- Obtaining or renewing the public certificate.
- A Console page for connecting. The commands run while the server is stopped.
