#!/usr/bin/env bash
# Run from a Docker container with the repository mounted read-only. Each
# language/route gets its own process; keep partial results on the first failure.
set -euo pipefail
if [[ ! -f /.dockerenv ]]; then
  echo 'run_v1_invariant_sessions.sh requires Docker isolation' >&2
  exit 2
fi
if [[ $# != 1 ]]; then
  echo 'usage: run_v1_invariant_sessions.sh <empty-output-directory>' >&2
  exit 2
fi
repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
mkdir -p "$1"
evidence="$(cd "$1" && pwd)"
case "$evidence/" in "$repo_root/"*) echo 'output must be outside the read-only source tree' >&2; exit 2 ;; esac
python3 - "$evidence" <<'PYCODE'
from pathlib import Path
import sys
if any(Path(sys.argv[1]).iterdir()):
    raise SystemExit('output directory is not empty; preserve the prior run and choose a new directory')
PYCODE
export PATH=/usr/local/go/bin:$PATH GOMAXPROCS=1 GOWORK=off
export GOFLAGS='-p=1 -mod=readonly -buildvcs=false'
cd "$repo_root"
go version > "$evidence/go-version.txt"
go env -json GOOS GOARCH CGO_ENABLED GOVERSION > "$evidence/go-env.json"
python3 - "$evidence/source-before.json" <<'PYCODE'
from pathlib import Path
import hashlib, json, os, sys
files = {str(p): hashlib.sha256(p.read_bytes()).hexdigest() for p in sorted(Path('.').rglob('*.go')) if p.is_file()}
Path(sys.argv[1]).write_text(json.dumps({'source_sha': os.environ.get('GTS_V1_SOURCE_SHA'), 'go_files': files}, sort_keys=True) + '\n')
PYCODE
go test -c -o "$evidence/root.test" ./internal/engine > "$evidence/root-build.log" 2>&1
go build -o "$evidence/ledger" ./cmd/perfcounterledger > "$evidence/ledger-build.log" 2>&1
"$evidence/ledger" --write --output "$evidence/counters.json" > "$evidence/counter-build.log" 2>&1
python3 - "$evidence" <<'PYCODE'
from pathlib import Path
import json, re, sys
out = Path(sys.argv[1])
rows = json.loads((out / 'counters.json').read_text())['rows']
languages = sorted({row['language'] for row in rows})
reference = json.loads(Path('internal/benchfixtures/counter_ledger.json').read_text())['rows']
expected_languages = {row['language'] for row in reference}
assert set(languages) == expected_languages, 'generated ledger must cover every reviewed language'
assert languages and len(rows) == len(languages)
for language in languages:
    assert re.fullmatch(r'[a-zA-Z0-9_-]+', language), language
    assert [row['route'] for row in rows if row['language'] == language] == ['default'], language
(out / 'languages.txt').write_text('\n'.join(languages) + '\n')
PYCODE
failed=0
for route in 0; do
  while IFS= read -r language; do
    log="invariant-${route}-${language}.log"
    if GOTREESITTER_V1_INVARIANT_LANGUAGE="$language" \
      "$evidence/root.test" -test.run '^TestV1InvariantGateR4EditSession$' \
      -test.count=1 -test.v -test.timeout=5m > "$evidence/$log" 2>&1; then
      status=0
    else
      status=$?
    fi
    printf '%s\t%s\t%s\n' "$route" "$language" "$status" >> "$evidence/status.tsv"
    if [[ "$status" != 0 ]]; then
      failed="$status"
      break 2
    fi
  done < "$evidence/languages.txt"
done
# The joined receipt validation lives in check_v1_invariant_sessions.py;
# this stage validates the public receipts, and the workflow's oracle stage
# then requires the same validator in its joined (oracle) mode.
if ! python3 "$repo_root/scripts/check_v1_invariant_sessions.py" "$evidence" --public-only; then
  if [[ "$failed" != 0 ]]; then
    exit "$failed"
  fi
  exit 1
fi
exit "$failed"
