#!/usr/bin/env bash
# dev-plugin-registry.sh — run a signed test plugin registry for the Console
# plugin store, and republish plugins you are developing into it. Dev and test
# builds ship no official registry trust roots, so the store is empty until a
# registry is added; this builds one with beamfall-plugin and serves it with
# `beamfall plugin-server`.
#
# Usage: script/dev-plugin-registry.sh [flags]
#   --plugin PATH       also publish PATH: a .bfp, or a plugin directory with
#                       bundle.json and manifest.json (plus main.go for a Go
#                       WASI plugin, or a prebuilt plugin.wasm); repeatable.
#                       Anything in <state>/plugins.d/ is published too.
#   --publish           rebuild the repo and make running registries pick it
#                       up (SIGHUP the local one, --push the remote), then exit
#   --listen ADDR       address to serve on (default 127.0.0.1:8099)
#   --public-url URL    URL Beamfall servers use to reach the registry
#                       (default http://<listen>)
#   --register DIR      add the registry to the Beamfall data dir DIR
#                       (`make dev-run` uses /tmp/beamfall-core-dev)
#   --push SSH:DIR      copy the repo to DIR/repo on an ssh host
#   --push-reload CMD   command run on that host after a push (for example
#                       `docker kill -s HUP beamfall-plugin-registry`)
#   --no-samples        publish only --plugin and plugins.d, not the samples
#   --state-dir DIR     keys, sources and repo (default .dev-plugin-registry)
#   --fresh             throw away the registry key and make a new one
#   --build-only        build the signed repo and exit without serving
#
# docs/plugins/test-plugin-registry.md covers local, Docker and agent use.
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
listen="127.0.0.1:8099"
public_url=""
register_dir=""
state_dir="$root/.dev-plugin-registry"
push_target=""
push_reload=""
fresh=0
build_only=0
publish=0
samples=1
extra_plugins=()

die() { echo "dev-plugin-registry: $*" >&2; exit 1; }
need_arg() { [ "$#" -ge 2 ] && [ -n "$2" ] || die "$1 needs a value"; }

while [ "$#" -gt 0 ]; do
  case "$1" in
    --plugin) need_arg "$@"; extra_plugins+=("$2"); shift 2 ;;
    --listen) need_arg "$@"; listen="$2"; shift 2 ;;
    --public-url) need_arg "$@"; public_url="$2"; shift 2 ;;
    --register) need_arg "$@"; register_dir="$2"; shift 2 ;;
    --push) need_arg "$@"; push_target="$2"; shift 2 ;;
    --push-reload) need_arg "$@"; push_reload="$2"; shift 2 ;;
    --state-dir) need_arg "$@"; state_dir="$2"; shift 2 ;;
    --fresh) fresh=1; shift ;;
    --build-only) build_only=1; shift ;;
    --publish) publish=1; shift ;;
    --no-samples) samples=0; shift ;;
    -h|--help) sed -n '2,28p' "$0" | sed 's/^# \{0,1\}//'; exit 0 ;;
    *) die "unknown flag $1 (see --help)" ;;
  esac
done
[ "$publish$fresh" != 11 ] || die "--fresh changes the key: restart the registry instead of --publish"
case "$push_target" in ""|?*:?*) ;; *) die "--push wants SSH_HOST:DIR" ;; esac
case "$push_target" in *"'"*) die "--push path must not contain a single quote" ;; esac

probe="$listen"
case "$probe" in :*) probe="127.0.0.1$probe" ;; esac
[ -n "$public_url" ] || public_url="http://$probe"
public_url="${public_url%/}"
registry_id="dev-test-plugins"
registry_name="Dev test plugins"
kid="dev-registry-1"
checks_version="1"

export GOWORK=off
mkdir -p "$state_dir"
state_dir="$(cd "$state_dir" && pwd)"
mkdir -p "$state_dir/plugins.d"
bin="$state_dir/bin"
pid_file="$state_dir/server.pid"
if [ "$publish" = 0 ] && [ "$build_only" = 0 ] &&
  [ -s "$pid_file" ] && kill -0 "$(cat "$pid_file")" 2>/dev/null; then
  die "a registry is already running (pid $(cat "$pid_file")); use --publish to update it"
fi
# One build at a time per state dir: they share packed/ and repo.new/.
lock_dir="$state_dir/build.lock"
mkdir "$lock_dir" 2>/dev/null ||
  die "another dev-plugin-registry run holds $lock_dir (remove it if that run is gone)"
trap 'rmdir "$lock_dir" 2>/dev/null' EXIT

# Resolve --plugin paths before anything changes directory.
for i in "${!extra_plugins[@]}"; do
  p="${extra_plugins[$i]%/}"
  [ -e "$p" ] || die "--plugin $p does not exist"
  extra_plugins[i]="$(cd "$(dirname "$p")" && pwd)/$(basename "$p")"
done

echo "==> building beamfall and beamfall-plugin"
mkdir -p "$bin"
(cd "$root" && go build -o "$bin/" ./cmd/beamfall ./cmd/beamfall-plugin)
bfp="$bin/beamfall-plugin"
bf="$bin/beamfall"

keys="$state_dir/keys"
if [ "$fresh" = 1 ]; then rm -rf "$keys"; fi
if [ ! -s "$keys/registry.key" ]; then
  echo "==> generating a throwaway registry key"
  mkdir -p "$keys"
  "$bfp" keygen --out "$keys/registry" --kid "$kid" >/dev/null
fi
chmod 600 "$keys/registry.key"
pub="$(cat "$keys/registry.pub")"

src="$state_dir/src"
packed="$state_dir/packed"
rm -rf "$src" "$packed"
mkdir -p "$src" "$packed"

# json_string KEY FILE: the first "KEY": "value" in FILE, however it is laid out.
json_string() {
  grep -o "\"$1\"[[:space:]]*:[[:space:]]*\"[^\"]*\"" "$2" | head -n1 | sed 's/.*"\([^"]*\)"$/\1/'
}

# pack_dir DIR: pack a plugin source directory into $packed. A main.go is
# built for wasip1 first; otherwise a plugin.wasm already there is used.
pack_dir() {
  local dir="$1" wasm=""
  [ -f "$dir/bundle.json" ] && [ -f "$dir/manifest.json" ] ||
    die "$dir needs bundle.json and manifest.json"
  # pack takes the version from bundle.json and ignores the manifest's, so a
  # bump made in one file only would publish the old version.
  local bv mv
  bv="$(json_string Version "$dir/bundle.json")"
  mv="$(json_string version "$dir/manifest.json")"
  [ -n "$bv" ] || die "$dir/bundle.json has no Version"
  [ "$bv" = "$mv" ] ||
    die "$dir: bundle.json Version ($bv) and manifest.json version ($mv) differ; bump both"
  if [ -f "$dir/main.go" ]; then
    (cd "$dir" && GOOS=wasip1 GOARCH=wasm go build -o plugin.wasm .)
  fi
  [ -f "$dir/plugin.wasm" ] && wasm="$dir/plugin.wasm"
  "$bfp" pack --bundle "$dir/bundle.json" --manifest "$dir/manifest.json" \
    ${wasm:+--wasm "$wasm"} --out "$packed/$(basename "$dir").bfp" >/dev/null
  echo "    $(basename "$dir")"
}

# add_plugin PATH: a .bfp is copied as is, a directory is packed.
add_plugin() {
  local p="$1"
  if [ -d "$p" ]; then
    pack_dir "$p"
  elif [ -f "$p" ] && [ "${p##*.}" = bfp ]; then
    cp "$p" "$packed/$(basename "$p")"
    echo "    $(basename "$p")"
  else
    die "$p is neither a .bfp nor a plugin directory"
  fi
}

echo "==> packing plugins"
if [ "$samples" = 1 ]; then
  # Two declarative skins and one Go WASI plugin from the CLI's own templates.
  "$bfp" init "$src/dev-hello-skin" --id dev-hello-skin --template declarative >/dev/null
  "$bfp" init "$src/dev-night-skin" --id dev-night-skin --template declarative >/dev/null
  "$bfp" init "$src/dev-hello-wasm" --id dev-hello-wasm --template wasm-go >/dev/null
  for d in "$src"/*/; do pack_dir "${d%/}"; done
fi
for p in "$state_dir"/plugins.d/*; do
  if [ -e "$p" ]; then add_plugin "$p"; fi
done
for p in ${extra_plugins[@]+"${extra_plugins[@]}"}; do add_plugin "$p"; done
compgen -G "$packed/*.bfp" >/dev/null || die "nothing to publish (--no-samples with no plugins)"

echo "==> building the signed repository"
# repo build writes <base-url>/source/<id> into each entry's source metadata,
# and catalog verification requires an https source URL. Installs resolve
# artifacts from the registry URL configured on the server, never this one, so
# a placeholder keeps plain-http test registries valid. The sequence must grow
# on every build: a server ignores a catalog whose sequence it already holds.
rm -rf "$state_dir/repo.new"
"$bfp" repo build --test-only --dir "$packed" --out "$state_dir/repo.new" \
  --base-url "https://dev-plugin-registry.invalid" \
  --sign-key "$keys/registry.key" --key-id "$kid" \
  --checks-version "$checks_version" --sequence "$(date +%s)" \
  --allow-third-party >/dev/null
# Every build re-signs an empty revocation list as version 1, and a running
# plugin-server refuses a reload whose same-version list differs (equivocation).
# Keep the previous list while the key is unchanged.
if [ "$fresh" = 0 ] && [ -f "$state_dir/repo/revocations.json" ]; then
  cp "$state_dir/repo/revocations.json" "$state_dir/repo.new/revocations.json"
fi
# plugin-server holds --artifacts-dir open (os.OpenRoot) and rereads the JSON
# files by path on SIGHUP, so a live repo is updated in place: new artifacts
# first (their names carry the version; signatures are re-issued with a new
# timestamp each build), then each JSON file, every file by rename. Old
# artifacts are pruned only after servers have reloaded. Everything in a repo
# is public, so it is made world-readable for a registry running as another user.
# shellcheck disable=SC2016 # expanded by the sh that runs it, locally or over ssh
install_repo='set -e; src=$1; dst=$2; mkdir -p "$dst/artifacts"
for f in "$src"/artifacts/*; do b=${f##*/}
  case $b in *.bfp) if [ -e "$dst/artifacts/$b" ]; then cmp -s "$f" "$dst/artifacts/$b" && continue
    echo "$b changed but kept its version; bump the plugin version" >&2; exit 1; fi ;; esac
  cp "$f" "$dst/artifacts/.$b.tmp"; mv "$dst/artifacts/.$b.tmp" "$dst/artifacts/$b"
done
for f in "$src"/*.json; do b=${f##*/}; cp "$f" "$dst/.$b.tmp"; mv "$dst/.$b.tmp" "$dst/$b"; done
chmod -R a+rX "$dst"'
# shellcheck disable=SC2016
prune_repo='set -e; src=$1; dst=$2
for f in "$dst"/artifacts/*; do [ -e "$src/artifacts/${f##*/}" ] || rm -f "$f"; done
rm -rf "$src"'
repo="$state_dir/repo"
sh -c "$install_repo" sh "$state_dir/repo.new" "$repo"
published="$(cd "$state_dir/repo.new/artifacts" && printf '%s ' *.bfp)"

if [ -n "$register_dir" ]; then
  echo "==> registering $registry_id in $register_dir"
  mkdir -p "$register_dir"
  "$bf" plugin registry remove --data-dir "$register_dir" --id "$registry_id" >/dev/null 2>&1 || true
  "$bf" plugin registry add --data-dir "$register_dir" --id "$registry_id" --name "$registry_name" \
    --url "$public_url" --public-key "$kid=$pub" --author-key "$kid=$pub" \
    --checks-version "$checks_version" --allow-third-party >/dev/null
fi

if [ "$publish" = 1 ]; then
  if [ -s "$pid_file" ] && kill -0 "$(cat "$pid_file")" 2>/dev/null; then
    kill -HUP "$(cat "$pid_file")"
    reloaded=0
    for _ in $(seq 1 30); do
      if curl -fsS "http://$probe/catalog-index.v2.json" 2>/dev/null |
        cmp -s - "$repo/catalog-index.v2.json"; then reloaded=1; break; fi
      sleep 0.1
    done
    [ "$reloaded" = 1 ] ||
      die "the registry on $probe did not take the new catalog; see its log, or restart it"
    echo "==> reloaded the local registry (pid $(cat "$pid_file"))"
  elif [ -z "$push_target" ]; then
    echo "==> no local registry is running; start one with make dev-plugin-registry"
  fi
fi

if [ -n "$push_target" ]; then
  host="${push_target%%:*}"
  dir="${push_target#*:}"
  echo "==> pushing the repo to $host:$dir/repo"
  # shellcheck disable=SC2029 # $dir and the scripts are meant to expand locally
  COPYFILE_DISABLE=1 tar --no-xattrs -C "$state_dir/repo.new" -cf - . | ssh "$host" "set -e; rm -rf '$dir/repo.new'; \
    mkdir -p '$dir/repo.new'; tar -xf - -C '$dir/repo.new'; \
    sh -c '$install_repo' sh '$dir/repo.new' '$dir/repo'"
  remote_reloaded=0
  if [ -n "$push_reload" ]; then
    # shellcheck disable=SC2029 # the reload command is meant to run remotely
    ssh "$host" "$push_reload" >/dev/null
    if [ "$public_url" != "http://$probe" ]; then
      for _ in $(seq 1 50); do
        if curl -fsS "$public_url/catalog-index.v2.json" 2>/dev/null |
          cmp -s - "$repo/catalog-index.v2.json"; then remote_reloaded=1; break; fi
        sleep 0.1
      done
      [ "$remote_reloaded" = 1 ] ||
        die "$public_url did not serve the new catalog after --push-reload; old artifacts kept"
    fi
  fi
  if [ "$remote_reloaded" = 1 ]; then
    # shellcheck disable=SC2029
    ssh "$host" "sh -c '$prune_repo' sh '$dir/repo.new' '$dir/repo'"
  else
    echo "==> old artifacts kept on $host (prune needs --push-reload and --public-url to confirm the reload)"
  fi
fi
sh -c "$prune_repo" sh "$state_dir/repo.new" "$repo"

if [ "$publish" = 1 ]; then
  echo "Published: $published"
  echo "Servers pick it up on their next store refresh. Bump a plugin's version for it to show as an update."
  exit 0
fi

cat <<EOF

Test plugin registry in $repo
  $published

Console > Plugin store > Add registry:
  Registry ID      $registry_id
  Base URL         $public_url
  Public keys      $kid=$pub
  Author keys      $kid=$pub
  Allow third-party plugins: on

Or from a shell (server data dir DIR; the store reads it on its next refresh):
  beamfall plugin registry add --data-dir DIR --id $registry_id --name "$registry_name" \\
    --url $public_url --public-key $kid=$pub --author-key $kid=$pub \\
    --checks-version $checks_version --allow-third-party
EOF

if [ "$build_only" = 1 ]; then
  cat <<EOF

Serve it elsewhere (repo copied to /registry/repo) with:
  beamfall plugin-server --listen :8099 --catalog /registry/repo/catalog-index.v2.json \\
    --revocations /registry/repo/revocations.json --artifacts-dir /registry/repo/artifacts \\
    --trusted-key $kid=$pub --allow-third-party
EOF
  exit 0
fi

rmdir "$lock_dir"
trap - EXIT
server_pid=""
cleanup() {
  if [ -n "$server_pid" ] && kill -0 "$server_pid" 2>/dev/null; then
    kill "$server_pid" 2>/dev/null || true
    wait "$server_pid" 2>/dev/null || true
  fi
  if [ -n "$server_pid" ] && [ "$(cat "$pid_file" 2>/dev/null)" = "$server_pid" ]; then
    rm -f "$pid_file"
  fi
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

"$bf" plugin-server --listen "$listen" \
  --catalog "$repo/catalog-index.v2.json" --revocations "$repo/revocations.json" \
  --artifacts-dir "$repo/artifacts" --trusted-key "$kid=$pub" --allow-third-party &
server_pid=$!
echo "$server_pid" > "$pid_file"

ready=0
for _ in $(seq 1 50); do
  if curl -fsS -o /dev/null "http://$probe/catalog-index.v2.json" 2>/dev/null; then ready=1; break; fi
  kill -0 "$server_pid" 2>/dev/null || die "plugin-server exited during startup"
  sleep 0.1
done
[ "$ready" = 1 ] || die "plugin-server did not answer on $probe"
echo
echo "Serving on http://$probe; Ctrl-C stops it. Republish with: $0 --publish [--plugin PATH]"
wait "$server_pid"
