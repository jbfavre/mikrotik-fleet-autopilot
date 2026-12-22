#!/usr/bin/env bash
set -euo pipefail

workflow="$(git rev-parse --show-toplevel)/.github/workflows/auto-merge.yml"
grep -Fqx '  pull_request_target:' "$workflow"
if grep -Fqx '  pull_request:' "$workflow"; then
  echo "unprivileged pull_request trigger is still present" >&2
  exit 1
fi
grep -Fq "github.event.pull_request.user.login == 'dependabot[bot]'" "$workflow"
grep -Fq "needs.fetch-metadata.outputs.package-ecosystem == 'github_actions'" "$workflow"
grep -Fq "needs.fetch-metadata.outputs.update-type == 'version-update:semver-patch'" "$workflow"
grep -Fq "needs.fetch-metadata.outputs.update-type == 'version-update:semver-minor'" "$workflow"
if grep -Fq "needs.fetch-metadata.outputs.update-type == 'version-update:semver-major'" "$workflow"; then
  echo "major Dependabot updates must not be eligible" >&2
  exit 1
fi

eligible() {
  local author=$1 ecosystem=$2 update_type=$3
  [[ "$author" == dependabot\[bot\] && "$ecosystem" == github_actions &&
    ( "$update_type" == version-update:semver-patch || "$update_type" == version-update:semver-minor ) ]]
}

eligible 'dependabot[bot]' github_actions version-update:semver-patch
eligible 'dependabot[bot]' github_actions version-update:semver-minor
for input in \
  'dependabot[bot] github_actions version-update:semver-major' \
  'dependabot[bot] github_actions unknown' \
  'dependabot[bot] gomod version-update:semver-patch' \
  'other github_actions version-update:semver-patch'; do
  read -r author ecosystem update_type <<< "$input"
  if eligible "$author" "$ecosystem" "$update_type"; then
    echo "ineligible Dependabot update unexpectedly passed: $input" >&2
    exit 1
  fi
done

echo "Dependabot eligibility checks passed"
