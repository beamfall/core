# Photos Places list on web and tvOS

Ticket: CORE-2993 (`queue:core:main`), PHOTOS-PLACES-LIST-1.

## Why

The Photos design (W5 on web, T6 on tvOS) calls for a list of places grouped by country, then city,
each with a cover and a count. The photos plugin already declares a `location` Entity kind whose
titles its offline geocoder writes as "City, Country", but no client lists them that way.

## What Changes

- A Photos Library (plugin `photos`) gains a Places pivot at `/n/:nodeId/places`. It reads the
  existing `libraryEntities(kind: "location")`, pages of 200 up to 2000, and groups the places by
  country, then city, in the display locale. Each row shows a lazily read cover (the place's first
  photo via the `entity-media` Source, at most four reads at once), the city and a photo count, and
  opens the place's Entity page. Another Library's `/places` address goes back to its own page.
- A place with no photo the viewer can see is hidden, and so is one with no name.
- The places list and covers are held per viewer identity. The libraryEntities module cache, which
  was not keyed by identity, is now dropped with the viewer cache on every identity transition, and
  a read begun before the transition never refills it.
- New strings in every shipped locale: the pivot label, the list label, empty and failed states,
  the photo-count plural and "Other places".
- tvOS: the Photos home's `location` section renders the same grouped list (beamfall-apple).

No core API or wire change: the server already scopes `libraryEntities` to the profile's libraries
and counts only the Media it may see.
