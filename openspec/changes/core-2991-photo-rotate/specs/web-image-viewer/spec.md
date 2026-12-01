## MODIFIED Requirements

### Requirement: Viewer image controls

Z, a double click and the wheel SHALL zoom; dragging SHALL pan a zoomed image; 0 SHALL reset zoom
and any look-only rotation; R SHALL rotate a quarter turn clockwise; F SHALL toggle the Profile's
favourite for the Media; I SHALL toggle an info pane with the title, year and plugin-declared
fields. Every control SHALL be a keyboard-focusable button with an accessible name.

#### Scenario: Favourite toggles

- **WHEN** the viewer presses F on an item that is not a favourite
- **THEN** the client sends `setFavorite` with `favorite: true` and the favourite control shows
  the item as a favourite

#### Scenario: Unknown item

- **WHEN** the server answers `media(id)` with "unknown media"
- **THEN** the viewer shows "Not available" and no image

## ADDED Requirements

### Requirement: Viewer saves rotation

On a device with the manager role, R and the Rotate control SHALL save the next quarter turn as
the photo's orientation override through `setMediaRotation` and show the re-derived preview once
the server returns it. A failed save SHALL put the previous turn back and say so. On other
devices they SHALL turn the view without saving it.

#### Scenario: Manager rotate is saved

- **WHEN** the viewer presses R on a photo on a manager device
- **THEN** the client sends `setMediaRotation` with the next quarter turn and shows the photo
  turned

#### Scenario: Failed rotate is put back

- **WHEN** `setMediaRotation` fails
- **THEN** the photo returns to its previous turn and a toast says the rotation was not saved
