## Why

CORE-3660 lets a listener choose how a plugin grid filters progress and orders its items. Each plugin declares the choices and initial settings for its own sections.

## What Changes

- Carry the choices and defaults from the activated bundle into the Navigation Manifest.
- Bind a paged Source read to its Library, Layout and Section so Core can apply the declared defaults and validate the requested choices.
- Apply the effective settings through the existing Section Source resolver before pagination.
