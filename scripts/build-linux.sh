#!/usr/bin/env bash
# Use the same build and descriptor checks in pull requests and tagged releases.
set -euo pipefail

out=${1:?output directory required}
mkdir -p "$out"
for arch in amd64 arm64; do
  CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go build -trimpath -buildvcs=false \
    -ldflags='-s -w' -o "$out/integrated-recorder-adapter-soop_linux_$arch" \
    ./cmd/integrated-recorder-adapter-soop
done

cd "$out"
sha256sum integrated-recorder-adapter-soop_linux_{amd64,arm64} > SHA256SUMS
sha256sum --check SHA256SUMS
if [[ $(uname -sm) == 'Linux x86_64' ]]; then
  printf '%s\n' '{"protocol_version":1,"id":"version","method":"describe","params":{}}' \
    '{"protocol_version":1,"id":"end","method":"shutdown","params":{}}' |
    timeout 15 ./integrated-recorder-adapter-soop_linux_amd64 |
    jq -se --arg version "${2:-}" '
      length == 2 and .[0].id == "version" and .[1].id == "end" and
      (.[0].result | .id == "soop" and .protocol_version == 1 and
        ($version == "" or .version == $version) and
        (.capabilities | index("media_stream") != null) and
        (.media_types | index("mpegts") != null))'
elif [[ -n ${2:-} ]]; then
  echo "Release verification requires a Linux amd64 runner" >&2
  exit 1
fi
