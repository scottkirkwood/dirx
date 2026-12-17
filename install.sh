#!/usr/bin/env bash
set -euo pipefail

cd "$(dirname "$0")"

echo "Running unit tests..."
go test -race -v ./...

echo "Building dirx..."
go build -o dirx ./bin

INSTALL_DIR="${HOME}/.local/bin"
mkdir -p "${INSTALL_DIR}"
cp dirx "${INSTALL_DIR}/dirx"

echo "Installed dirx to ${INSTALL_DIR}/dirx"
