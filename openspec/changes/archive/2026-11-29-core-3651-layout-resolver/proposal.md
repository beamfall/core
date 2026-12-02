## Why

CORE-3651 lets Core resolve the credit and grid options introduced by the plugin SDK v0.4.17. A bundle can describe a role-specific browse section and order or filter a grid without Core knowing the plugin's domain.

## What Changes

- Carry the optional declarations through the Navigation Manifest and Section Source requests.
- Apply declared credit roles, profile playback progress and relation-based ordering before paging.
- Preserve existing source behavior when the options are omitted, including the legacy browse rule for the currently pinned bundle.
