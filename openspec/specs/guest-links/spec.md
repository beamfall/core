# guest-links Specification

## Purpose

Let an admin share one `Media` or `Entity` with someone who has no approved device, through a link with
a password and an expiry, while that guest reaches nothing else on the server.

## Requirements

### Requirement: Create a guest link

The server SHALL let a current Admin Session create a guest link for exactly one `Media` or one
`Entity`. A link SHALL have a password of at least 8 characters and an expiry no more than 30 days
away, 48 hours by default. The server SHALL store the password only as a slow salted hash. The link
address SHALL contain an unguessable identifier and SHALL NOT contain the password or the title.

#### Scenario: Admin creates a link
- **WHEN** an admin creates a link for a visible item with a valid password and no expiry
- **THEN** the link expires in 48 hours and allows one viewer at a time

#### Scenario: Not an admin
- **WHEN** a session without a current Admin Session tries to create, list or stop guest links
- **THEN** the server refuses

#### Scenario: Restricted or encrypted item
- **WHEN** the item is in a restricted or encrypted Library
- **THEN** the server refuses to create the link

### Requirement: Open a guest link with its password

The server SHALL reveal nothing about the shared item before the password is accepted. An unknown,
expired or stopped link and a wrong password SHALL get the same answer. Password attempts SHALL be
throttled for each link, whatever address they come from, and one link SHALL have at most one password
check running at a time. Opening a link SHALL NOT enroll a device, create a Profile or depend on the
remote enrollment setting.

#### Scenario: Correct password
- **WHEN** a guest enters the correct password for an active link
- **THEN** the server returns a guest credential for that link only

#### Scenario: Wrong password
- **WHEN** a guest enters a wrong password
- **THEN** the answer matches the one for a link that does not exist

#### Scenario: Repeated wrong passwords
- **WHEN** wrong passwords for one link repeat from different addresses
- **THEN** further attempts are refused until a waiting period ends, even with the right password, and an address that opens nothing is refused in the same way

#### Scenario: Slow guessing
- **WHEN** wrong passwords for one link continue for hours, each sent when the last wait ends
- **THEN** the wait stays at its longest until six hours pass without a guess or the right password is entered

#### Scenario: Flood of made-up addresses
- **WHEN** someone keeps trying addresses the server never issued
- **THEN** the server soon refuses them without checking a password or storing anything

#### Scenario: Remote enrollment is off
- **WHEN** a guest opens a link through the relay while remote enrollment is off
- **THEN** the link works and no device is enrolled

### Requirement: Answer a guest over the relay only after the link verifies

The server SHALL verify the secret in a guest link's address before it answers a relayed request for
that link's page, while the relay answers only approved devices. A link verifies while it can be
opened, or while a guest is finishing the item they were watching when it expired. The password page
SHALL be sent only for a verified link; any other SHALL end without an HTTP response.

#### Scenario: Valid link
- **WHEN** a visitor without an approved device opens an active guest link over the relay
- **THEN** the server sends the password page, and then the files that page needs

#### Scenario: Unknown, expired or stopped link
- **WHEN** a visitor opens an unknown, expired or stopped guest link over the relay
- **THEN** the connection ends without an HTTP response

### Requirement: Limit what a verified link opens over the relay

The server SHALL answer a relayed request for the web app's files or the guest routes only for a browser
that holds the secret of a verified link, while the relay answers only approved devices. The guest
routes SHALL also answer a guest credential this server issued. Admission SHALL NOT replace the
password or the authorization of the route itself.

#### Scenario: Files without a link
- **WHEN** a visitor without a verified link requests a file of the web app over the relay
- **THEN** the connection ends without an HTTP response

#### Scenario: Password over the relay
- **WHEN** the page of a verified link sends the password over the relay
- **THEN** the server checks it and answers, whichever other links that browser has opened

#### Scenario: Verified link on another route
- **WHEN** a browser that holds a verified link requests any page or route outside the guest surface over the relay
- **THEN** the connection ends without an HTTP response

#### Scenario: Link stopped while a guest watches
- **WHEN** a guest's page asks over the relay whether its stopped link is still active
- **THEN** the server refuses it with an answer, so the player closes

### Requirement: Confine a guest to the shared item

A guest credential SHALL work only on the guest routes. It SHALL allow the guest to see and play the
shared `Media`, or the `Media` inside the shared `Entity`, including `Media` added later. Every other
route SHALL refuse it, including browsing, search, Profiles, downloads and administration.

#### Scenario: Another item
- **WHEN** a guest asks to play `Media` outside the link
- **THEN** the server answers as if that `Media` does not exist

#### Scenario: Shared item trashed during playback
- **WHEN** an admin trashes the shared item, or the part of it that a guest is watching
- **THEN** the server ends the stream in progress and refuses later requests for it
- **AND** the guest page closes the player and says the item is not available

#### Scenario: Media without a file on the server
- **WHEN** the shared `Entity` holds `Media` that plays only from another origin, such as a live source, or `Media` whose file is missing
- **THEN** the guest does not see it, and a link to that `Media` alone cannot be created

#### Scenario: Another route
- **WHEN** a guest credential is presented to any route outside the guest surface
- **THEN** the server refuses it

#### Scenario: Media added later
- **WHEN** new `Media` joins the shared `Entity` while the link is active
- **THEN** the guest can play it

### Requirement: Limit viewers

A guest link SHALL limit how many guests can watch at once: one by default and at most five. A
guest's browser and the receiver they cast to SHALL count as one viewer. One guest SHALL NOT hold more
than two conversions, and leaving an item SHALL end its conversions. When the server has too
few free conversion slots, a signed-in viewer SHALL take the slots guests hold, for live TV as well.

#### Scenario: Signed-in viewer needs a slot
- **WHEN** guests hold every conversion slot, or every process the server allows, and a signed-in viewer starts a title that needs converting
- **THEN** the viewer's conversion starts and a guest's ends

#### Scenario: Limit reached
- **WHEN** another guest starts playback on a link that has reached its limit
- **THEN** playback is refused with a message that the link is in use

#### Scenario: The first viewer leaves
- **WHEN** the first viewer has been gone for a short time
- **THEN** another guest can start

### Requirement: End access at expiry

After expiry the server SHALL refuse new opens and new playback. A guest who is watching at expiry
SHALL be able to finish that `Media`, for at most 4 hours. The guest page SHALL show the end time.

#### Scenario: Watching at expiry
- **WHEN** a link expires while a guest is watching
- **THEN** that `Media` keeps playing for up to 4 hours, and no other `Media` can start

#### Scenario: Not watching at expiry
- **WHEN** a guest returns after expiry without having watched in the 10 minutes before
- **THEN** the server refuses

#### Scenario: Player closed just before expiry
- **WHEN** a guest closes or reloads the player and returns within 10 minutes, after the link has expired
- **THEN** the same `Media` can start again within the 4 hours, and no other `Media` can

### Requirement: Stop a guest link

An admin SHALL be able to list guest links and stop any of them. Stopping a link SHALL refuse every
later request for it and end playback in progress, including on a receiver and after expiry.

#### Scenario: Stopped during playback
- **WHEN** an admin stops a link while a guest is watching
- **THEN** the server ends streams in progress and refuses later requests for them

#### Scenario: Backup restored
- **WHEN** an administrator restores a backup that holds guest links
- **THEN** none of those links or their guests are restored

### Requirement: Cast from the guest page

The guest page SHALL offer casting for video. The receiver SHALL get receiver-bound stream tokens
and no guest credential.

#### Scenario: Cast
- **WHEN** a guest casts the shared item
- **THEN** the receiver plays it from signed media addresses under the same link rules

#### Scenario: Another tab is casting
- **WHEN** another tab of the same site already casts something else
- **THEN** the guest player keeps playing locally and closing it leaves that cast running, unless the guest cast from it

### Requirement: Record guest link activity

The server SHALL record in the admin activity log when a guest link is created, opened, refused for
a wrong password, played and stopped. Opens, refusals and plays recorded for one link SHALL be limited,
so a guest cannot fill the log. Records SHALL NOT contain the password, the guest credential or the
link address.

#### Scenario: Failed password
- **WHEN** a guest enters a wrong password for an existing link
- **THEN** the activity log records the refusal without the password
