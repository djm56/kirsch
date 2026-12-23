#!/usr/bin/env bash
# Builds the throwaway repository the demo runs in: a tiny Go program in a
# fresh Git repo under /tmp, so no personal path or real project shows on
# screen. Run by demo.tape (hidden); safe to run again, it starts clean.
set -euo pipefail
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
git add -A
git commit -q -m "Hello, world"
