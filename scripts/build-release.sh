#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

VERSION="${VERSION:-${GITHUB_REF_NAME:-$(git describe --tags --always --dirty 2>/dev/null || echo dev)}}"
VERSION="${VERSION#v}"
OUT="$ROOT/dist"
STAGE="$(mktemp -d)"
trap 'rm -rf "$STAGE"' EXIT

if [ "${SKIP_WEB:-0}" != "1" ]; then
  (cd web && npm ci && npm run build)
fi

rm -rf "$OUT"
mkdir -p "$OUT"

PLATFORMS="windows/amd64 windows/arm64 linux/amd64 linux/arm64 darwin/amd64 darwin/arm64"

for platform in $PLATFORMS; do
  os="${platform%/*}"
  arch="${platform#*/}"
  name="mqttmon-${VERSION}-${os}-${arch}"
  dir="$STAGE/$name"
  bin="mqttmon"
  [ "$os" = "windows" ] && bin="mqttmon.exe"

  mkdir -p "$dir"
  CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" go build -trimpath \
    -ldflags "-s -w -X github.com/InKLaR1TY/mqttmon/internal/broker.Version=${VERSION}" \
    -o "$dir/$bin" ./cmd/mqttmon

  mkdir -p "$dir/simulator"
  (cd simulator && find . -type f \
    ! -path './.venv/*' ! -path './__pycache__/*' ! -name '*.pyc' ! -name 'devices.json' -print0 \
    | xargs -0 -I{} cp --parents {} "$dir/simulator/")

  if [ "$os" = "windows" ]; then
    sed 's/$/\r/' scripts/README_ЗАПУСК.txt > "$dir/README_ЗАПУСК.txt"
  else
    cp scripts/README_ЗАПУСК.txt "$dir/README_ЗАПУСК.txt"
  fi
  cp LICENSE "$dir/LICENSE"

  if [ "$os" = "windows" ]; then
    (cd "$STAGE" && python3 -c "
import sys, zipfile, os
name = sys.argv[1]
with zipfile.ZipFile(sys.argv[2], 'w', zipfile.ZIP_DEFLATED) as z:
    for root, _, files in os.walk(name):
        for f in files:
            p = os.path.join(root, f)
            z.write(p, p)
" "$name" "$OUT/$name.zip")
  else
    tar -C "$STAGE" -czf "$OUT/$name.tar.gz" "$name"
  fi
  echo "built $name"
done

src="mqttmon-${VERSION}-source-docker"
git archive --format=zip --prefix="$src/" \
  --add-virtual-file="$src/README_DOCKER.txt:$(sed 's/$/\r/' scripts/README_DOCKER.txt)" \
  -o "$OUT/$src.zip" HEAD
echo "built $src"

(cd "$OUT" && sha256sum * > SHA256SUMS.txt)
ls -lh "$OUT"
