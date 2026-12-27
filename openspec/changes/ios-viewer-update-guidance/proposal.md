# Specify release update advice for iOS viewers

## Why

CORE-5226. The compatibility check in ADR-0063 refuses unsupported builds. A verified older iOS app can still work when a newer release is available. Operators and viewers need a way to recognize this case without comparing self-reported product versions or calling a release server.

## What Changes

Add an advisory diagnostic to a compatible iOS viewer handshake. Use the release catalog already installed on Core. Preserve all existing acceptance and refusal rules, stronger diagnostics and anonymous bootstrap behavior.
