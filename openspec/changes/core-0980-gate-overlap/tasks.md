# Tasks

- [x] 1.1 `tools/gate/gate.sh`: read host capacity, choose and print the layout, run the two lanes
- [x] 1.2 `tools/gate/gate_go_lanes_test.sh`: layouts, detection failure, failures, reuse, interruption
- [x] 1.3 `tools/gate/gate_scope_test.sh`: the serial and overlapped forms run the same command
- [x] 1.4 Document the layouts in `docs/architecture/TESTING.md`
- [x] 1.5 Measure an overlapped run on the Linux gate host before landing
- [x] 1.6 Give parallel steps the serial launch, verdict and abort handling, and one output writer

CORE-0980 stays open after this lands: its acceptance criteria (two layouts compared, five consecutive
runs, causes of the slow secret-scan and support script steps) are not met here. See the proposal.

## Measured

32-CPU Linux host at 4d3784e77, nothing reused:

- Both lanes together: 1288 s. Coverage took 1287 s and `race-short` 1071 s. A serial run is about
  the sum of the two lanes.
- The `cmd/beamfall` race suite took 688 s of its 1800 s limit.
- Available memory never fell below 26.2 GiB.
- Not measured: a diff that changes a heavy package. The rule that keeps that case serial stays.
