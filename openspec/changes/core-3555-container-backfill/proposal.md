# Publish missing feed containers for Subscriptions that answer 304

Ticket: CORE-3555 (`queue:core:main`).

## Why

A poll returns on a 304 before the container publisher runs. A Subscription polled before
CORE-3524 stored an ETag or Last-Modified, so its feed keeps answering 304 and it never gets its
container Entity or show artwork until the feed publishes a new episode. Tower's podcast Library
showed 68 flat Media rows and no show containers.

## What changes

- `ingest.ContainerPublisher` gains `ContainerMissing`. Before a conditional fetch, the poller asks
  it; when the container should exist and does not, the poll fetches without validators, so the
  same poll publishes the container and its artwork and stores fresh validators.
- The app implementation reports missing only when the plugin declares a container kind, the
  Library is not encrypted (the poller writes no catalogue there) and the container Entity is
  absent. No migration; it also covers a plugin that later gains a container kind.
