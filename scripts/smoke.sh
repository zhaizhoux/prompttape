#!/usr/bin/env bash
set -euo pipefail

TMPDIR="$(mktemp -d)"
trap 'rm -rf "$TMPDIR"' EXIT

go build -o "$TMPDIR/prompttape" ./cmd/prompttape
"$TMPDIR/prompttape" version
"$TMPDIR/prompttape" demo
"$TMPDIR/prompttape" run --format junit --save-report "$TMPDIR/r1.json" examples/evals.json > "$TMPDIR/junit.xml"
grep -q 'failures="0"' "$TMPDIR/junit.xml"
"$TMPDIR/prompttape" compare "$TMPDIR/r1.json" "$TMPDIR/r1.json"
echo "ALL PROMPTTAPE SMOKE CHECKS PASSED!"
