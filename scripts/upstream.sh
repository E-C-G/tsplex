#!/bin/sh
# Reports what changed upstream as GitHub issues. The upstream workflow runs it.
#
# Usage: scripts/upstream.sh tailscale|tailmix|vulnerabilities
#
# With DRY_RUN=1 it prints what it would do, and neither pushes nor calls GitHub.

set -eu

root=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
cd "$root"
tmp=$(mktemp -d "${TMPDIR:-/tmp}/tsplex-upstream.XXXXXX")
trap 'rm -rf "$tmp"' EXIT HUP INT TERM
repository=${GITHUB_REPOSITORY:-E-C-G/tsplex}
dry_run=${DRY_RUN:-}

run() {
	if [ -n "$dry_run" ]; then
		printf 'would run: %s\n' "$*"
	else
		"$@"
	fi
}

# issue KEY TITLE BODY_FILE keeps one open issue per key, found by a marker in
# its body. An unchanged issue is left alone.
issue() {
	marker="<!-- upstream-watch: $1 -->"
	{ cat "$3"; printf '\n%s\n' "$marker"; } >"$tmp/body.md"
	if [ -n "$dry_run" ]; then
		printf 'would open or update issue: %s\n' "$2"
		cat "$tmp/body.md"
		return
	fi
	number=$(open_issue "$marker")
	if [ -z "$number" ]; then
		gh issue create --repo "$repository" --title "$2" --body-file "$tmp/body.md"
		return
	fi
	gh issue view "$number" --repo "$repository" --json title,body --jq '.title + "\n" + .body' | tr -d '\r' >"$tmp/old"
	{ printf '%s\n' "$2"; cat "$tmp/body.md"; } >"$tmp/new"
	if ! diff -qB "$tmp/old" "$tmp/new" >/dev/null; then
		gh issue edit "$number" --repo "$repository" --title "$2" --body-file "$tmp/body.md"
	fi
}

# resolve KEY closes the key's issue once there is nothing left to report.
resolve() {
	if [ -n "$dry_run" ]; then
		printf 'would close any issue for %s\n' "$1"
		return
	fi
	number=$(open_issue "<!-- upstream-watch: $1 -->")
	if [ -n "$number" ]; then
		gh issue close "$number" --repo "$repository" --comment "Nothing left to do."
	fi
}

open_issue() {
	gh issue list --repo "$repository" --state open --author 'app/github-actions' --limit 100 --json number,body |
		jq -r --arg marker "$1" 'map(select(.body | contains($marker))) | first | .number // empty'
}

tailscale() {
	current=$(go list -m -f '{{.Version}}' tailscale.com)
	# Stable releases have an even minor version.
	latest=$(go list -m -versions -f '{{range .Versions}}{{println .}}{{end}}' tailscale.com |
		grep -E '^v[0-9]+\.[0-9]*[02468]\.[0-9]+$' | sort -V | tail -n 1)
	if [ "$(printf '%s\n%s\n' "$current" "$latest" | sort -V | tail -n 1)" = "$current" ]; then
		echo "Tailscale $current is the latest stable version"
		resolve tailscale
		return
	fi
	branch="tailscale-$latest"
	compare="https://github.com/tailscale/tailscale/compare/$current...$latest"
	if [ -z "$dry_run" ] && git ls-remote --exit-code --heads origin "$branch" >/dev/null; then
		echo "branch $branch exists"
	else
		git switch -q -c "$branch"
		go get "tailscale.com@$latest"
		go mod tidy
		./scripts/licenses.sh update
		git add go.mod go.sum licenses/tailmix.md
		git -c user.name='github-actions[bot]' -c user.email='41898282+github-actions[bot]@users.noreply.github.com' \
			commit -q -m "go.mod: update Tailscale to $latest"
		run git push origin "$branch"
		# A push made with the workflow's token starts no workflow by itself.
		run gh workflow run checks.yml --repo "$repository" --ref "$branch"
	fi
	cat >"$tmp/tailscale.md" <<EOF
tsplex embeds Tailscale $current; the latest stable version is $latest. Security fixes only reach users through a new tsplex release.

- [Security bulletins](https://tailscale.com/security-bulletins) and [changes]($compare)
- [Checks of the prepared branch](https://github.com/$repository/actions/workflows/checks.yml?query=branch%3A$branch)
- [Open the pull request](https://github.com/$repository/compare/main...$branch?expand=1)

\`tsnet/\` and \`netns/\` are modified copies: before merging, see whether \`tsnet/tsnet.go\` or \`net/netns/\` changed upstream and carry over what matters.
EOF
	issue tailscale "Update Tailscale to $latest" "$tmp/tailscale.md"
}

tailmix() {
	git fetch -q --no-tags https://github.com/maisem/tailmix.git main
	head=$(git rev-parse FETCH_HEAD)
	count=$(git rev-list --count --no-merges "HEAD..$head")
	if [ "$count" -eq 0 ]; then
		echo "no new tailmix changes"
		resolve tailmix
		return
	fi
	base=$(git merge-base HEAD "$head")
	{
		printf 'tailmix has %s changes that tsplex does not have ([compare](https://github.com/maisem/tailmix/compare/%s...%s)):\n\n```\n' \
			"$count" "$base" "$head"
		git log --no-merges --max-count=50 --format='%h %s' "HEAD..$head" | tr -d '`'
		printf '```\n\nMerge them with `git merge`, not one by one, so that the next comparison starts from here.\n'
	} >"$tmp/tailmix.md"
	issue tailmix "Merge $count new tailmix changes" "$tmp/tailmix.md"
}

vulnerabilities() {
	status=0
	go build -o "$tmp/govulncheck" golang.org/x/vuln/cmd/govulncheck
	for goos in windows linux; do
		printf '\n### %s\n\n```\n' "$goos" >>"$tmp/vulnerabilities.md"
		result=0
		GOOS=$goos "$tmp/govulncheck" ./cmd/tailmix ./cmd/tailmixd ./cmd/tailmix-tray >"$tmp/out" 2>&1 || result=$?
		cat "$tmp/out"
		# 3 means that the code reaches a known vulnerability.
		case $result in
			0) ;;
			3) status=3 ;;
			*) exit "$result" ;;
		esac
		tr -d '`' <"$tmp/out" | head -c 20000 >>"$tmp/vulnerabilities.md"
		printf '\n```\n' >>"$tmp/vulnerabilities.md"
	done
	if [ "$status" -eq 0 ]; then
		resolve vulnerabilities
		return
	fi
	issue vulnerabilities "Known vulnerabilities in tsplex's code" "$tmp/vulnerabilities.md"
}

case ${1:-} in
	tailscale | tailmix | vulnerabilities) "$1" ;;
	*)
		echo "usage: $0 tailscale|tailmix|vulnerabilities" >&2
		exit 2
		;;
esac
