## Implementation and verification
- [x] 1. Establish a shared library and plugin capability contract.
- [x] 2. Implement authorized catalog parity and shared presentation.
- [x] 3. Unify playback, queue actions and source resolution.
- [x] 4. Bind personal actions and history to the viewing profile.
- [x] 5. Verify music, video and book features across sources.
- [x] 6. Retire duplicate paths and enforce the three-mode test matrix.

## Preview verification scope

The source matrix covers local, linked and merged fixtures for each of the
three plugins. Run the viewer source, queue, detail, library, radio and
player tests, the guest profile middleware tests and the Circle viewer Go tests.
The live preview uses the currently installed owner. Indexed catalog reads,
station generation and discovery require an owner advertising those capabilities.
Deployment and the combined integration gate remain separate from preview checks.
