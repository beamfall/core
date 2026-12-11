# Add a device: show an error when minting a pairing code fails

Tickets: CORE-3825 (`queue:core:main`)

## Why

On Console "Add a device", a failed pairing-code mint (for example HTTP 500) showed nothing: the
button re-enabled silently. The localized `couldNotMintPairingCode` string existed but was unused.

## What changes

- A failed mint shows the localized `couldNotMintPairingCode` message as an alert, clears any
  previously shown code, and re-enables the buttons. A later successful mint clears the message.
