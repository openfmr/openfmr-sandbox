#!/bin/sh
# Builds both programs for the server into out/. go.mod says which version of OpenFMR.
set -eu
cd "$(dirname "$0")/.."
export CGO_ENABLED=0 GOOS=linux GOARCH=amd64
go build -trimpath -ldflags="-s -w" -o out/openfmr github.com/openfmr/openfmr/cmd/openfmr
go build -trimpath -ldflags="-s -w" -o out/sandbox .
