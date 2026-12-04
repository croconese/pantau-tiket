#!/usr/bin/env bash
# Ambil kode terbaru dari GitHub, build, lalu restart service.
set -euo pipefail
cd "$(dirname "$0")/.."
git pull --ff-only
go test ./...
CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o pantau-tiket .
sudo install -m 755 -o pantau -g pantau pantau-tiket /opt/pantau-tiket/pantau-tiket
sudo systemctl restart pantau-tiket
sleep 1
systemctl is-active pantau-tiket && echo " Update selesai: $(git log -1 --format='%h %s')"
