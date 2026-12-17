#!/bin/sh
set -eu

# The Docker context omits .git. Identify an untagged build by its actual inputs.
revision=${VCS_REF:-}
if [ -z "$revision" ]; then
  inputs=""
  for p in cmd internal web deploy go.mod go.sum; do
    if [ -e "$p" ]; then
      inputs="$inputs $p"
    fi
  done
  # shellcheck disable=SC2086
  digest=$(find $inputs -type f -exec sha256sum {} \; | LC_ALL=C sort | sha256sum | cut -c1-12)
  revision=source-$digest
fi
stamp=${BUILD_TIME:-$(date -u '+%Y-%m-%dT%H:%M:%SZ')}
pkg=github.com/orbishub/orbishub/internal/version
ldflags="-s -w -X $pkg.Commit=$revision -X $pkg.BuildTime=$stamp"
if [ -n "${VERSION:-}" ]; then
  ldflags="-X $pkg.Version=$VERSION $ldflags"
fi
GOOS=${TARGETOS:-$(go env GOOS)}
GOARCH=${TARGETARCH:-$(go env GOARCH)}
export GOOS GOARCH
if [ -n "${BUILD_TAGS:-}" ]; then
  go build -trimpath -tags "$BUILD_TAGS" -ldflags "$ldflags" -o /out/orbishub ./cmd/orbishub
else
  go build -trimpath -ldflags "$ldflags" -o /out/orbishub ./cmd/orbishub
fi
