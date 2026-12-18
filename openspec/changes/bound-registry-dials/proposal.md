# Bound registry connection attempts

## Why

CORE-4731 found that one stalled address can exhaust the catalog request deadline even when a later address is reachable. A first refresh has no cached results to serve.

## What Changes

Share the existing connection budget across resolution and validated addresses. Keep the caller deadline, address restrictions, trust checks, and signed cache policy intact.

## Impact

The Core registry HTTP transport and its tests change. No wire or configuration changes are required.
