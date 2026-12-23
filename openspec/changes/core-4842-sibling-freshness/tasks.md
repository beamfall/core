# Tasks

- [x] 1.1 `cmd/featurecheck`: resolve sibling scan roots under `BEAMFALL_SIBLINGS_ROOT`, log each
      root's commit, `-siblings-fresh` with equal and contains modes
- [x] 1.2 `cmd/featurecheck/siblings_test.go`: root override, default layout, equal, contains and
      cannot-check cases against local bare remotes
- [x] 1.3 `make sibling-freshness` and its call in `tools/gate/gate-entry.sh`; gate entry tests
      list the new prerequisite
- [x] 1.4 Workspace `script/fresh-siblings.sh`: a layout clone's origin is the sibling's GitHub
      remote, so fetching main there reads GitHub main (workspace branch
      `claude/core-4842-fresh-siblings-github`)
