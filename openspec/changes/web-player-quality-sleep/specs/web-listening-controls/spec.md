## ADDED Requirements

### Requirement: Sleep timer for video

The web video player's settings sheet SHALL offer the sleep timer with Off, 15, 30, 45 and 60
minutes and When this item ends. On expiry it SHALL pause playback with the same fade as the audio
stage. A minutes timer SHALL carry on into the next item; an end-of-item timer SHALL end with its
item, and while it is armed the player SHALL NOT count down Up Next or ask whether the viewer is
still watching. A watch party or karaoke session SHALL hide the timer.

#### Scenario: Timer carries into the next episode

- **WHEN** the viewer arms 15 minutes and the next episode starts after 5 minutes
- **THEN** the timer keeps counting and pauses the next episode with the fade 10 minutes later

#### Scenario: Cancel

- **WHEN** the viewer chooses Off while a timer is armed
- **THEN** the timer stops and playback continues

#### Scenario: End of item holds Up Next

- **WHEN** the viewer arms When this item ends on a video with a next item
- **THEN** no Up Next countdown starts and playback pauses at the item's end
