#!/bin/sh
# Compila los binarios de release (linux amd64 y arm64) con Docker, sin instalar Go en la máquina.
# Uso: ./build.sh   → dist/watchmyvps-agent-linux-<arch> + .sha256
# La versión sale de version.txt: el panel la lee para avisar a los servidores con un agente anterior. Para publicar una nueva, cámbiala ahí.
set -eu
cd "$(dirname "$0")"
VERSION="${1:-$(cat version.txt)}"
mkdir -p dist
docker run --rm -v "$PWD":/src -w /src -v watchmyvps_gocache:/root/.cache/go-build golang:1.26-alpine sh -c "
  set -e
  go test ./...
  for arch in amd64 arm64; do
    CGO_ENABLED=0 GOOS=linux GOARCH=\$arch go build -trimpath -ldflags '-s -w -X main.version=$VERSION' \
      -o dist/watchmyvps-agent-linux-\$arch ./cmd/watchmyvps-agent
    (cd dist && sha256sum watchmyvps-agent-linux-\$arch > watchmyvps-agent-linux-\$arch.sha256)
  done
"
ls -lh dist
