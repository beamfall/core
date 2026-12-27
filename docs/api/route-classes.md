# Route access classification & private→public promotion rule

Status: normative for Beamfall Core route mounting (GCR-012-A / GCR-012-D,
ADR-0040 §2, ADR-0060).

Every HTTP route the Core server mounts carries an **access class** in addition
to its Reveal `SurfaceClass`. The Reveal class governs *what content a surface
may leak*; the access class records *who the route is for* and therefore which
credential gate it sits behind. The classification lives in
`internal/server/route_class.go` (`routeAccessClass`), and
`TestEveryMountedRouteIsClassified` fails the build if any mounted route is
unclassified — a new route cannot ship without a reviewed classification.

## Classes

| Class | Meaning | Credential gate |
| --- | --- | --- |
| `public-v1` | The ADR-0040 `/v1/` stable contract — the single deliberately-public API line, for automation and for client apps (ADR-0234). | Per-route accepted credentials: a scoped developer key holding the route's scope, an enrolled device Session, an upload grant or a dedicated notification service credential, as declared by the operation. |
| `private-ui` | First-party Core UI surface (`/api`, `/web`) consumed by the web app. Not a public contract; shape may change with the client. | Session/device credential (+ CSRF header on cookie-authenticated writes). |
| `admin-automation` | Admin/automation surface authorized by an admin API token. Core currently layers admin authorization onto the private-UI surface via scope rather than dedicated admin-only paths, so no route carries this class today; it exists so a future dedicated admin route is classified and audited deliberately. | Admin API token. |
| `internal-only` | Unauthenticated ops / bootstrap / loopback: liveness, metrics, AGPL source offer, developer API reference (`/api/docs`), pre-enrollment first-run probe, published moderation contact, RFC 9116 security contact (`/.well-known/security.txt`), root redirect, loopback-only test-fault control. | None (exposes no library content, resolves no session). |

## Guest link routes

The `/api/guest/` routes are `private-ui` routes for the guest page. They take no Session. A guest
opens a link with its password and gets a credential that only these routes accept, in the
`X-Beamfall-Guest` header. Every other route refuses it. The page also names its link in
`X-Beamfall-Guest-Link`, which the relay admission rule reads and which authorizes nothing. The
admin routes under `/api/guest-links` need a current Admin Session.

## Privileged route audit

Routes that act with admin or automation authority write `privileged operation`
audit records (`internal/server/route_audit.go`), as admin GraphQL fields do.
A route is audited when it is:

- in `adminAuditedRoutes`: the private-ui routes whose handler demands an admin
  or manager credential, or grants one (setup, promote, admin sign-in, sign-in
  security, OIDC links, pairing codes and requests, guest links, subscription export,
  artwork and media uploads);
- classed `admin-automation` (none today);
- a `/v1` automation mutation: any method but GET on a route that accepts a
  scoped key, upload grant or notification service credential.

Each request writes an `attempt` record before the handler runs and an outcome
record after it (`success` below 400, `refused` for 4xx, `error` for 5xx or a
panic). The operation is `http:METHOD PATTERN`. The outcome names the
credential the handler resolved (session, device, profile, API token or scoped
key ids, never a secret); a request that resolved none is recorded
unauthenticated. If the attempt record cannot be written the route answers 503
`privileged audit unavailable` and the handler does not run. A request the
access-policy layer refuses (no credential, a foreign origin, a cookie write
without the CSRF header) never reaches the handler and is not audited here.
`/api/graphql` audits per
admin field, and the unmatched-artwork upload audits through its command.
`internal/server/route_audit_test.go` pins the audited `/v1` set, ties the
admin list to the management registry's admin and manager routes, and drives
every audited route through `ServeHTTP`.

## Private → public promotion rule

The `/v1/` surface is the **only** public line. Promoting a private route to the
public contract is a deliberate, reviewed act, never an accident:

On 2026-12-25 the Beamfall project operator explicitly approved promotion of
`POST /v1/notification-services` and `POST /v1/notifications` to the stable
developer API with its compatibility guarantee (CORE-5170).

The approving authority is the **Beamfall project operator**: every promotion
into `/v1/` requires that operator's explicit approval in the promoting change
because it creates the ADR-0040 compatibility promise. Approval by a
deployment's server operator or through routine code review is not sufficient.

1. A route becomes public **only** by mounting it under the `/v1/` prefix with a
   `v1RouteContracts` entry (`internal/server/v1_contract.go`) that declares its
   accepted credentials and, when it accepts a scoped key, its scope.
   `routeAccessClass` classifies `/v1/` structurally, so the prefix *is* the
   boundary.
2. The public line is frozen by `TestV1RouteSetIsPinned` against `v1PublicLine`
   (`internal/server/route_class_test.go`). Adding or removing a `/v1` route
   fails that test until the pin is updated in the same change.
3. `docs/api/openapi.json` is the pinned public wire line and must be updated in
   lockstep with any `/v1` route or shape change.
4. No `private-ui`, `internal-only`, or `admin-automation` route may share the
   `/v1/` prefix; `TestAccessClassPolicyConsistency` enforces the 1:1 mapping
   between the `/v1/` prefix and the `public-v1` class.

The effect: a private Core-UI endpoint can never leak onto the public contract
by copy-paste — promotion requires a new `/v1` contract entry, a pin update, and
an openapi.json update, each visible in review.
