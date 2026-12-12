# BUGREV0926-FU-CORE-GATE-LINUX-CROSSBUILD-1

The gate runs `tools/gate/linux-crossbuild.sh` unscoped (`go build ./...` for linux/amd64 and linux/arm64, CGO off), after the image buildability steps; the preflight lane runs it too. `tools/gate/linux-crossbuild_test.sh` stubs `go`, proves both arches are built, that a failure on either arch exits non-zero naming the file and arch, and that `gate.sh` runs the step unscoped.

- Elapsed on the burn checkout (Mac, Go build cache partly warm, load from a concurrent gate): 61 s wall for both arches.
- Not recorded in this burn: the `go build -overlay` run with the pre-hotfix `devIdentity(stat.Dev)` file, and a selftest red with the step removed.
