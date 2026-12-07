#!/bin/sh
# Guards the release workflow's push identity and single publish path (#43).
set -eu

repo_dir=$(CDPATH= cd "$(dirname "$0")/.." && pwd)
workflow=$repo_dir/.github/workflows/release.yml
test_dir=$(mktemp -d)
trap 'rm -rf "$test_dir"' EXIT

# Split the workflow into its two jobs (job keys sit at two-space indent).
awk -v out="$test_dir" '
	/^  [a-z][a-z-]*:$/ { job = substr($1, 1, length($1) - 1) }
	job != "" { print > (out "/" job ".yml") }
' "$workflow"

fail() {
	printf 'release workflow: %s\n' "$1" >&2
	exit 1
}

require() {
	file=$1
	pattern=$2
	message=$3
	grep -Eq -- "$pattern" "$file" || fail "$message"
}

reject() {
	file=$1
	pattern=$2
	message=$3
	! grep -Eq -- "$pattern" "$file" || fail "$message"
}

prepare=$test_dir/prepare.yml
publish=$test_dir/publish.yml
[ -f "$prepare" ] || fail 'job prepare is missing'
[ -f "$publish" ] || fail 'job publish is missing'

# The release commit is pushed as the release app, which bypasses the main ruleset.
require "$prepare" 'uses: actions/create-github-app-token@[0-9a-f]{40} # v3' \
	'prepare must mint a token with a SHA-pinned actions/create-github-app-token v3'
require "$prepare" 'client-id: \$\{\{ vars\.RELEASE_APP_CLIENT_ID \}\}' \
	'the app token must use vars.RELEASE_APP_CLIENT_ID'
require "$prepare" 'private-key: \$\{\{ secrets\.RELEASE_APP_PRIVATE_KEY \}\}' \
	'the app token must use secrets.RELEASE_APP_PRIVATE_KEY'
awk '/- name: Check out main and release tags/ { step = 1; next }
	step && /^      - name:/ { exit }
	step' "$prepare" > "$test_dir/checkout-main.yml"
require "$test_dir/checkout-main.yml" 'token: \$\{\{ steps\.app-token\.outputs\.token \}\}' \
	'the main checkout must use the app token, or git pushes with GITHUB_TOKEN'
require "$prepare" 'git config user\.name "escendit-release\[bot\]"' \
	'the release commit must be authored by escendit-release[bot]'
require "$prepare" 'git config user\.email "366125712\+escendit-release\[bot\]@users\.noreply\.github\.com"' \
	'the release commit must use the escendit-release[bot] noreply email'
reject "$workflow" 'github-actions\[bot\]' 'the default Actions bot must not author release commits'
require "$prepare" '^      contents: read$' 'prepare must not need GITHUB_TOKEN write access'

# The app-token tag push starts the publish run; the dispatch run must not publish too.
require "$publish" "^    if: \\\$\\{\\{ github\\.event_name == 'push' \\}\\}$" \
	'publish must run only for tag pushes'
reject "$publish" '^    needs:' 'publish must not depend on the dispatch-only prepare job'
reject "$publish" 'needs\.prepare' 'publish must not read prepare outputs'

printf 'release workflow tests passed\n'
