# podcast-discover Specification

## Purpose

Let a person find podcasts they do not already know by name: browsable directory categories fetched through the server, and "because you follow" suggestions built only from on-box data, without exposing feed addresses to clients.

## Requirements

### Requirement: Directory categories are browsable through the server

`feedCategories` SHALL list the browsable directory categories with a stable `id` and a localized
label. `categoryFeeds` SHALL return feeds for one category: from Podcast Index trending
(`directory-index`) when an operator key exists, otherwise from a keyless genre search
(`directory-search`). An unknown category SHALL be a client error with no outbound request.

#### Scenario: No key configured

- **WHEN** no Podcast Index key exists and a category is opened
- **THEN** results come from the keyless genre search, each labelled `directory-search`, and no
  Podcast Index request is made

#### Scenario: Key configured

- **WHEN** an operator key and secret exist and a category is opened
- **THEN** results come from Podcast Index trending for that category, labelled `directory-index`

#### Scenario: Unknown category

- **WHEN** `categoryFeeds` is called with an id not in `feedCategories`
- **THEN** the call fails with a client error and no outbound request is made

### Requirement: "Because you follow" suggestions use on-box data only

`followSuggestions` SHALL group, per followed feed, other feeds already in a Library visible to the
caller whose container Entity shares an outgoing related Entity with the followed feed's container.
Feeds the Profile already follows SHALL be excluded. Each group SHALL name the followed feed and the
shared Entities. Items SHALL be labelled `local`. The server SHALL make no outbound request to
compute suggestions.

#### Scenario: Shared person

- **WHEN** a Profile follows feed A and feed B in the same Library shares a related person with A
- **THEN** `followSuggestions` returns a group anchored on A whose items include B and whose `via`
  names that person

#### Scenario: Already followed

- **WHEN** the Profile follows both A and B
- **THEN** B is not suggested

### Requirement: Suggestions never expose a feed address

A `followSuggestions` item SHALL name its feed by Subscription id and a viewer-safe title, and a
viewer SHALL follow it with `setFollow` by that id. No part of the response SHALL carry the stored
feed address, which can hold a private feed's credentials. A feed with no title, or whose title is
its address, SHALL be named by the address's host alone, without userinfo, path or query.

#### Scenario: Untitled private feed

- **WHEN** a suggested feed and its anchor have no title and an address carrying userinfo and a
  token query
- **THEN** both are named by host, the item carries the Subscription id, and the response contains
  no part of the userinfo, path or query

### Requirement: Discover layout shows provenance and hides unavailable shelves

The web Discover layout SHALL render the Trending shelf only when `trendingFeeds` returns results
(so without a Podcast Index key or chart opt-in no Trending shelf renders), SHALL label every
directory result with its provenance, and SHALL reserve an Editions slot that renders nothing
without an entitlement.

#### Scenario: No Trending source

- **WHEN** `trendingFeeds` returns an empty list
- **THEN** no Trending heading or shelf is rendered

### Requirement: Directory artwork is served through the server

`searchFeeds`, `trendingFeeds` and `categoryFeeds` SHALL NOT return a third-party artwork address.
The server SHALL register each remote artwork address with an in-process proxy and return a
server-relative path under `/api/remote-artwork/`, so a client never contacts a directory's image
host. A server-relative path SHALL pass through unchanged. An address the egress guard refuses SHALL
yield no artwork.

#### Scenario: Public artwork is proxied

- **WHEN** a directory result names `https://img.example.com/a.jpg`
- **THEN** the field returns `/api/remote-artwork/<key>` and the response contains no part of the
  remote host

#### Scenario: Private-address artwork is refused

- **WHEN** a directory result names `https://10.0.0.5/b.jpg` or a plain-http address
- **THEN** the field returns no artwork

### Requirement: The remote artwork proxy fetches only registered images under limits

The proxy SHALL fetch only registered addresses, through the egress-guarded fetcher the directory
adapters use, SHALL cap one image at 4 MiB, SHALL serve only content sniffed as JPEG, PNG, GIF or
WebP with `nosniff` and a sandboxing Content-Security-Policy, SHALL spend a per-minute fetch budget,
and SHALL answer an unknown key or a refused fetch with the same 404. The route SHALL require a
device session.

#### Scenario: Hostname resolving to loopback

- **WHEN** a registered address names a hostname that resolves to a loopback address
- **THEN** the proxy answers 404 and no request reaches the loopback listener

#### Scenario: Not an image

- **WHEN** the fetched body sniffs as HTML or SVG, or exceeds 4 MiB
- **THEN** the proxy answers 404
