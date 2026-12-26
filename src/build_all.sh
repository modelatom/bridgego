#!/usr/bin/env bash
set -e
cd "$(dirname "$0")"
export GOPROXY="${GOPROXY:-https://goproxy.cn,direct}"
export GOSUMDB=off
VER="1.2.0-go-20261225"
LDFLAGS="-s -w -X main.bridgeVersion=${VER}"
go build -ldflags "$LDFLAGS" -o ../windows/BridgeGo.exe .
GOOS=linux GOARCH=amd64 go build -ldflags "$LDFLAGS" -o ../linux/BridgeGo .
GOOS=darwin GOARCH=arm64 go build -ldflags "$LDFLAGS" -o ../mac/BridgeGo-arm64 .
GOOS=darwin GOARCH=amd64 go build -ldflags "$LDFLAGS" -o ../mac/BridgeGo-amd64 .
echo "built ${VER}"
