#!/usr/bin/env bash
# Prints which of CI's slow jobs to run, as name=true or name=false.
#
#   .github/scripts/ci-changes.sh <the pull request's base branch, or "">
#
# All of them, except on a pull request
#   - into a milestone: only those whose code it changes
#   - that changes nothing but docs and release notes: none
# On a pull request HEAD is GitHub's merge of it, so HEAD^1 is its base.
set -euo pipefail

files=
all=true
# Docs, the license, and what a release's notes change: also the date of the
# advisories in versions.yaml, which the go job tests
docs='^(LICENSE|NOTICE|.*\.md|docs/.*|internal/nodechecks/versions\.yaml)$'
if [[ -n "${1:-}" ]]; then
	files="$(git diff --name-only --no-renames HEAD^1 HEAD)"
	echo "Changed:" >&2
	echo "$files" >&2
	if [[ "$1" == milestone/* ]] || { [[ -n "$files" ]] && ! grep -qvE "$docs" <<<"$files"; }; then all=false; fi
fi

# pick NAME REGEX: whether a changed file matches
pick() {
	local run=$all
	if grep -qE "^($2|\.github/workflows/ci\.yml$|\.github/scripts/ci-changes\.sh$)" <<<"$files"; then run=true; fi
	echo "$1=$run"
	echo "$1=$run" >&2
}

pick image 'internal/deploy/|Dockerfile$|docker-entrypoint\.sh$|scripts/test-(files-apart|stack-security|interrupted-deploy|security-try|sandbox|quarantine|node-checks|container-checks)\.sh$'
# test-gateway.sh reads the installer
pick lb 'lb/|internal/(lb|wgnet)/|scripts/install-server\.sh$'
# Its tests include some of internal/deploy
pick wg 'wg/|internal/(wgnet|nodeports|isolation|deploy)/'
pick install_cli 'scripts/install-cli\.|scripts/test-(install-cli|cli-)|build\.sh$'
