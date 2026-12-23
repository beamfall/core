# Linux gate host image (CORE-4852): the toolchains a Beamfall gate needs on
# Linux, each pinned by version and digest in pins.env. provision.sh passes the
# pins as build arguments; it is the only supported way to build this image.
#
# Not here, on purpose: Docker (the FFmpeg tone-map and image steps SKIP without
# a daemon unless the change reaches them, and then the gate fails closed and
# the run belongs on the Mac), Playwright browsers, Rust, and Android emulators.
# The default is pins.env's DEBIAN_IMAGE, by tag and digest, so a build without
# provision.sh still gets the pinned base; check-pins.sh refuses a tag in either
# place and a default that differs from pins.env.
ARG DEBIAN_IMAGE=debian:trixie-slim@sha256:353279db7fe205451ab3aaf24621c31ce51c344b72fc8a1e9e8003dc03833747
FROM ${DEBIAN_IMAGE}

ARG GO_VERSION
ARG GO_SHA256
ARG NODE_VERSION
ARG NODE_SHA256
ARG JDK_URL
ARG JDK_SHA256
ARG ANDROID_CMDLINE_TOOLS_URL
ARG ANDROID_CMDLINE_TOOLS_SHA1
ARG ANDROID_PACKAGES
ARG GOLANGCI_LINT_VERSION
ARG GOVULNCHECK_VERSION
ARG OPENSPEC_VERSION

SHELL ["/bin/bash", "-euo", "pipefail", "-c"]
ENV DEBIAN_FRONTEND=noninteractive LANG=C.UTF-8 LC_ALL=C.UTF-8

# ffmpeg and ripgrep as the hosted Linux gate installed them (.github/workflows). bubblewrap is the
# Linux integration-worker sandbox (internal/integrationhost/sandbox_linux.go).
RUN apt-get update -qq \
 && apt-get install -y -qq --no-install-recommends \
      bash bubblewrap build-essential ca-certificates curl ffmpeg file git jq make perl procps \
      python3 ripgrep rsync shellcheck tzdata unzip xz-utils zip \
 && rm -rf /var/lib/apt/lists/*

RUN curl -fsSL --retry 5 -o /tmp/go.tgz "https://go.dev/dl/go${GO_VERSION}.linux-amd64.tar.gz" \
 && echo "${GO_SHA256}  /tmp/go.tgz" | sha256sum --check --strict \
 && tar -C /usr/local -xzf /tmp/go.tgz && rm /tmp/go.tgz

RUN curl -fsSL --retry 5 -o /tmp/node.txz "https://nodejs.org/dist/v${NODE_VERSION}/node-v${NODE_VERSION}-linux-x64.tar.xz" \
 && echo "${NODE_SHA256}  /tmp/node.txz" | sha256sum --check --strict \
 && mkdir -p /opt/node && tar -C /opt/node --strip-components=1 -xJf /tmp/node.txz && rm /tmp/node.txz

RUN curl -fsSL --retry 5 -o /tmp/jdk.tgz "${JDK_URL}" \
 && echo "${JDK_SHA256}  /tmp/jdk.tgz" | sha256sum --check --strict \
 && mkdir -p /opt/jdk && tar -C /opt/jdk --strip-components=1 -xzf /tmp/jdk.tgz && rm /tmp/jdk.tgz

ENV GOROOT=/usr/local/go JAVA_HOME=/opt/jdk ANDROID_HOME=/opt/android-sdk ANDROID_SDK_ROOT=/opt/android-sdk
ENV PATH=/opt/gate-tools/bin:/usr/local/go/bin:/opt/node/bin:/opt/jdk/bin:/opt/android-sdk/cmdline-tools/latest/bin:/opt/android-sdk/platform-tools:$PATH

# Accepting the SDK licences was approved by the owner on 2026-12-19 (CORE-4852).
# The SDK stays read-only at run time, as on wsl-lanes: a gate that needs a
# package not listed in pins.env fails naming it instead of fetching it.
RUN curl -fsSL --retry 5 -o /tmp/clt.zip "${ANDROID_CMDLINE_TOOLS_URL}" \
 && echo "${ANDROID_CMDLINE_TOOLS_SHA1}  /tmp/clt.zip" | sha1sum --check --strict \
 && mkdir -p /opt/android-sdk/cmdline-tools \
 && unzip -q /tmp/clt.zip -d /tmp/clt && mv /tmp/clt/cmdline-tools /opt/android-sdk/cmdline-tools/latest \
 && rm -rf /tmp/clt /tmp/clt.zip \
 && { yes || true; } | sdkmanager --licenses >/dev/null \
 && IFS=' ' read -r -a pkgs <<<"${ANDROID_PACKAGES}" \
 && sdkmanager --install "${pkgs[@]}" >/dev/null \
 && chmod -R a-w /opt/android-sdk

# Gate tools, built with the pinned Go into a directory outside any GOPATH the
# gate uses, then the module cache they used is dropped.
RUN export GOPATH=/tmp/gopath GOBIN=/opt/gate-tools/bin GOFLAGS=-modcacherw \
 && go install "github.com/golangci/golangci-lint/v2/cmd/golangci-lint@${GOLANGCI_LINT_VERSION}" \
 && go install "golang.org/x/vuln/cmd/govulncheck@${GOVULNCHECK_VERSION}" \
 && rm -rf /tmp/gopath /root/.cache

RUN npm install -g --no-audit --no-fund "@fission-ai/openspec@${OPENSPEC_VERSION}" \
 && rm -rf /root/.npm

# The gate runs as an unprivileged user: core's tests check file modes and
# permission refusals, which root would bypass. uid 1000 owns the caches and
# workspaces mounted from the host.
RUN useradd --create-home --uid 1000 --shell /bin/bash gate
USER gate
# Tests that commit need an identity. The bare repositories the host pushes into
# are owned by root, so the gate user trusts them explicitly.
RUN git config --global user.name "Beamfall gate" \
 && git config --global user.email gate@localhost \
 && git config --global safe.directory '*'
ENV HOME=/home/gate GOPATH=/home/gate/go GOCACHE=/cache/go-build GOMODCACHE=/cache/go-mod \
    npm_config_cache=/cache/npm GRADLE_USER_HOME=/cache/gradle GOLANGCI_LINT_CACHE=/cache/golangci-lint \
    OPENSPEC_TELEMETRY=0 GOTOOLCHAIN=local
WORKDIR /work
