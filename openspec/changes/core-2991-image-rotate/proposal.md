# Non-destructive rotate for image Media

Ticket: CORE-2991 (`queue:core:main`), CORE-MEDIA-ORIENTATION-OVERRIDE-1.

## Why

The photos design (core-private `docs/design/photos.md` §5.2) makes rotate a P1: a photo whose
EXIF orientation is wrong or missing shows sideways in every grid and viewer, and the user must
be able to fix it without Beamfall rewriting their original file.

## What changes

- `media.orientation_override` in both catalog planes (catalog migration 0159, encrypted-library
  migration 0025): a clockwise quarter turn (0, 90, 180, 270), default 0. No scan writes it.
- Image derivation (`DeriveImage` poster and the w400/w1920 buckets, and the image poster
  fallback) applies it after the file's EXIF orientation. The derivative marker carries an
  `:r<degrees>` suffix, so a rotation change regenerates the set and an unrotated Media's
  existing derivatives stay current.
- `artwork.Service.RotateImage` checks visibility with the caller's `LibraryFilter`, records the
  rotation and regenerates. A hidden Media reads as not found; non-image Media are refused.

## Out of scope

The GraphQL mutation and client affordances (R key, swipe-down action) are follow-ups; no wire
contract changes here.
