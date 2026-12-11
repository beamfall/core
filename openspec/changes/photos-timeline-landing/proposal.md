# Photos Library lands on its Timeline

Ticket: CORE-2985 (Timeline scrubber on web and tvOS), `queue:core:main`. Stacks on
`add-library-date-timeline` (CORE-2984).

## Why

The photos design (W1) makes the Timeline a Photos Library's landing view. After CORE-2984 the
full browse opens on the Timeline, but a Library's own address is still its Recommended hub, so a
viewer who picks Photos in the sidebar never sees the Timeline until they find the Library pivot.

## What Changes

- In a Library with a Timeline (photos), the full-browse pivot is named "Timeline" and comes first,
  ahead of Recommended; Collections and Categories follow as before.
- The sidebar opens such a Library on its Timeline unless the viewer last used another pivot there
  (the per-Library pivot memory of CORE-2826 still wins).
- On the Library pivot of a Timeline Library, the Media view is first and named "Timeline", and it
  is the view the pivot opens on.
- After a jump the rail keeps naming the month it jumped to while that row stays on top: a month
  can start mid-row, and the row's first item still belongs to the month before.
- A Playwright spec seeds a real Photos-plugin Library dated across 42 months, opens it from the
  sidebar, scrubs the date rail and checks the grid lands on the month within 300 ms.

## Wire impact

None.

## Non-goals

- Changing the photos plugin's hub Layout: Recommended keeps its shelves.
- The tvOS date rail, which lands in beamfall-apple.
