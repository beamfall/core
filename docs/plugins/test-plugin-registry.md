# Test plugin registry

Dev and test builds ship no official registry trust roots, so the Console plugin store is empty
until a registry is added. `script/dev-plugin-registry.sh` builds a signed third-party registry and
serves it with `beamfall plugin-server`. It can also publish plugins you are developing into that
registry so test servers can install and update them.

All state lives in `.dev-plugin-registry/` (gitignored): a throwaway Ed25519 registry key, the
packed plugins and the signed repo. The key is reused between runs; `--fresh` replaces it, and any
server registered with the old key has to be registered again.

## Local, with `make dev-run`

```sh
make dev-plugin-registry REGISTER=/tmp/beamfall-core-dev   # terminal 1, Ctrl-C stops it
make dev-run                                               # terminal 2
```

The script builds `beamfall` and `beamfall-plugin`, packs three sample plugins from the CLI's own
templates (`dev-hello-skin` and `dev-night-skin`, which are declarative skins, and
`dev-hello-wasm`, a Go WASI plugin), signs the repo and serves it on `127.0.0.1:8099`.
`REGISTER` writes the registry into that data dir's `plugins/registries.json` with the registry key
as both the catalog key and the author key, checks version 1 and third-party plugins allowed, so
installs come out `Trusted` with no confirmation step. Open `/console/plugin-store`. Installs are
staged and apply after a server restart. A registry added outside the Console shows no plugins
until you press **Refresh catalog** there; do the same after each `--publish`.

Without `REGISTER`, the script prints the values for Console > Plugin store > Add registry, plus
the equivalent `beamfall plugin registry add` command. The web form has no checks-version field,
so a registry added there may ask for install confirmation.

## Publishing a plugin you are developing

```sh
script/dev-plugin-registry.sh --publish --plugin ../my-plugin
```

`--plugin` takes a `.bfp` or a plugin directory holding `bundle.json` and `manifest.json`. A
`main.go` in the directory is built for `wasip1/wasm` first; otherwise a `plugin.wasm` already
there is packed. Repeat `--plugin` for several plugins, or drop them in
`.dev-plugin-registry/plugins.d/` so every run includes them. `--no-samples` leaves the sample
plugins out. A `--plugin` with the same directory name as a sample replaces it.

`--publish` rebuilds the repo, sends `SIGHUP` to the running local registry, checks that it now
serves the new catalog, and exits. Servers see the change on their next store refresh. To show up
as an update, bump the version in both `bundle.json` (`Version`) and `manifest.json` (`version`):
`beamfall-plugin pack` takes the version from `bundle.json`, so the script refuses a directory
where the two differ.

Each build uses the current Unix time as the catalog sequence, because servers ignore a catalog
whose sequence they already hold. It keeps the previous signed revocation list, because a
running `plugin-server` refuses to reload a different list with the same version.

## A registry on another host (Docker)

Build the repo, then serve it from any image that contains `beamfall`, such as the server image:

```sh
script/dev-plugin-registry.sh --build-only --public-url http://HOST:8099 \
  --push HOST:/srv/beamfall-plugin-registry
ssh HOST docker run -d --name beamfall-plugin-registry --restart unless-stopped \
  -p 8099:8099 -v /srv/beamfall-plugin-registry:/registry:ro \
  --entrypoint beamfall IMAGE plugin-server --listen :8099 \
  --catalog /registry/repo/catalog-index.v2.json \
  --revocations /registry/repo/revocations.json --artifacts-dir /registry/repo/artifacts \
  --trusted-key KID=PUB --allow-third-party
```

If the server container uses host networking and runs as a fixed user (Unraid images run as
`99:100`), give the registry the same `--network host --user` in place of `-p`. The pushed repo is
world-readable, so any user can serve it. `--build-only` prints the exact `plugin-server` flags, `KID=PUB` included. Then register the
registry on the test server, with its own data dir:

```sh
docker exec SERVER beamfall plugin registry add --data-dir DATA_DIR --id dev-test-plugins \
  --name "Dev test plugins" --url http://HOST:8099 --public-key KID=PUB --author-key KID=PUB \
  --checks-version 1 --allow-third-party
```

To publish to that registry later:

```sh
script/dev-plugin-registry.sh --publish --plugin ../my-plugin \
  --public-url http://HOST:8099 --push HOST:/srv/beamfall-plugin-registry \
  --push-reload 'docker kill -s HUP beamfall-plugin-registry'
```

Old artifacts are pruned on the host only once `--public-url` serves the new catalog after the
reload; without both flags they are kept. A plugin whose bytes changed under the same version is
refused, because servers still hold the old checksum: bump the version.

The push updates the remote repo in place, because `plugin-server` holds its artifacts directory
open. Push from the same state dir every time, so the revocation list stays the one the remote
server already holds. The Beamfall server must be able to reach the registry URL. Loopback and
private LAN addresses are allowed, but link-local and cloud-metadata addresses are not.
