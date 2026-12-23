## Why
CORE-4726. The development launcher is the only host for linked libraries. Operators need a production path without enabling sharing on unconfigured installations.

## What Changes
Add explicit production build configuration for approved peers and a loopback guest service for same-origin reverse proxies. Reuse the existing guest handler and the mutual TLS owner. Validate configuration before serving. Keep private configuration outside the browser and require local profile authorization on every request.

## Impact
Optional production web build and standalone guest process. No changes to Core grants, remote pairing requirements or default deployment.
