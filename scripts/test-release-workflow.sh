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
step() {
	awk -v name="- name: $1" '
		index($0, name) { found = 1; next }
		found && /^      - name:/ { exit }
		found' "$prepare" > "$test_dir/$2.yml"
}
step 'Check out main and release tags' checkout-main
step 'Commit and tag validated release metadata' push
# The bypass token must never sit in git config while the checks run dependency code.
require "$test_dir/checkout-main.yml" 'persist-credentials: false' \
	'the main checkout must not save credentials in git config'
reject "$test_dir/checkout-main.yml" 'token:' \
	'the main checkout must not get the app token'
require "$test_dir/push.yml" 'APP_TOKEN: \$\{\{ steps\.app-token\.outputs\.token \}\}' \
	'the push step must get the app token'
require "$test_dir/push.yml" 'git push "\$RELEASE_REMOTE" HEAD:main' \
	'the release commit must be pushed with the app token'
require "$test_dir/push.yml" 'git push "\$RELEASE_REMOTE" "\$TAG"' \
	'the release tag must be pushed with the app token'
reject "$test_dir/push.yml" 'git push origin' \
	'pushes to origin would run without the app token'
awk '/- name: Mint release app token/ { print "mint"; exit }
	/- name: Run required checks and verify the candidate package/ { print "checks"; exit }' \
	"$prepare" | grep -qx checks || fail 'the app token must be minted after the checks run'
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

# A pending tag run must not share a concurrency group with dispatch runs: a
# newly queued run cancels the pending one, which would drop the publish.
require "$workflow" '^  group: plugin-release-\$\{\{ github\.event_name \}\}$' \
	'the concurrency group must be per event, so a dispatch cannot cancel a pending publish'

printf 'release workflow tests passed\n'
