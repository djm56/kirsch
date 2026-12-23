#!/usr/bin/env bash
# Builds the throwaway repository the demo runs in: a tiny Go program in a
# fresh Git repo under /tmp, so no personal path or real project shows on
# screen. Run by demo.tape (hidden); safe to run again, it starts clean.
set -euo pipefail

# Build the release being shown (default: the latest tag) into /tmp, so the
# demo never depends on whatever kirsch happens to be on PATH. Built from a
# temporary worktree of the tag, with the release version stamped in.
ref="${KIRSCH_DEMO_REF:-$(git describe --tags --abbrev=0)}"
repo="$(git rev-parse --show-toplevel)"
bin=/tmp/kirsch-demo-bin
tree=/tmp/kirsch-demo-src
rm -rf "$tree" "$bin"
git -C "$repo" worktree add -q --detach "$tree" "$ref"
(cd "$tree" && go build -ldflags "-X main.version=${ref#v}" -o "$bin/kirsch" ./cmd/kirsch)
git -C "$repo" worktree remove --force "$tree"

dir=/tmp/kirsch-demo
rm -rf "$dir"
mkdir -p "$dir"
cd "$dir"
git init -q
git config user.name "Kirsch demo"
git config user.email "demo@example.invalid"
cat > go.mod <<'MOD'
module example.com/hello

go 1.23
MOD
cat > main.go <<'GO'
package main

import "fmt"

func main() {
	fmt.Println("Hello, world")
}
GO
# Let the commands the model uses to check its work (go version, go build,
# go vet, which go) run without a card, so the patch is the only approval and
# the tape always knows what is on screen. Allow entries in a project file
# apply once the project is trusted, which the last line records.
mkdir -p .kirsch
cat > .kirsch/config.toml <<'TOML'
[policy]
allow = ["go *", "gofmt *", "which *"]
TOML
git add -A
git commit -q -m "Hello, world"
"$bin/kirsch" trust --yes >/dev/null
