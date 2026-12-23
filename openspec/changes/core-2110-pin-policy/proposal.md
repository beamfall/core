# Screen Profile entry and Reveal PINs at enrollment

Ticket CORE-2110.

## Why

Profile entry and Reveal currently accept short and easily guessed PINs when a credential is set or changed.

## What changes

- Apply one policy when setting or rotating either PIN. Require at least six letters or decimal digits (CORE-5068), with no single-character repetitions or full ascending or descending runs of consecutive digits.
- Keep verification compatible with existing PINs, including the in-place upgrade of a legacy SHA-256 Reveal verifier. An upgrade must preserve a concurrent rotation.
- Apply the same policy in web Manage and Console setup and localize the guidance. Preserve the six-step direction setup and TV remote compatibility warning.

## Impact

The existing GraphQL mutations return `INVALID` for a PIN rejected by policy. The GraphQL schema, error code vocabulary and verifier formats remain the same.
