## Why
CORE-4565 puts shared libraries in normal navigation. A single server library still asks the viewer to choose the same source on every item.
## What Changes
Use normal library display controls, item details and playback affordances in a single authorized peer library. Keep source selection in merged views.
## Impact
Preview web viewer only. No change to grants, peer requests or playback transport.
- CORE-4726. Allow independent server disclosure in the sidebar.
- CORE-4726. Store separate library orders for merged and peer sections.
- CORE-4726. Reorder server sections and Merged Libraries together.
- CORE-4726. Hide or restore individual server sections without changing library access or membership.
- CORE-4726. Independent library visibility and quality-aware playback ordering in merged details.
