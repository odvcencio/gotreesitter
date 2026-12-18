#!/usr/bin/env bash
# Print only the immutable ID so callers can run the image they checked.
set -euo pipefail
runner="$(dirname "${BASH_SOURCE[0]}")/run_parity_in_docker.sh"
# The runner creates its output directory even on a cache hit. Image
# selection should work when the source tree is mounted read-only.
bash "$runner" --out-root "${TMPDIR:-/tmp}" --build-only >&2
tag=$(bash "$runner" --print-image-tag)
recipe=$(bash "$runner" --print-recipe-digest)
# Another job can replace the shared tag. Read the ID and label together.
metadata=$(docker image inspect --format '{{.Id}} {{index .Config.Labels "org.gotreesitter.harness-recipe"}}' "$tag")
read -r image label <<< "$metadata"
if [[ ! "$image" =~ ^sha256:[0-9a-f]{64}$ || -z "$recipe" || "$label" != "$recipe" ]]; then
  echo "parity image $tag does not match recipe $recipe" >&2
  exit 1
fi
printf '%s\n' "$image"
