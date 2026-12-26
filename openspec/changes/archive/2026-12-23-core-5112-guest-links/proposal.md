# CORE-5112: guest links

## Why

The owner wants to send someone a link that plays one movie, episode or show. That person has no
device on the server. Existing share links (CORE-4939) only point at a title: the recipient still
needs an approved device, so they do not cover this.

## What changes

- An admin creates a guest link for one `Media` or one `Entity`, with a password and an expiry.
- The guest opens the link in a browser, enters the password and plays that item, or any `Media`
  inside that `Entity`. They need no app, account, Profile or enrolled device.
- The guest page can cast to a Chromecast.
- The Console lists guest links and stops them. Stopping a link ends playback.

Guest links and share links stay separate. A share link conveys no authorization and its recipient
follows normal enrollment. A guest link conveys access to one item only, and never enrolls a device.
The remote enrollment setting is unchanged and does not affect guest links.
While it is off, the relay answers only approved devices (CORE-5116). A guest link is admitted there
by the verified secret in its address, before any page is sent.

The owner approved this on 2026-12-23. The sharing ADR (ADR-0259) records the decision, and
`docs/glossary/product-distinctions.md` changes with this proposal. Commercial Deployments keep
their rule against public links and anonymous playback.

## Non-goals

- Photos and albums (CORE-4920), several items in one link, whole Libraries (CORE-1973).
- Sending email, view counts, and guest links in native apps.
- Preventing a guest from recording what they watch.

## Failure modes

- No public address: the link would not work outside the home, so the web app says so.
- A relay hostname without a publicly trusted certificate: browsers warn and Chromecast refuses the
  stream. `docs/operations/relay.md` covers the certificate.
- The item is trashed, restricted or sealed after the link is made: the link stops serving it.
- Someone who has the link but not the password can make the real guest wait for the throttle.

## Acceptance evidence

Focused tests for every scenario in the spec, a sweep proving that a guest credential is refused by
every mounted route outside the guest surface, and an isolated preview tried by the owner.

## Rollback

Stop every guest link in the Console, then run the earlier release. The added tables are unused by
earlier releases and hold no other data.
