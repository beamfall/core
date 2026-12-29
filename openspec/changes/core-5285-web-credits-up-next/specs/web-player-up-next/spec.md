## ADDED Requirements

### Requirement: Up Next uses an episode's credits range

The Web video player SHALL offer Up Next when an episode enters its existing credits range and the current playback response has a playable successor. The player SHALL identify the range by its marker kind and bounds, independently of its label, opening and closing studio bumpers, and remaining media duration. The available actions SHALL include playing the issued successor immediately and dismissing the card.

#### Scenario: Credits between two studio bumpers

- **WHEN** an episode has a playable successor and an opening studio bumper, a later credits range, and a closing studio bumper
- **THEN** the card appears on entry into the credits range
- **AND** neither bumper independently triggers the credits card

#### Scenario: No successor or delegated playback

- **WHEN** the episode has no playable successor or an active Watch Party host owns this viewer's advance
- **THEN** the local player offers no Up Next transition at credits
- **AND** marker transport keeps its existing policy

### Requirement: A credits transition is cancellable and happens once

The Web player SHALL count down only when the resolved profile autoplay policy allows it. Dismissal SHALL cancel the countdown and suppress the offer for the rest of the current episode, including media end. Leaving the credits range by seeking SHALL cancel an undismissed countdown. The existing Skip Credits action SHALL seek to the marker end, preserving content that follows it. An eligible marked offer SHALL take precedence over automatic credits seeking while it owns the transition. Media end and countdown expiry SHALL share a single advance decision. Existing still-watching and sleep controls SHALL retain precedence.

#### Scenario: Autoplay is disabled

- **WHEN** an eligible episode reaches credits with profile autoplay disabled
- **THEN** the card offers manual play and dismissal without a countdown
- **AND** reaching media end does not advance on its own

#### Scenario: Dismissal survives seeks and media end

- **WHEN** the viewer dismisses the card and then seeks or reaches media end
- **THEN** the card stays hidden and the episode does not advance on its own

#### Scenario: Skip Credits preserves the following scene

- **WHEN** the viewer selects Skip Credits and the range ends before media end
- **THEN** playback seeks to the exact range end
- **AND** the credits countdown no longer advances from the skipped range

#### Scenario: Authored credits include both ending studio bumpers through media end

- **WHEN** one authored credits range contains both ending studio bumpers and ends exactly at media end
- **THEN** Skip Credits seeks to that authored end
- **AND** a dismissed Up Next stays dismissed at media end
- **AND** if the countdown remains active, timer expiry and media end start the successor at most once

#### Scenario: Playback finishes while the card is active

- **WHEN** playback reaches media end during the countdown or just after the viewer selects Play now
- **THEN** the issued successor starts at most once

#### Scenario: No credits range is available

- **WHEN** the episode lacks a usable credits range and has an otherwise eligible successor
- **THEN** the existing late-playback and media-end offer remains available
- **AND** automatic advance still depends on the resolved autoplay policy
