## Why

CORE-5068 requires six characters for new Profile entry and Restrictions PINs.
The web forms still offer to save shorter values that the server rejects.

## What Changes

Align web enrollment and its localized guidance with the server minimum.
Keep existing PIN verification and the six-step direction mapping unchanged.

## Impact

Manage Restrictions, Manage Profile and Console Profiles share the validator.
No stored credential or wire format changes are needed for this client fix.
