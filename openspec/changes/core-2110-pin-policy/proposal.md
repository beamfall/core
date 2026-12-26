# Screen Profile entry and Reveal PINs at enrollment

Ticket CORE-2110.

## Why

Profile entry and Reveal currently accept short and easily guessed PINs when a credential is set or changed.

## What changes

- Apply one policy when setting or rotating either PIN. Require at least six letters or decimal digits (CORE-5068), with no single-character repetitions or full ascending or descending runs of consecutive digits.
- Keep verification compatible with existing PINs, including the in-place upgrade of a legacy SHA-256 Reveal verifier. An upgrade must preserve a concurrent rotation.
- Apply the same policy in web Manage and Console setup and localize the guidance. Preserve the six-step direction setup and TV remote compatibility warning.

## Character set (CORE-5068)

CORE-5068 words its minimum as ">=6 digits". This change reads that as a minimum length of six and keeps letters allowed. CORE-2110, completed and verified, accepts alphanumeric PINs as an acceptance criterion, and no ADR limits PINs to digits (ADR-0012 only describes the four-digit PINs of its time). A digits-only rule would reverse CORE-2110 and needs an owner decision.

## Impact

The existing GraphQL mutations return `INVALID` for a PIN rejected by policy. The GraphQL schema, error code vocabulary and verifier formats remain the same.
