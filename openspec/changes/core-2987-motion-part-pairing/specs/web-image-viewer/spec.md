## ADDED Requirements

### Requirement: Viewer plays a Live Photo's motion clip

The web image viewer SHALL show a localized LIVE badge button on an image whose `media(id)`
read carries a `motionPart`. Holding a press on the still for at least 300 ms without dragging,
or pressing the badge, SHALL play the clip muted and inline over the still. Releasing a hold
SHALL return to the still and SHALL NOT step to a neighbour; the badge plays the clip through.
The still SHALL stay visible until the clip is playing.

#### Scenario: Press and hold plays the clip

- **WHEN** a viewer holds a press on a Live Photo still
- **THEN** the paired clip plays muted over the still
- **AND WHEN** the press is released, the still shows again

#### Scenario: An image without a motion part shows no badge

- **WHEN** the viewer opens an image whose read carries no `motionPart`
- **THEN** no LIVE badge is shown and a press does nothing but pan or swipe
