# Tasks

- [x] 1.1 `script/gate-slot.py`: add `pregate` subcommand (`-- COMMAND`, `--record`, `--check`),
      head + working-tree receipt storage in `<slot-dir>/pregate/`, and enqueue enforcement
      (`--require-pregate` / `--no-require-pregate` / `BEAMFALL_GATE_SLOT_REQUIRE_PREGATE` /
      automatic when `Makefile` defines `pregate:`) with exit 65 `PREGATE_REQUIRED`
- [x] 1.2 `tools/gate/gate_latest.py`: propagate `PregateRequiredError` from `take_machine_slot`
      and exit 65 instead of queueing or falling back
- [x] 1.3 `Makefile`: add fast `pregate` / `pregate-body` targets (format, lint, static
      ratchets/policies, no build-heavy steps) wired through `script/gate-slot.py pregate`
- [x] 1.4 `script/gate_slot_test.py`: test pregate receipt recording, revocation on failure,
      refusal on missing/stale-head/stale-worktree/wrong-repo receipt, acceptance on matching
      receipt, re-entry bypass, coordinator refusal, and sibling `gate_slot_test.sh` compatibility
- [x] 1.5 Document `make pregate` and pregate receipts in `docs/architecture/TESTING.md`
