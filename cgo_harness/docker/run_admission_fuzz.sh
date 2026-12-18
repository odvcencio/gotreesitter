#!/usr/bin/env bash
# Run the root-module fuzzer with the separate, pinned C harness available
# for D8 splits. Keep the Go crash corpus visible to fuzz-nightly.
set -euo pipefail
cd "$(dirname "$0")/../.."
case "${1:-}" in
  FuzzAdmissionRouteEquality|FuzzJavaScriptAdmissionRouteEquality) ;;
  *) echo "usage: $0 <admission fuzz target> <fuzztime|seeds>" >&2; exit 2 ;;
esac

# Patched JavaScript and Swift require the pinned generators in this image.
runner=cgo_harness/docker/run_parity_in_docker.sh
bash "$runner" --build-only
# A second job can replace the shared tag. Check the recipe and resolve
# the immutable image ID in the same inspection.
tag=$(bash "$runner" --print-image-tag)
recipe=$(bash "$runner" --print-recipe-digest)
metadata=$(docker image inspect --format '{{.Id}} {{index .Config.Labels "org.gotreesitter.harness-recipe"}}' "$tag")
read -r image label <<< "$metadata"
if [[ -z "$image" || "$label" != "$recipe" ]]; then
  echo "admission harness image does not match recipe $recipe" >&2
  exit 1
fi
docker run --rm --init --user "$(id -u):$(id -g)" \
  --memory 4g --memory-swap 4g --cpus 2 --pids-limit 512 \
  -v "$PWD:/workspace:ro" -w /workspace \
  -v "$PWD/roottest/admission/testdata/fuzz:/workspace/roottest/admission/testdata/fuzz" \
  -e HOME=/tmp -e GOPATH=/tmp/go -e GOFLAGS=-p=1 -e GOWORK=off \
  -e GOMAXPROCS="${GOMAXPROCS:-2}" -e GOMEMLIMIT=3GiB \
  -e GTS_PARITY_C_REF_BUILD_CACHE=/tmp/grammar-cache \
  -e GTS_ADMISSION_C_ORACLE=/tmp/admission-c.test \
  "$image" \
  bash -euo pipefail -c '
    go -C cgo_harness test -c -tags treesitter_c_parity -o "$GTS_ADMISSION_C_ORACLE" .
    # Build each locked grammar before the fuzz worker timeout starts.
    # Prefix setup failures so fuzz_issues.py does not report them as crashes.
    (
      prewarm=javascript
      if [[ "$1" == FuzzAdmissionRouteEquality ]]; then
        prewarm=$(< /workspace/roottest/admission/testdata/route_equality_languages.txt)
      fi
      if [[ -z "$prewarm" ]]; then
        echo "admission grammar prewarm list is empty" >&2
        exit 1
      fi
      cd /workspace/cgo_harness
      GRAD_LANG=javascript GTS_ADMISSION_PREWARM="$prewarm" "$GTS_ADMISSION_C_ORACLE" \
        -test.run="^TestAdmissionLiveSplitMatchesPinnedC$" -test.v 2>&1 |
        tee /tmp/oracle.log | sed "s/^/oracle setup: /"
      grep -q "^--- PASS: TestAdmissionLiveSplitMatchesPinnedC " /tmp/oracle.log
      while IFS= read -r language; do
        grep -q "prepared pinned C grammar $language$" /tmp/oracle.log
      done <<< "$prewarm"
    )
    if [[ "$2" == seeds ]]; then
      go test ./roottest/admission -count=1 -run "^$1$" -v 2>&1 | tee /tmp/seeds.log
      grep -q "^--- PASS: $1 " /tmp/seeds.log
      grep -q "verified unlisted JavaScript seed against pinned C" /tmp/seeds.log
      if [[ "$1" == FuzzAdmissionRouteEquality ]]; then
        grep -q "lang=swift .*replay TestAdmissionLiveSplitMatchesPinnedC" /tmp/seeds.log
        grep -q "lang=python .*replay TestAdmissionLiveSplitMatchesPinnedC" /tmp/seeds.log
      fi
      exit 0
    fi
    go test ./roottest/admission -run "^$" -fuzz "^$1$" -fuzztime "$2" 2>&1 | tee /tmp/fuzz.log
    # Go counts seed replays in execs. A run that times out just after
    # baseline coverage must not count as a green night.
    seeds=$(sed -nE "s|^fuzz: .* [0-9]+/([0-9]+) completed, now fuzzing .*|\1|p" /tmp/fuzz.log)
    execs=$(sed -nE "s|^fuzz: .* execs: ([0-9]+) .*|\1|p" /tmp/fuzz.log | tail -1)
    if [[ -z "$seeds" || -z "$execs" || "$execs" -le "$seeds" ]]; then
      echo "no fuzz executions beyond the seed corpus" >&2
      exit 1
    fi
  ' bash "$1" "${2:?missing fuzztime}"
