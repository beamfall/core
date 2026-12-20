#!/usr/bin/env bash
# provision.sh HOST — build the Linux gate host image on HOST (CORE-4852).
#
# HOST names an "ssh" entry in the gate host registry (BEAMFALL_GATE_HOSTS, default
# ~/.beamfall/gate-hosts.json; see gate-hosts.example.json). The script ships this
# directory's Dockerfile and pins.env to HOST, builds the image there with the
# pins as build arguments, and creates the cache and workspace directories under
# the host's root, owned by the image's gate user (uid 1000). It records the
# image tag in <root>/image, which script/gate-host.sh runs.
#
# The tag is the first 12 hex digits of sha256(Dockerfile + pins.env), so a pin
# change builds a new image and an unchanged one reuses the existing image.
# Re-running is safe. Nothing is installed on HOST outside <root> and its image
# store.
set -euo pipefail
here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
host=${1:?usage: provision.sh HOST}
registry=${BEAMFALL_GATE_HOSTS:-$HOME/.beamfall/gate-hosts.json}

read -r ssh_target root < <(python3 - "$registry" "$host" <<'PY'
import json, sys
hosts = json.load(open(sys.argv[1]))["hosts"]
h = hosts.get(sys.argv[2])
if not h or h.get("kind") != "ssh":
    sys.exit(f"provision: {sys.argv[2]} is not an ssh host in {sys.argv[1]}")
print(h["ssh"], h["root"])
PY
)

# A pin that has drifted from go.mod or the gate workflow would build a host that gates with
# other tools than the Mac.
"$here/check-pins.sh"

tag=beamfall-gate:$(cat "$here/Dockerfile" "$here/pins.env" | shasum -a 256 | cut -c1-12)
build_args=()
while IFS= read -r line; do
  case $line in ''|'#'*) continue ;; esac
  build_args+=(--build-arg "$line")
done <"$here/pins.env"

# The seccomp profile: Docker's default at the pinned commit, checked, plus bubblewrap's
# namespace syscalls (seccomp-gate.py). script/gate-host.sh refuses to run without it.
# shellcheck source=tools/gate/linux-host/seccomp.env
. "$here/seccomp.env"
seccomp_dir=$(mktemp -d)
trap 'rm -rf "$seccomp_dir"' EXIT
curl -fsSL -o "$seccomp_dir/default.json" \
  "https://raw.githubusercontent.com/moby/moby/$SECCOMP_MOBY_COMMIT/$SECCOMP_MOBY_PATH"
echo "$SECCOMP_MOBY_SHA256  $seccomp_dir/default.json" | shasum -a 256 -c --status ||
  { echo "provision: Docker's seccomp profile at $SECCOMP_MOBY_TAG does not match SECCOMP_MOBY_SHA256" >&2; exit 1; }
python3 -I "$here/seccomp-gate.py" "$seccomp_dir/default.json" "$seccomp_dir/seccomp.json"

# The profile must be the default of the Docker the host runs: refuse a host whose Docker differs
# from SECCOMP_MOBY_TAG (README: "Seccomp profile" says how to refresh the pin).
docker_version=$(ssh -o BatchMode=yes "$ssh_target" "docker version --format $(printf %q '{{.Server.Version}}')")
[ "docker-v$docker_version" = "$SECCOMP_MOBY_TAG" ] ||
  { echo "provision: $host runs Docker $docker_version but seccomp.env pins $SECCOMP_MOBY_TAG; refresh the pin" >&2; exit 1; }

echo "provision: building $tag on $host ($ssh_target)"
# The build context is just these two files, sent as a tar stream.
tar -C "$here" -cf - Dockerfile pins.env |
  ssh -o BatchMode=yes "$ssh_target" docker build --pull -q -t "$tag" "$(printf '%q ' "${build_args[@]}")" -
# shellcheck disable=SC2029 # the path is quoted here for the remote shell
ssh -o BatchMode=yes "$ssh_target" "mkdir -p $(printf %q "$root") && cat >$(printf %q "$root/seccomp.json")" <"$seccomp_dir/seccomp.json"
# The pin names the Docker tag, the upstream profile and the generator, so gate-host.sh notices a
# change to any of them (it builds the same line from its own checkout).
seccomp_pin="$SECCOMP_MOBY_TAG $SECCOMP_MOBY_SHA256 $(shasum -a 256 "$here/seccomp-gate.py" | cut -d' ' -f1)"
# ssh joins its arguments into one remote command line: quote each for the remote shell.
# shellcheck disable=SC2029
ssh -o BatchMode=yes "$ssh_target" "bash -s -- $(printf '%q ' "$root" "$tag" "$seccomp_pin")" <<'REMOTE'
set -euo pipefail
root=$1 tag=$2 seccomp_pin=$3
# The caches and /work belong to the image's gate user (uid 1000): only root or that user can make
# them so.
case $(id -u) in 0|1000) ;; *) echo "provision: the ssh account must be root or uid 1000, not uid $(id -u)" >&2; exit 1 ;; esac
mkdir -p "$root"/cache/{go-build,go-mod,npm,gradle,golangci-lint} "$root"/repos "$root"/ws "$root"/tmp "$root"/runs "$root"/locks
chown -R 1000:1000 "$root"/cache "$root"/ws
printf '%s\n' "$tag" >"$root/image"
# gate-host.sh compares this with its own seccomp.env, so a pin change needs a reprovision.
printf '%s\n' "$seccomp_pin" >"$root/seccomp.pin"
docker image inspect --format '{{.Id}}' "$tag"
docker run --rm --security-opt seccomp="$root/seccomp.json" --security-opt systempaths=unconfined "$tag" bash -c 'bwrap --die-with-parent --unshare-all --ro-bind / / --proc /proc --dev /dev true || { echo "bwrap: sandbox refused" >&2; exit 1; }; echo "bwrap: sandbox ok"; go version; node --version; java -version 2>&1 | head -1; golangci-lint version | head -1; openspec --version; ffmpeg -version | head -1; ls /opt/android-sdk/platforms /opt/android-sdk/build-tools | tr "\n" " "; echo'
REMOTE
echo "provision: $host now runs $tag"
