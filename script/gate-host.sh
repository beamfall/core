#!/usr/bin/env bash
# gate-host.sh — send a gate to another gate host (CORE-4852).
#
#   gate-host.sh hosts                    list the registry's hosts and the repos each may gate
#   gate-host.sh pick                     print the host this checkout's gate should use now
#   gate-host.sh route [HOST|auto|local|--clear|--resolve]
#                                         show or set where `make gate` runs for this worktree;
#                                         --resolve prints the host it would use now
#   gate-host.sh run [--host HOST|auto] [--target T]
#                                         run this checkout's gate for HEAD on HOST and return
#                                         its status; on a remote host that is the host's steps
#                                         only, never a landing verdict (use a routed `make gate`)
#   gate-host.sh gate HOST                what `make gate` runs when routed to HOST
#
# Hosts come from the registry at BEAMFALL_GATE_HOSTS (default ~/.beamfall/gate-hosts.json;
# see tools/gate/linux-host/gate-hosts.example.json). The Mac is the "local" host and may gate
# any repo. An "ssh" host runs the image tools/gate/linux-host/provision.sh built there, inside
# docker, and only for the repos it lists that this script has a Linux recipe for.
#
# Each host has its own gate-slot.py queue (`gate-slot.py --host H`), held on this machine for
# as long as the remote run lasts, so one gate runs per host and a gate on another host does not
# wait for this machine's slot. The host also takes its own lock, in case two machines share it.
#
# A run ships exactly HEAD, plus the workspace repo and each sibling at its origin/main fetched
# from GitHub here, over ssh into bare repositories on the host: GitHub credentials stay on this
# machine. Each sibling's refs/heads/main there is that GitHub main, which the gate's
# sibling-freshness check reads in place of GitHub (BEAMFALL_SIBLINGS_REMOTE_PREFIX). It refuses a checkout with uncommitted or untracked changes, because the host can only
# gate commits, and it compares the tree the host gated with HEAD's.
#
# Receipts: corvint-tasks runs `make gate` on this machine. In a worktree routed to a Linux host
# (`route HOST`, a file in the worktree's git directory, so it is never committed and needs no
# environment variable), `make gate` runs `gate-host.sh gate`: `make gate-linux` on the host,
# then the macOS-only steps here in this machine's slot (today the web UI E2E smoke, whose
# goldens are macOS-rendered). Its status is the gate's status for the same tree, so the receipt
# corvint-tasks records binds that tree. `route auto` picks a host when the gate starts.
# A release gate (GATE_MODE=release) is never routed: it runs on the Mac.
#
# Exit status: the gate's own; 2 for usage errors or a refused checkout; 3 when the host could
# not be prepared or reached; 4 when the host ended without a verdict line.
set -uo pipefail

usage() { sed -n '3,14p' "$0" | sed 's/^# \{0,1\}//' >&2; exit 2; }
die() { echo "gate-host: $1" >&2; exit "${2:-3}"; }

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
registry=${BEAMFALL_GATE_HOSTS:-$HOME/.beamfall/gate-hosts.json}

toplevel=$(git rev-parse --show-toplevel 2>/dev/null) || die "not inside a git checkout" 2
common=$(cd "$toplevel" && cd "$(git rev-parse --git-common-dir)" && pwd)
# The workspace root is two levels above the shared .git directory, for worktrees too.
workspace=$(dirname "$(dirname "$common")")
repo=$(basename "$(dirname "$common")")
route_file=$(cd "$toplevel" && git rev-parse --path-format=absolute --git-path beamfall-gate-host)

# The Linux recipe per repo: siblings it reads, a preparation step and its gate target. A repo
# missing here gates on the Mac only. "." is the workspace repo (the cross-repo steps read its
# registry).
recipe() {
  case $1 in
    beamfall)
      # Every sibling the Mac's gate reads, so a sibling's absence never turns a step into a skip.
      siblings=". beamfall-web beamfall-design-system beamfall-apple beamfall-apple-ui"
      siblings="$siblings beamfall-android beamfall-android-ui beamfall-windows beamfall-relay"
      # Read when present (the App Store firewall and secret scans skip a missing one): shipped
      # whenever this machine has them, so the host scans what the Mac would.
      optional="beamfall-apple-mobile-tv beamfall-tizen beamfall-roku beamfall-webos"
      prepare="npm --prefix internal/web/app ci --no-audit --no-fund"
      target=gate-linux ;;
    *) return 1 ;;
  esac
}

host_field() { # host_field HOST FIELD: one field of a registry host, empty when absent
  python3 - "$registry" "$1" "$2" <<'PY'
import json, sys
try:
    hosts = json.load(open(sys.argv[1]))["hosts"]
except (OSError, ValueError, KeyError) as error:
    sys.exit(f"gate-host: cannot read the host registry {sys.argv[1]}: {error}")
host = hosts.get(sys.argv[2])
if host is None:
    sys.exit(f"gate-host: no host {sys.argv[2]} in {sys.argv[1]}")
value = host.get(sys.argv[3], "")
print(" ".join(value) if isinstance(value, list) else value)
PY
}

eligible_hosts() { # remote hosts that may gate this repo, in registry order
  recipe "$repo" || return 0
  python3 - "$registry" "$repo" <<'PY'
import json, sys
try:
    hosts = json.load(open(sys.argv[1]))["hosts"]
except (OSError, ValueError, KeyError):
    sys.exit(0)
for name, host in hosts.items():
    if host.get("kind") == "ssh" and sys.argv[2] in host.get("repos", []):
        print(name)
PY
}

slot_free() { # slot_free HOST: true when HOST's gate-slot queue on this machine is empty
  local status
  status=$(python3 "$here/gate-slot.py" status --host "$1" 2>/dev/null) || return 1
  [[ $status == *": free" ]]
}

pick() {
  local h
  for h in $(eligible_hosts); do
    if slot_free "$h"; then echo "$h"; return; fi
  done
  echo local
}

# A release gate must run every required step in one place and rejects skips: never split it.
# Any GATE_MODE but normal stays on the Mac: the host does not receive it, and gate.sh there
# would neither run a release gate nor reject a mode the Mac refuses.
release_mode() { [[ "${GATE_MODE:-normal}" != normal || "${GITHUB_WORKFLOW:-}" == release-gate ]]; }
# A host gates the siblings' GitHub main and its own diff scope. A caller that lays out siblings
# itself (a merge train's main plus PR merges), names its own workspace (manifest and contract
# registry) or pins the scope range would get a verdict on a different layout, so such a gate
# stays on the Mac. Prints the first variable set.
custom_layout() {
  local v
  for v in BEAMFALL_WORKSPACE_ROOT BEAMFALL_SIBLINGS_ROOT BEAMFALL_SIBLINGS_MATCH GATE_BASE_SHA GATE_HEAD_SHA; do
    [ -z "${!v:-}" ] || { echo "$v"; return 0; }
  done
  return 1
}

resolve() { # resolve HOST|auto: a concrete host name
  case $1 in
    auto) pick ;;
    local|mac) echo local ;;
    *) [ "$(host_field "$1" kind)" = ssh ] || die "$1 is not an ssh host in $registry" 2
       case " $(host_field "$1" repos) " in
         *" $repo "*) ;;
         *) die "$1 does not list $repo in $registry; gate it on the Mac" 2 ;;
       esac
       echo "$1" ;;
  esac
}

require_clean() {
  local dirty
  dirty=$(git -C "$toplevel" status --porcelain --untracked-files=normal) || die "git status failed" 2
  if [ -n "$dirty" ]; then
    printf '%s\n' "$dirty" | head -10 >&2
    die "uncommitted or untracked changes: a gate host gates commits only; commit them or gate here" 2
  fi
}

# BEGIN verdict-check (as in the workspace's script/wsl-gate.sh, CORE-4291)
remote_verdict() { # remote_verdict <verdict line prefix> <captured stdout file> <ssh rc>
  local line n
  line=$(grep -F -- "$1" "$2" 2>/dev/null | grep -E ' rc=[0-9]+( |$)' | tail -n 1)
  if [ -z "$line" ]; then
    echo "gate-host: no verdict line '$1...rc=N' from the host (ssh rc=$3): the run did not finish; treat as failed, not as a pass" >&2
    if [ "$3" -ne 0 ]; then return "$3"; else return 4; fi
  fi
  n=${line##* rc=}; n=${n%% *}
  if [ "$n" -ne 0 ]; then return "$n"; fi
  if [ "$3" -ne 0 ]; then
    echo "gate-host: verdict rc=0 but ssh exited $3; treating as failed" >&2
    return "$3"
  fi
  return 0
}
# END verdict-check

# Run ssh as a child we can stop: on INT, TERM or HUP stop it, which drops the connection and so
# fires the host's guard, which removes the container.
run_remote() {
  local pid rc
  ssh "$@" <&0 &
  pid=$!
  # $out is remote()'s output file; take it along, since the EXIT trap does not know it.
  # The tee behind it writes $out.done after ssh ends: give it a moment so nothing is left behind.
  # Close our end of its pipe first, or tee sees no EOF until this shell exits.
  trap 'kill -TERM "$pid" 2>/dev/null; wait "$pid" 2>/dev/null; exec >&-
        for _ in 1 2 3 4 5 6 7 8 9 10; do [ -e "${out:-}.done" ] && break; sleep 0.1; done
        rm -f "${out:-}" "${out:-}.done"; exit 143' INT TERM HUP
  wait "$pid"; rc=$?
  trap - INT TERM HUP
  return $rc
}

# remote HOST TARGET: gate HEAD on HOST. Runs under HOST's slot (see run_on).
remote() {
  local host=$1 gate_target=$2 ssh_target root cpus memory sha tree main pins sib url sibsha out rc
  ssh_target=$(host_field "$host" ssh) && root=$(host_field "$host" root) || exit 3
  cpus=$(host_field "$host" cpus); memory=$(host_field "$host" memory)
  [ -n "$ssh_target" ] && [ -n "$root" ] || die "host $host needs ssh and root in $registry" 2
  sha=$(git -C "$toplevel" rev-parse HEAD) && tree=$(git -C "$toplevel" rev-parse 'HEAD^{tree}') || exit 3
  [ -z "${GATE_HOST_TREE:-}" ] || [ "$tree" = "$GATE_HOST_TREE" ] ||
    die "HEAD moved before the host run started; gate the new head" 2
  local ssh_opts=(-o BatchMode=yes -o ConnectTimeout=20 -o ServerAliveInterval=30 -o ServerAliveCountMax=4)

  push() { # push <checkout> <repo name> <refspec>...
    local dir=$1 name=$2; shift 2
    GIT_SSH_COMMAND="ssh ${ssh_opts[*]}" git -C "$dir" push -q -f "ssh://$ssh_target$root/repos/$name.git" "$@" ||
      die "push of $name to $host failed"
  }
  local opt
  for opt in ${optional:-}; do [ ! -e "$workspace/$opt/.git" ] || siblings="$siblings $opt"; done
  # shellcheck disable=SC2029 # the names expand here on purpose
  ssh "${ssh_opts[@]}" "$ssh_target" "set -e; for r in beamfall-workspace $repo ${siblings//./}; do
      [ -d $root/repos/\$r.git ] || git init -q --bare $root/repos/\$r.git; done" ||
    die "cannot prepare the repositories on $host"

  # The gate scopes its steps by the diff against main: ship this checkout's origin/main too.
  url=$(git -C "$toplevel" remote get-url origin)
  git -C "$toplevel" fetch -q "$url" +refs/heads/main:refs/remotes/origin/main ||
    echo "gate-host: note: could not fetch $repo main from $url; using the last fetched origin/main" >&2
  main=$(git -C "$toplevel" rev-parse -q --verify refs/remotes/origin/main) || main=
  # Everything a run pushes goes to a namespace of its own, which the host drops from every repo
  # when the run ends: callers sharing a host push before they queue for its lock, so one shared set
  # of refs could be replaced or pruned under a run that already pushed, and refs no run drops
  # would keep every gated commit on the host for good.
  local run_ns
  run_ns="refs/gate-run/$(hostname -s | tr -c 'A-Za-z0-9\n' -)-$$-$(date +%s)"
  local refspecs=("$sha:$run_ns/commits/$sha")
  # A checkout at main would name the same destination twice, which git refuses.
  [ -z "$main" ] || [ "$main" = "$sha" ] || refspecs+=("$main:$run_ns/commits/$main")
  push "$toplevel" "$repo" "${refspecs[@]}"
  # consumer-pin-freshness excuses a consumer ahead of this branch only while the publication sits
  # on some other branch (git log --branches --remotes): ship the remote branches this checkout
  # knows, and drop the ones it no longer has. Local-only branches stay here (the pre-push identity
  # hook refuses private authors): a publication only they hold reads STALE on the host, not AHEAD,
  # which fails closed.
  GIT_SSH_COMMAND="ssh ${ssh_opts[*]}" git -C "$toplevel" push -q -f --prune \
    "ssh://$ssh_target$root/repos/$repo.git" "+refs/remotes/origin/*:$run_ns/branches/*" ||
    die "push of $repo branches to $host failed"
  pins="$repo=$sha"
  local name
  for sib in $siblings; do
    name=$sib; [ "$sib" = . ] && name=beamfall-workspace
    [ -e "$workspace/$sib/.git" ] || die "sibling checkout $workspace/$sib not found"
    url=$(git -C "$workspace/$sib" remote get-url origin)
    # The gate refuses a sibling that is not at its GitHub main (sibling-freshness, CORE-4842), so
    # a stale fallback would only fail later: fetch it now or stop.
    git -C "$workspace/$sib" fetch -q "$url" +refs/heads/main:refs/remotes/origin/main ||
      die "cannot fetch $name main from $url" 3
    sibsha=$(git -C "$workspace/$sib" rev-parse refs/remotes/origin/main) || die "$name has no origin/main"
    # refs/heads/main is that GitHub main: the container's sibling-freshness reads it through
    # BEAMFALL_SIBLINGS_REMOTE_PREFIX, since the host has no GitHub credentials.
    push "$workspace/$sib" "$name" "$sibsha:$run_ns/commits/$sibsha" "$sibsha:refs/heads/main"
    pins="$pins,$name=$sibsha"
  done

  # The host must run the profile this commit pins: provision.sh records the same line in
  # seccomp.pin (Docker tag, upstream profile sha256, generator sha256).
  local seccomp_sha lh=$toplevel/tools/gate/linux-host
  seccomp_sha="$(sed -n 's/^SECCOMP_MOBY_TAG=//p' "$lh/seccomp.env") $(sed -n 's/^SECCOMP_MOBY_SHA256=//p' "$lh/seccomp.env") $(shasum -a 256 "$lh/seccomp-gate.py" | cut -d' ' -f1)"
  case $seccomp_sha in docker-v*" "?*" "?*) ;; *) die "cannot read the seccomp pin from $lh" 3 ;; esac
  # And the image provision.sh builds from this commit's Dockerfile and pins.env (same tag rule).
  # The image is built from pins.env: refuse a run while it has drifted from go.mod or the gate workflow.
  "$lh/check-pins.sh" >/dev/null || die "pins.env has drifted; update it and run tools/gate/linux-host/provision.sh" 3
  local want_image
  want_image=beamfall-gate:$(cat "$lh/Dockerfile" "$lh/pins.env" | shasum -a 256 | cut -c1-12) || exit 3


  out=$(mktemp "${TMPDIR:-/tmp}/gate-host.XXXXXX") || exit 3
  # ssh joins its arguments into one command line for the remote shell: quote each one.
  local args
  args=$(printf '%q ' "$host" "$root" "$repo" "$sha" "$tree" "${main:-}" "$pins" "$gate_target" \
    "$prepare" "${cpus:-}" "${memory:-}" "$seccomp_sha" "$want_image" "$run_ns")
  run_remote "${ssh_opts[@]}" "$ssh_target" "bash -s -- $args" \
      > >(tee "$out"; : >"$out.done") <<'REMOTE'
# Braces: bash reads the whole script before running any of it, so no step can read the rest of
# this script as its stdin (CORE-4291).
{
host=$1 root=$2 repo=$3 sha=$4 tree=$5 main=$6 pins=$7 target=$8 prepare=$9 cpus=${10} memory=${11} seccomp_sha=${12} want_image=${13} run_ns=${14}
# Drop what this run pushed from every repo, however the run ends (the refs keep its commits alive).
drop_refs() {
  [ -n "$run_ns" ] || return 0
  local pin
  for pin in ${pins//,/ }; do
    git -C "$root/repos/${pin%%=*}.git" for-each-ref --format='delete %(refname)' "$run_ns/" 2>/dev/null |
      git -C "$root/repos/${pin%%=*}.git" update-ref --stdin 2>/dev/null
  done
}
trap drop_refs EXIT
mkdir -p "$root/runs" "$root/locks" "$root/ws"
image=$(cat "$root/image" 2>/dev/null) || { echo "gate-host: $root/image missing; run provision.sh"; exit 3; }
[ "$image" = "$want_image" ] ||
  { echo "gate-host: $host has image $image, not $want_image that this commit builds; run tools/gate/linux-host/provision.sh"; exit 3; }
name=beamfall-gate-${sha:0:12}-$$
log=$root/runs/$repo-${sha:0:12}-$target.log
# Stopping the caller drops ssh but sends no hangup here (no tty): watch the nearest sshd
# ancestor and remove this run's container once it is gone. Nothing else is matched by name.
sshd=$$
while [ "$sshd" -gt 1 ]; do
  case $(ps -o comm= -p "$sshd") in sshd*|*/sshd*) break ;; esac
  sshd=$(ps -o ppid= -p "$sshd" | tr -d ' ')
done
# The gate's disk admission wants 40 GiB under /tmp, more than docker's own volume has: give each
# run its own /tmp on the host's data disk, removed with the container.
tmp=$root/tmp/$name
cleanup() {
  docker rm -f "$name" >/dev/null 2>&1; rm -rf "$tmp"; drop_refs
}
# Removing the container once is not enough: ssh can go while this shell is between its last check
# and `docker run`. So stop this shell too, and keep removing the container until neither this shell
# nor a docker client for the container is left.
if [ "$sshd" -gt 1 ]; then
  ( while kill -0 "$sshd" 2>/dev/null; do sleep 2; done
    echo "$(date -u +%FT%TZ) ssh went away; removing $name" >>"$root/runs/aborts.log"
    kill -TERM $$ 2>/dev/null
    while kill -0 $$ 2>/dev/null || pgrep -f -- "docker run --rm --name $name " >/dev/null; do cleanup; sleep 1; done
    cleanup ) </dev/null >/dev/null 2>&1 9>&- &
  watchdog=$!
fi
# The watchdog outlives a shell it stopped, to catch a container started on the way out.
trap 'cleanup; [ -n "${watchdog:-}" ] && kill -0 "$sshd" 2>/dev/null && kill "$watchdog" 2>/dev/null' EXIT
trap 'exit 130' INT
trap 'exit 143' TERM
exec 9>"$root/locks/gate.lock"
if ! flock -n 9; then
  echo "gate-host: $host is gating for another machine ($(cat "$root/locks/gate.holder" 2>/dev/null)); waiting"
  flock 9
fi
# The watchdog may have fired while this waited for the lock: start nothing for a caller that left.
if [ "$sshd" -gt 1 ] && ! kill -0 "$sshd" 2>/dev/null; then exit 3; fi
echo "$repo ${sha:0:12} $target pid=$$ since=$(date -u +%FT%TZ)" >"$root/locks/gate.holder"
chown 1000:1000 "$root/ws" ||
  { echo "gate-host: cannot give $root/ws to the gate user (uid 1000): ssh in as root or uid 1000" >&2; exit 3; }
mkdir -p "$tmp" && chmod 1777 "$tmp" || exit 3
start=$(date +%s)
: >"$log"
# The container runs as the image's unprivileged gate user with no docker socket: steps that need
# docker skip when the change cannot reach them and otherwise fail closed (route those to the Mac).
# Seccomp stays on: Docker's default plus only bubblewrap's namespace syscalls (provision.sh).
# systempaths=unconfined drops Docker's /proc over-mounts, without which the kernel refuses the
# fresh /proc bubblewrap mounts; the gate user still cannot write /proc/sys or read /proc/kcore.
[ -s "$root/seccomp.json" ] || { echo "gate-host: no $root/seccomp.json; run tools/gate/linux-host/provision.sh" >&2; exit 3; }
[ "$(cat "$root/seccomp.pin" 2>/dev/null)" = "$seccomp_sha" ] ||
  { echo "gate-host: $root/seccomp.json is not the profile this commit pins; run tools/gate/linux-host/provision.sh" >&2; exit 3; }
# The profile is the default of one Docker release: refuse once the host's Docker has moved on.
[ "docker-v$(docker version --format '{{.Server.Version}}')" = "${seccomp_sha%% *}" ] ||
  { echo "gate-host: Docker is no longer ${seccomp_sha%% *}, which the seccomp profile pins; refresh the pin" >&2; exit 3; }
if [ "$sshd" -gt 1 ] && ! kill -0 "$sshd" 2>/dev/null; then exit 3; fi
docker run --rm --name "$name" --init --security-opt seccomp="$root/seccomp.json" --security-opt systempaths=unconfined ${cpus:+--cpus="$cpus"} ${memory:+--memory="$memory"} \
    -v "$root/repos:/repos:ro" -v "$root/ws:/work" -v "$root/cache:/cache" -v "$tmp:/tmp" \
    -e REPO="$repo" -e SHA="$sha" -e TREE="$tree" -e MAIN="$main" -e PINS="$pins" -e RUN_NS="$run_ns" \
    -e TARGET="$target" -e PREPARE="$prepare" -e BEAMFALL_REQUIRE_CONSUMERS=1 \
    -e BEAMFALL_SIBLINGS_REMOTE_PREFIX=/repos/beamfall- \
    "$image" bash -c '
set -uo pipefail
# /work outlives a run: drop sibling checkouts an earlier caller shipped and this one did not, so
# a check that reads a sibling only when present sees what this caller has.
for d in /work/beamfall-*/; do
  case ",$PINS," in *",$(basename "$d")="*) ;; *) rm -rf "$d" || exit 3 ;; esac
done
for pin in ${PINS//,/ }; do
  name=${pin%%=*} rev=${pin##*=} dir=/work/${pin%%=*}
  [ "$name" = beamfall-workspace ] && dir=/work
  # (-b: an unborn main would refuse the fetch into refs/heads/main below.)
  # Fresh git metadata every run: an earlier gate could leave hooks, config or filters in .git
  # that change files at checkout. The objects stay in the read-only mirror (alternates).
  rm -rf "$dir/.git" && git init -q -b gate-init "$dir" &&
    echo "/repos/$name.git/objects" >"$dir/.git/objects/info/alternates" || exit 3
  refs=("+$RUN_NS/commits/$rev:refs/gate/$rev")
  # Both main refs, as in a Mac checkout: gate.sh scopes steps by the diff from main and treats
  # a missing refs/heads/main as an unprovable range, which runs every scoped step.
  [ "$name" = "$REPO" ] && [ -n "$MAIN" ] &&
    refs+=("+$RUN_NS/commits/$MAIN:refs/remotes/origin/main" "+$RUN_NS/commits/$MAIN:refs/heads/main")
  # The remote branches first; the main refs below then overwrite origin/main with MAIN.
  if [ "$name" = "$REPO" ]; then
    git -C "$dir" fetch -q "/repos/$name.git" "+$RUN_NS/branches/*:refs/remotes/origin/*" ||
      { echo "cannot fetch $name branches"; exit 3; }
  fi
  git -C "$dir" fetch -q "/repos/$name.git" "${refs[@]}" || { echo "cannot fetch $name"; exit 3; }
  git -C "$dir" checkout -q -f --detach "$rev" || exit 3
  # The fresh index makes files an earlier commit tracked untracked: clean removes them. The
  # workspace root keeps its ignored files (-x off): the product clones are ignored there.
  if [ "$name" = "$REPO" ]; then git -C "$dir" clean -fdxq -e node_modules -e .agent-evidence
  elif [ "$name" = beamfall-workspace ]; then git -C "$dir" clean -fdq
  else git -C "$dir" clean -fdxq; fi
done
cd "/work/$REPO" || exit 3
[ "$(git rev-parse "HEAD^{tree}")" = "$TREE" ] || { echo "tree mismatch after checkout"; exit 3; }
[ -z "$(git status --porcelain --untracked-files=no)" ] || { echo "checkout differs from $TREE"; exit 3; }
echo "tree=$TREE"
# GOWORK unset, not "off": the step-reuse selftest keys on `go env GOWORK` (CORE-1010).
unset GOWORK
echo "== $PREPARE"; $PREPARE || exit $?
echo "== make $TARGET"; exec make "$TARGET"' </dev/null >"$log" 2>&1 &
docker_pid=$!
tail -n +1 -f --pid="$docker_pid" "$log" &
tail_pid=$!
wait "$docker_pid"; rc=$?
wait "$tail_pid"
echo "gate-host $host $repo $sha rc=$rc seconds=$(( $(date +%s) - start )) log=$host:$log"
exit $rc
}
REMOTE
  rc=$?
  for _ in $(seq 100); do [ -e "$out.done" ] && break; sleep 0.1; done
  remote_verdict "gate-host $host $repo $sha " "$out" "$rc"; rc=$?
  # The host checked out the tree it was asked for; make sure it reported gating that tree.
  if [ "$rc" -eq 0 ] && ! grep -qx "tree=$tree" "$out"; then
    echo "gate-host: the host did not report gating tree $tree" >&2; rc=4
  fi
  # `gate` runs the steps the host skipped as macOS-only here: hand it their SKIP lines.
  if [ -n "${GATE_HOST_MACOS_SKIPS:-}" ]; then
    # The smoke's ordinary scope skip too: it says the change cannot reach it, so the Mac skips it.
    grep -E '^SKIP .*needs a macOS host|^SKIP web UI E2E smoke \(pre-gate\) elapsed_s=0 \(no webe2e changes\)$' \
      "$out" >"$GATE_HOST_MACOS_SKIPS"
  fi
  rm -f "$out" "$out.done"
  return "$rc"
}

# run_on HOST TARGET: under HOST's slot here, gate HEAD there
run_on() {
  local host=$1 gate_target=$2 label
  label="$repo@$(git -C "$toplevel" rev-parse --short HEAD)"
  python3 "$here/gate-slot.py" enqueue --host "$host" --label "$label" -- \
    "$0" __remote "$host" "$gate_target"
}

# One function, so bash parses the whole dispatch before running it: a script edited while a gate
# runs from it must not change what that gate does next.
main() {
cmd=${1:-}; [ $# -gt 0 ] && shift
case $cmd in
  hosts)
    python3 - "$registry" <<'PY'
import json, sys
for name, host in json.load(open(sys.argv[1]))["hosts"].items():
    print(name, host.get("kind", "?"), " ".join(host.get("repos", [])))
PY
    ;;
  pick) [ $# -eq 0 ] || usage; pick ;;
  route)
    case ${1:-} in
      '') cat "$route_file" 2>/dev/null || echo local ;;
      --resolve)
        # Unrouted (the usual case) needs no registry: answer without reading it.
        # GATE_HOST_LOCAL: `run --host local` asks for this machine whatever the route says.
        if [ ! -f "$route_file" ] || [ "${GATE_HOST_LOCAL:-0}" = 1 ]; then echo local
        elif layout=$(custom_layout); then
          echo "gate-host: $layout is set, which a host does not honour; ignoring the route to $(cat "$route_file")" >&2
          echo local
        elif release_mode; then
          echo "gate-host: a release gate runs on the Mac; ignoring the route to $(cat "$route_file")" >&2
          echo local
        else resolve "$(cat "$route_file")"; fi ;;
      --clear) rm -f "$route_file" ;;
      *) [ $# -eq 1 ] || usage
         case $1 in auto|local) ;; *) resolve "$1" >/dev/null || exit 2 ;; esac
         printf '%s\n' "$1" >"$route_file" ;;
    esac ;;
  run)
    want=auto gate_target=
    while [ $# -gt 0 ]; do
      case $1 in
        --host) want=${2:?}; shift 2 ;;
        --target) gate_target=${2:?}; shift 2 ;;
        *) usage ;;
      esac
    done
    host=$(resolve "$want") || exit $?
    if [ "$host" = local ]; then GATE_HOST_LOCAL=1 exec make -C "$toplevel" "${gate_target:-gate}"; fi
    ! release_mode || die "a release gate runs on the Mac only; unset GATE_MODE or gate here" 2
    ! layout=$(custom_layout) || die "$layout is set, which a host does not honour; gate here" 2
    recipe "$repo" || die "no Linux gate recipe for $repo; gate it on the Mac" 2
    require_clean
    run_on "$host" "${gate_target:-$target}" ;;
  gate)
    [ $# -eq 1 ] || usage
    host=$(resolve "$1") || exit $?
    [ "$host" != local ] || die "gate needs a remote host; make gate gates locally itself" 2
    ! release_mode || die "a release gate runs on the Mac only; unset GATE_MODE or gate here" 2
    ! layout=$(custom_layout) || die "$layout is set, which a host does not honour; gate here" 2
    recipe "$repo" || die "no Linux gate recipe for $repo; gate it on the Mac" 2
    require_clean
    tree=$(git -C "$toplevel" rev-parse 'HEAD^{tree}')
    export GATE_HOST_TREE=$tree
    echo "gate-host: gating $(git -C "$toplevel" rev-parse --short HEAD) (tree $tree) on $host, then the macOS-only steps here"
    GATE_HOST_MACOS_SKIPS=$(mktemp "${TMPDIR:-/tmp}/gate-host-skips.XXXXXX") || exit 3
    export GATE_HOST_MACOS_SKIPS
    trap 'rm -f "$GATE_HOST_MACOS_SKIPS"' EXIT
    run_on "$host" "$target" || exit $?
    # The steps gate.sh skipped there as macOS-only (run_macos_step), run here in this machine's
    # slot. A skipped step this script does not know fails the gate rather than going unrun.
    e2e='' e2e_scoped='' compose=''
    while IFS= read -r skip; do
      case $skip in
        "SKIP web UI E2E smoke (pre-gate) elapsed_s=0 (no webe2e changes)") e2e_scoped=1 ;;
        "SKIP web UI E2E smoke "*) e2e=1 ;;
        "SKIP internet-exposure gate "*) compose=1 ;;
        *) die "$host skipped a macOS-only step gate-host.sh cannot run here: ${skip:0:120}; gate on the Mac" 1 ;;
      esac
    done <"$GATE_HOST_MACOS_SKIPS"
    # Core's gate always reaches the smoke: it skips it for scope (nothing to run) or as
    # macOS-only (run here). No SKIP line for it means the host's report changed shape, and
    # passing would leave the smoke unrun.
    if [ -z "$e2e$e2e_scoped" ] && [ "$repo" = beamfall ]; then
      die "$host did not report skipping the web UI E2E smoke, so it cannot be run here; gate on the Mac" 1
    fi
    if [ -n "$compose" ]; then
      python3 "$here/gate-slot.py" enqueue --label "$repo compose tail" -- \
        bash -c 'cd "$1" && tools/gate/internet-exposure.sh' _ "$toplevel" || exit $?
    fi
    if [ -n "$e2e" ]; then
      python3 "$here/gate-slot.py" enqueue --label "$repo macOS tail" -- \
        make -C "$toplevel" --no-print-directory web-ui-e2e-smoke || exit $?
    fi
    require_clean
    [ "$(git -C "$toplevel" rev-parse 'HEAD^{tree}')" = "$tree" ] ||
      die "HEAD moved while the gate ran; gate the new head" 2
    echo "gate-host: gate PASS for tree $tree ($host + local macOS steps)" ;;
  __remote) recipe "$repo" || exit 2; remote "$1" "$2" ;;
  *) usage ;;
esac
}
# On one line with the call: bash reads no more of this file once main returns.
main "$@"; exit $?
