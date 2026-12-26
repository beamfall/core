#!/usr/bin/env bash
# gate_host_test.sh — the remote verdict path of script/gate-host.sh (CORE-4852).
#
# Builds a throwaway workspace (core, the workspace repo and every sibling the beamfall recipe
# ships, each with a local "origin"), a host registry naming one ssh host, and a fake ssh on PATH.
# The fake runs git's pushes and the repository setup locally and answers the gate run itself
# with a scripted report, so each case checks what `gate-host.sh gate HOST` (what a routed
# `make gate` runs) does with that report: only a complete, matching, green host run followed by
# green macOS tails may pass.
set -uo pipefail

real=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)

setup() {
tmp=$root/$1
mkdir "$tmp" || exit 1
# gate-host.sh's own temporary files land here too, so nothing outlives the test.
export TMPDIR=$tmp
failures=0
fail() { echo "gate_host_test FAIL: $*" >&2; failures=$((failures + 1)); }

# Isolate git and the slot queues from this machine's configuration and any enclosing gate.
export GIT_CONFIG_NOSYSTEM=1 GIT_CONFIG_GLOBAL=$tmp/gitconfig
git config --file "$GIT_CONFIG_GLOBAL" user.name "Gate Host Test"
git config --file "$GIT_CONFIG_GLOBAL" user.email gate-host-test@example.invalid
git config --file "$GIT_CONFIG_GLOBAL" init.defaultBranch main
# These tiny repositories are deleted on exit. Avoid launching automatic maintenance
# after every fetch, commit and receive while keeping all real Git transfers.
git config --file "$GIT_CONFIG_GLOBAL" maintenance.auto false
git config --file "$GIT_CONFIG_GLOBAL" receive.autoGC false
export BEAMFALL_GATE_SLOT_DIR=$tmp/slots BEAMFALL_GATE_HOSTS=$tmp/hosts.json
unset BEAMFALL_GATE_SLOT_HELD BEAMFALL_GATE_SLOT_LABEL BEAMFALL_GATE_SLOT_NOWAIT GATE_MODE \
  GITHUB_WORKFLOW BEAMFALL_WORKSPACE_ROOT BEAMFALL_SIBLINGS_ROOT BEAMFALL_SIBLINGS_MATCH GATE_BASE_SHA GATE_HEAD_SHA \
  GATE_HOST_LOCAL GATE_HOST_TREE GATE_HOST_MACOS_SKIPS

ws=$tmp/ws core=$tmp/ws/beamfall
new_repo() { # new_repo DIR NAME: a repo with one commit, pushed to its own bare origin
  git init -q "$1" && git init -q --bare "$tmp/origin/$2.git" &&
    git -C "$1" remote add origin "$tmp/origin/$2.git" &&
    echo "$2" >"$1/README" &&
    git -C "$1" add -A && git -C "$1" commit -qm init && git -C "$1" push -q origin HEAD:main
}
new_repo "$ws" beamfall-workspace || exit 1
for sib in beamfall-web beamfall-design-system beamfall-apple beamfall-apple-ui beamfall-android \
  beamfall-android-ui beamfall-windows beamfall-relay; do
  new_repo "$ws/$sib" "$sib" || exit 1
done

# Core: the real gate-host.sh and gate-slot.py, with stand-ins for what the remote path reads.
mkdir -p "$core/script" "$core/tools/gate/linux-host"
command cp -f "$real/script/gate-host.sh" "$real/script/gate-slot.py" "$core/script/"
lh=$core/tools/gate/linux-host
printf 'FROM scratch\n' >"$lh/Dockerfile"
printf 'DEBIAN_IMAGE=debian@sha256:%064d\n' 0 >"$lh/pins.env"
printf 'SECCOMP_MOBY_TAG=docker-v0.0.0\nSECCOMP_MOBY_SHA256=0\n' >"$lh/seccomp.env"
printf '# stand-in\n' >"$lh/seccomp-gate.py"
printf '#!/bin/sh\nexit 0\n' >"$lh/check-pins.sh"
# shellcheck disable=SC2016 # expanded by the stand-ins when they run
printf '#!/bin/sh\necho COMPOSE-TAIL-RAN\nexit "${FAKE_COMPOSE_RC:-0}"\n' >"$core/tools/gate/internet-exposure.sh"
chmod +x "$lh/check-pins.sh" "$core/tools/gate/internet-exposure.sh"
# shellcheck disable=SC2016 # make expands it
printf 'web-ui-e2e-smoke:\n\t@echo E2E-TAIL-RAN; exit $${FAKE_E2E_RC:-0}\n' >"$core/Makefile"
new_repo "$core" beamfall || exit 1
# A branch ahead of main, as a gate on a PR head is.
git -C "$core" checkout -q -b work && echo change >"$core/change" &&
  git -C "$core" add change && git -C "$core" commit -qm change || exit 1

cat >"$BEAMFALL_GATE_HOSTS" <<EOF
{"hosts": {"fake": {"kind": "ssh", "ssh": "fakehost", "root": "$tmp/hostroot", "repos": ["beamfall"]}}}
EOF

# The fake ssh: options dropped, the remote command run here, except the gate run, which reads
# its arguments (host root repo sha tree ...) and prints the report FAKE_SCENARIO names.
mkdir -p "$tmp/bin"
cat >"$tmp/bin/ssh" <<'FAKE'
#!/usr/bin/env bash
while [ $# -gt 0 ]; do
  case $1 in -o|-p|-i|-l|-F) shift 2 ;; -*) shift ;; *) break ;; esac
done
shift # the target
cmd="$*"
case $cmd in
  "bash -s -- "*) ;;
  *) exec bash -c "$cmd" ;;
esac
echo run >>"$FAKE_CALLS"
# host: the real remote script, with stand-ins for Docker and the host tools (fake-host/).
if [ "$FAKE_SCENARIO" = host ]; then
  eval "set -- ${cmd#bash -s -- }"
  exec env PATH="$FAKE_HOSTBIN:$PATH" bash -s -- "$@"
fi
cat >/dev/null
eval "set -- ${cmd#bash -s -- }"
host=$1 repo=$3 sha=$4 tree=$5
e2e="SKIP web UI E2E smoke (pre-gate) elapsed_s=0 (needs a macOS host: goldens)"
compose="SKIP internet-exposure gate elapsed_s=0 (needs a macOS host: no Compose)"
verdict() { echo "gate-host $host $repo $sha rc=$1 seconds=1 log=$host:/runs/x.log"; }
case $FAKE_SCENARIO in
  green) echo "tree=$tree"; echo "$e2e"; verdict 0 ;;
  green-compose) echo "tree=$tree"; echo "$e2e"; echo "$compose"; verdict 0 ;;
  no-verdict) echo "tree=$tree"; echo "$e2e" ;;
  dropped) echo "tree=$tree"; exit 255 ;;
  red) echo "tree=$tree"; echo "$e2e"; verdict 2; exit 2 ;;
  green-then-ssh-error) echo "tree=$tree"; echo "$e2e"; verdict 0; exit 255 ;;
  other-sha) echo "tree=$tree"; echo "$e2e"; echo "gate-host $host $repo 0000000 rc=0 seconds=1 log=x" ;;
  wrong-tree) echo "tree=0000000000000000000000000000000000000000"; echo "$e2e"; verdict 0 ;;
  no-tree) echo "$e2e"; verdict 0 ;;
  unknown-skip) echo "tree=$tree"; echo "$e2e"; echo "SKIP sandbox suite elapsed_s=0 (needs a macOS host: x)"; verdict 0 ;;
  no-e2e-skip) echo "tree=$tree"; verdict 0 ;;
  e2e-out-of-scope) echo "tree=$tree"; echo "SKIP web UI E2E smoke (pre-gate) elapsed_s=0 (no webe2e changes)"; verdict 0 ;;
  head-moves)
    echo "tree=$tree"; echo "$e2e"; verdict 0
    echo moved >"$FAKE_CORE/moved" && git -C "$FAKE_CORE" add moved && git -C "$FAKE_CORE" commit -qm moved ;;
  *) echo "fake ssh: unknown scenario $FAKE_SCENARIO" >&2; exit 99 ;;
esac
FAKE
chmod +x "$tmp/bin/ssh"
export PATH=$tmp/bin:$PATH FAKE_CORE=$core FAKE_CALLS=$tmp/calls

# The host's tools for the real remote script. The fake docker runs no container: `run` records
# its name and pid and answers as FAKE_DOCKER says (hang: sleeps until removed); `rm` records the
# name and kills that "container". flock, chown and tail --pid stand in for what macOS lacks or
# the test user may not do.
hostbin=$tmp/hostbin; mkdir -p "$hostbin" "$tmp/containers"
cat >"$hostbin/docker" <<'FAKE'
#!/usr/bin/env bash
case $1 in
  # (FAKE_SLOW_START: a start slow enough that the watchdog fires before `docker run`.)
  version) [ -z "${FAKE_SLOW_START:-}" ] || sleep 6; echo 0.0.0 ;;
  rm) name=${*: -1}; echo "rm $name" >>"$FAKE_CALLS"
      [ -f "$FAKE_CONTAINERS/$name" ] && kill "$(cat "$FAKE_CONTAINERS/$name")" 2>/dev/null
      rm -f "$FAKE_CONTAINERS/$name" ;;
  run) shift; name= tree=
       while [ $# -gt 0 ]; do
         case $1 in
           --name) name=$2; shift 2 ;;
           -e) case $2 in TREE=*) tree=${2#TREE=} ;; RUN_NS=*) echo "env $2" >>"$FAKE_CALLS" ;; esac; shift 2 ;;
           -v|--security-opt) shift 2 ;;
           -*) shift ;;
           *) break ;;
         esac
       done
       echo "run $name" >>"$FAKE_CALLS"; echo $$ >"$FAKE_CONTAINERS/$name"
       case ${FAKE_DOCKER:-green} in
         # (sleep: a tail that does not wait for the container would read an empty log.)
         green) sleep 0.5; echo "tree=$tree"; echo "SKIP web UI E2E smoke (pre-gate) elapsed_s=0 (needs a macOS host: goldens)" ;;
         red) echo "tree=$tree"; exit 2 ;;
         hang) exec sleep 300 ;;
       esac ;;
  *) echo "fake docker: $*" >&2; exit 99 ;;
esac
FAKE
printf '#!/bin/sh\nexit 0\n' >"$hostbin/flock"
cat >"$hostbin/ps" <<'FAKE'
#!/usr/bin/env bash
# With FAKE_SSHD_PID set, that process stands in for the run's sshd: every other pid is a shell
# whose parent it is. Otherwise the real ps answers.
[ -n "${FAKE_SSHD_PID:-}" ] || exec /bin/ps "$@"
case "$2 $4" in
  "comm= $FAKE_SSHD_PID") echo sshd ;;
  "comm= "*) echo bash ;;
  "ppid= "*) echo "$FAKE_SSHD_PID" ;;
  *) exec /bin/ps "$@" ;;
esac
FAKE
# shellcheck disable=SC2016 # expanded by the stand-in
printf '#!/bin/sh\nexit "${FAKE_CHOWN_RC:-0}"\n' >"$hostbin/chown"
cat >"$hostbin/tail" <<'FAKE'
#!/usr/bin/env bash
# tail -n +1 -f --pid=PID FILE: the whole file once PID has gone.
pid=
for a in "$@"; do case $a in --pid=*) pid=${a#--pid=} ;; esac; done
[ -n "$pid" ] || { echo "fake tail: no --pid" >&2; exit 99; }
while kill -0 "$pid" 2>/dev/null; do sleep 0.1; done
cat "${*: -1}"
FAKE
chmod +x "$hostbin"/*
hostroot=$tmp/hostroot; mkdir -p "$hostroot"
cat "$lh/Dockerfile" "$lh/pins.env" | shasum -a 256 | cut -c1-12 | sed 's/^/beamfall-gate:/' >"$hostroot/image"
echo '{}' >"$hostroot/seccomp.json"
echo "docker-v0.0.0 0 $(shasum -a 256 "$lh/seccomp-gate.py" | cut -d' ' -f1)" >"$hostroot/seccomp.pin"
export FAKE_HOSTBIN=$hostbin FAKE_CONTAINERS=$tmp/containers
}

# check NAME WANT_RC SCENARIO [VAR=VALUE...]: run a routed gate and compare its status; output in $tmp/out
check() {
  local name=$1 want=$2 got
  : >"$FAKE_CALLS"
  ( cd "$core" && export FAKE_SCENARIO=$3 "${@:4}" && script/gate-host.sh gate fake ) >"$tmp/out" 2>&1
  got=$?
  if [ "$got" != "$want" ]; then
    fail "$name: exit $got, want $want"; sed 's/^/    /' "$tmp/out" | tail -n 15 >&2; return 1
  fi
  if [ "$want" = 0 ] && ! grep -q '^gate-host: gate PASS for tree ' "$tmp/out"; then
    fail "$name: exit 0 without the PASS line"; return 1
  fi
  if [ "$want" != 0 ] && grep -q 'gate PASS' "$tmp/out"; then
    fail "$name: printed PASS but exited $got"; return 1
  fi
  return 0
}
has() { grep -q -- "$2" "$tmp/out" || fail "$1: output lacks '$2'"; }
lacks() { ! grep -q -- "$2" "$tmp/out" || fail "$1: output has '$2'"; }

shipping_cases() {
check green 0 green && { has green E2E-TAIL-RAN; lacks green COMPOSE-TAIL-RAN; }
check green-compose 0 green-compose && { has green-compose E2E-TAIL-RAN; has green-compose COMPOSE-TAIL-RAN; }
# What the host shipped: HEAD and main for core, GitHub main as refs/heads/main for a sibling.
sha=$(git -C "$core" rev-parse HEAD) main=$(git -C "$core" rev-parse main)
# Commits and branches go to a namespace of this run's own (the fake host does not run the remote
# script, so nothing drops it here), and nothing lands outside it but a sibling's main.
refs=$(git -C "$tmp/hostroot/repos/beamfall.git" for-each-ref --format='%(refname)')
for c in "$sha" "$main"; do
  grep -qE "^refs/gate-run/[A-Za-z0-9-]+-[0-9]+-[0-9]+/commits/$c\$" <<<"$refs" ||
    fail "green: $c was not shipped to the run namespace"
done
grep -qE '^refs/gate-run/[A-Za-z0-9-]+-[0-9]+-[0-9]+/branches/main$' <<<"$refs" ||
  fail "green: the branches were not shipped to the run namespace"
! grep -qv '^refs/gate-run/' <<<"$refs" || fail "green: refs outside the run namespace: $refs"
[ "$(git -C "$tmp/hostroot/repos/beamfall-web.git" rev-parse refs/heads/main)" = \
  "$(git -C "$ws/beamfall-web" rev-parse HEAD)" ] || fail "green: beamfall-web main was not shipped"
}

verdict_cases() {
# The host run must end with its own verdict line for this sha, matching ssh's status.
check no-verdict 4 no-verdict && { has no-verdict 'no verdict line'; lacks no-verdict E2E-TAIL-RAN; }
check dropped 255 dropped && lacks dropped E2E-TAIL-RAN
check red 2 red && lacks red E2E-TAIL-RAN
check green-then-ssh-error 255 green-then-ssh-error && has green-then-ssh-error 'ssh exited 255'
check other-sha 4 other-sha && lacks other-sha E2E-TAIL-RAN
# ...and report gating the tree it was sent.
check wrong-tree 4 wrong-tree && { has wrong-tree 'did not report gating tree'; lacks wrong-tree E2E-TAIL-RAN; }
check no-tree 4 no-tree && lacks no-tree E2E-TAIL-RAN

# Skipped macOS-only steps: only the two the Mac can run, and core's smoke must be among them.
check unknown-skip 1 unknown-skip && { has unknown-skip 'cannot run here'; lacks unknown-skip E2E-TAIL-RAN; }
check no-e2e-skip 1 no-e2e-skip && has no-e2e-skip 'did not report skipping the web UI E2E smoke'
# A smoke the change cannot reach is skipped there for scope, so the Mac does not run it either.
check e2e-out-of-scope 0 e2e-out-of-scope && lacks e2e-out-of-scope E2E-TAIL-RAN
}

tail_cases() {
# A red local tail fails the gate (make exits 2 for a failed recipe).
check e2e-tail-red 2 green FAKE_E2E_RC=1 && has e2e-tail-red E2E-TAIL-RAN
check compose-tail-red 1 green-compose FAKE_COMPOSE_RC=1 && lacks compose-tail-red E2E-TAIL-RAN
}

checkout_cases() {
# A head that moves during the run is not the head the verdict binds.
check head-moves 2 head-moves && has head-moves 'HEAD moved'
git -C "$core" reset -q --hard HEAD~1

# Uncommitted work: refused before anything reaches the host.
echo dirty >"$core/untracked"
check dirty-untracked 2 green && { has dirty-untracked 'uncommitted or untracked'; [ ! -s "$FAKE_CALLS" ] || fail "dirty-untracked: the host was asked to gate"; }
command rm -f "$core/untracked"
echo edit >>"$core/change"
check dirty-modified 2 green && { [ ! -s "$FAKE_CALLS" ] || fail "dirty-modified: the host was asked to gate"; }
git -C "$core" checkout -q -- change

# A caller's own workspace (manifest, contract registry) is not what the host gates against.
check workspace-root 2 green BEAMFALL_WORKSPACE_ROOT="$ws" &&
  { has workspace-root 'BEAMFALL_WORKSPACE_ROOT is set'; [ ! -s "$FAKE_CALLS" ] || fail "workspace-root: the host was asked to gate"; }
}

host_cases() {
# The real remote script: a green run gates in a container that is removed afterwards...
check host-green 0 host && { has host-green E2E-TAIL-RAN; grep -q '^rm beamfall-gate-' "$FAKE_CALLS" || fail "host-green: the container was not removed"; }
# ...that fetched from its own namespace, which the host drops from every repo afterwards.
ns=$(sed -n 's/^env RUN_NS=//p' "$FAKE_CALLS")
case $ns in refs/gate-run/?*) ;; *) fail "host-green: no run namespace reached the container ($ns)" ;; esac
for r in "$hostroot"/repos/*.git; do
  [ -z "$(git -C "$r" for-each-ref "$ns/" refs/gate/)" ] || fail "host-green: $(basename "$r") kept the run's refs"
done
# ...a host without this commit's image starts nothing and still drops the run's refs...
# (Drop what the fake-host runs above left: they do not run the remote script.)
for r in "$hostroot"/repos/*.git; do
  git -C "$r" for-each-ref --format='delete %(refname)' refs/gate-run/ | git -C "$r" update-ref --stdin
done
command cp -f "$hostroot/image" "$tmp/image"
echo beamfall-gate:stale >"$hostroot/image"
if check host-stale-image 3 host; then
  has host-stale-image 'that this commit builds'
  for r in "$hostroot"/repos/*.git; do
    [ -z "$(git -C "$r" for-each-ref refs/gate-run/)" ] || fail "host-stale-image: $(basename "$r") kept the run's refs"
  done
fi
command cp -f "$tmp/image" "$hostroot/image"
# ...a red one fails...
check host-red 2 host FAKE_DOCKER=red && lacks host-red E2E-TAIL-RAN
# ...an account that cannot give /work to the gate user starts nothing...
if check host-chown 3 host FAKE_CHOWN_RC=1; then
  grep -q 'ssh in as root or uid 1000' "$tmp/out" || fail "host-chown: no account message"
  ! grep -q '^run beamfall-gate-' "$FAKE_CALLS" || fail "host-chown: a container started"
fi
}

disconnect_cases() {
# A caller that goes away mid-run takes its container with it.
( cd "$core" && FAKE_SCENARIO=host FAKE_DOCKER=hang script/gate-host.sh gate fake ) >"$tmp/out" 2>&1 &
caller=$!
container=
for _ in $(seq 300); do
  for f in "$FAKE_CONTAINERS"/beamfall-gate-*; do [ -e "$f" ] && container=$f; done
  [ -n "$container" ] && break; sleep 0.1
done
if [ -z "$container" ]; then
  fail "host-disconnect: the container never started"; kill "$caller" 2>/dev/null
else
  cpid=$(cat "$container")
  # What the remote side sees when ssh goes: its shell is stopped (the watchdog's case ends the same).
  remote_pid=$(sed -n 's/.* pid=\([0-9]*\) .*/\1/p' "$hostroot/locks/gate.holder")
  kill -TERM "$remote_pid"
  wait "$caller" && fail "host-disconnect: the gate passed"
  [ ! -e "$container" ] || fail "host-disconnect: the container was not removed"
  ! kill -0 "$cpid" 2>/dev/null || { fail "host-disconnect: the container still runs"; kill "$cpid"; }
  ! ls -d "$hostroot"/tmp/beamfall-gate-* >/dev/null 2>&1 || fail "host-disconnect: the run's /tmp is left"
  ! grep -q 'gate PASS' "$tmp/out" || fail "host-disconnect: printed PASS"
fi

# ...and when the connection itself goes, the remote shell still running (nothing hangs it up),
# the sshd watchdog removes the container.
sleep 300 & sshd=$!
( cd "$core" && FAKE_SCENARIO=host FAKE_DOCKER=hang FAKE_SSHD_PID=$sshd script/gate-host.sh gate fake ) >"$tmp/out" 2>&1 &
caller=$!
container=
for _ in $(seq 300); do
  for f in "$FAKE_CONTAINERS"/beamfall-gate-*; do [ -e "$f" ] && container=$f; done
  [ -n "$container" ] && break; sleep 0.1
done
if [ -z "$container" ]; then
  fail "host-watchdog: the container never started"; kill "$caller" "$sshd" 2>/dev/null
else
  cpid=$(cat "$container")
  remote_pid=$(sed -n 's/.* pid=\([0-9]*\) .*/\1/p' "$hostroot/locks/gate.holder")
  kill -0 "$remote_pid" 2>/dev/null || fail "host-watchdog: the remote shell had already ended"
  kill "$sshd"; wait "$sshd" 2>/dev/null
  for _ in $(seq 100); do [ -e "$container" ] || break; sleep 0.1; done
  [ ! -e "$container" ] || fail "host-watchdog: the watchdog did not remove the container"
  grep -q "ssh went away; removing ${container##*/}" "$hostroot/runs/aborts.log" 2>/dev/null ||
    fail "host-watchdog: no abort record"
  wait "$caller" && fail "host-watchdog: the gate passed"
  ! kill -0 "$cpid" 2>/dev/null || { fail "host-watchdog: the container still runs"; kill "$cpid"; }
  ! grep -q 'gate PASS' "$tmp/out" || fail "host-watchdog: printed PASS"
fi

# ...and ssh going during the start, before `docker run`, starts no gate: the watchdog stops the shell.
sleep 300 & sshd=$!
: >"$FAKE_CALLS"; command rm -f "$hostroot/locks/gate.holder"
( cd "$core" && FAKE_SCENARIO=host FAKE_DOCKER=hang FAKE_SLOW_START=1 FAKE_SSHD_PID=$sshd script/gate-host.sh gate fake ) >"$tmp/out" 2>&1 &
caller=$!
for _ in $(seq 300); do [ -s "$hostroot/locks/gate.holder" ] && grep -q "pid=" "$hostroot/locks/gate.holder" && break; sleep 0.1; done
sleep 0.5; kill "$sshd"; wait "$sshd" 2>/dev/null
# A shell sleeping in a child would orphan that child when we stop the guard.
python3 -c 'import os, signal, sys, time; time.sleep(20); os.kill(int(sys.argv[1]), signal.SIGTERM)' "$caller" & guard=$!
wait "$caller" && fail "host-watchdog-start: the gate passed"
kill "$guard" 2>/dev/null; wait "$guard" 2>/dev/null
! grep -q '^run beamfall-gate-' "$FAKE_CALLS" || fail "host-watchdog-start: a container started after ssh went"
for f in "$FAKE_CONTAINERS"/beamfall-gate-*; do
  [ -e "$f" ] || continue; fail "host-watchdog-start: container ${f##*/} left"; kill "$(cat "$f")" 2>/dev/null; command rm -f "$f"
done
}

run_cases() {
  setup "$1"
  case $1 in
    host) shipping_cases; host_cases; checkout_cases ;;
    verdicts) verdict_cases ;;
    disconnect) tail_cases; disconnect_cases ;;
    *) exit 1 ;;
  esac
  if [ "$failures" -ne 0 ]; then echo "gate_host_test: $failures failure(s)" >&2; exit 1; fi
  return 0
}

# Three independent workspaces, including separate origins, host roots and slot queues.
# Keep the shipping assertions and the real host cleanup in the same workspace.
root=$(mktemp -d "${TMPDIR:-/tmp}/gate-host-test.XXXXXX") || exit 1
trap 'rm -rf "$root"' EXIT
# Give each job its own process group. Disable job control inside
# each worker so even the simulated hung containers stay in that group.
cancel_cases() {
  trap '' HUP INT TERM
  kill -KILL %1 2>/dev/null
  kill -KILL %2 2>/dev/null
  kill -KILL %3 2>/dev/null
  wait
  exit 1
}
trap cancel_cases HUP INT TERM
set -m
# Bash 3.2 can exec the first external "command" in a bare background function.
# Keep an explicit continuation and require proof that each group reached the end.
( set +m; run_cases host && : >"$root/host/passed" ) & host_pid=$!
( set +m; run_cases verdicts && : >"$root/verdicts/passed" ) & verdict_pid=$!
( set +m; run_cases disconnect && : >"$root/disconnect/passed" ) & disconnect_pid=$!
rc=0
wait "$host_pid" || rc=1
wait "$verdict_pid" || rc=1
wait "$disconnect_pid" || rc=1
[ "$rc" = 0 ] && [ -f "$root/disconnect/passed" ] && [ -f "$root/host/passed" ] && [ -f "$root/verdicts/passed" ] || exit 1
echo "gate_host_test: ok"
