package server

import (
	"bytes"
	"os"
	"path/filepath"
)

// The kit is what credits the co-authors on everything the bot writes, whatever the command line looks like:
// a hooks directory git runs through core.hooksPath (prepare-commit-msg adds the trailers, every hook then
// runs the repository's own one) and a gh in front of PATH that gives gh pr merge a body with the trailers.
// Both read the co-authors from HXOA_COAUTHORS, one "name <email>" per line, so the files never change with them

// kitHooks are the client side hooks; each one passes through to the repository's own.
// Server side hooks and push-to-checkout are left out, since their mere presence changes what git does
var kitHooks = []string{
	"applypatch-msg", "pre-applypatch", "post-applypatch", "pre-commit", "pre-merge-commit",
	"prepare-commit-msg", "commit-msg", "post-commit", "pre-rebase", "post-checkout", "post-merge",
	"pre-push", "post-rewrite", "reference-transaction", "pre-auto-gc", "post-index-change", "sendemail-validate",
}

const kitHook = `#!/bin/sh
# hxoad GitHub App: credit the co-authors, then run the repository's own hook
name=${0##*/}
if [ "$name" = prepare-commit-msg ] && [ -n "$HXOA_COAUTHORS" ] && [ -f "$1" ]; then
	printf '%s\n' "$HXOA_COAUTHORS" | while IFS= read -r who; do
		[ -n "$who" ] && git interpret-trailers --in-place --if-exists addIfDifferent --trailer "Co-authored-by: $who" "$1"
	done
fi
own=$(git config --show-scope --get-all core.hooksPath 2>/dev/null | grep -v '^command' | tail -n 1 | cut -f 2-)
if [ -z "$own" ]; then
	own=$(git rev-parse --git-common-dir 2>/dev/null)/hooks
fi
case $own in "~/"*) own=$HOME/${own#"~/"} ;; esac
if [ -x "$own/$name" ] && [ "$own/$name" -ef "$0" ]; then exit 0; fi
if [ -x "$own/$name" ]; then exec "$own/$name" "$@"; fi
exit 0
`

const kitGh = `#!/bin/sh
# hxoad GitHub App: gh pr merge credits the co-authors instead of the bot
self=$(cd "${0%/*}" && pwd)
PATH=$(printf '%s' "$PATH" | tr ':' '\n' | grep -vxF "$self" | paste -sd: -)
export PATH
if [ "$1" != pr ] || [ "$2" != merge ] || [ -z "$HXOA_COAUTHORS" ]; then exec gh "$@"; fi
pr= repo= want= i=0
for a in "$@"; do
	i=$((i + 1))
	[ "$i" -le 2 ] && continue
	case $want in
	repo) repo=$a; want=; continue ;;
	skip) want=; continue ;;
	esac
	case $a in
	-b | --body | -F | --body-file | --body=* | --body-file=* | -b?* | -F?* | -r | --rebase) exec gh "$@" ;;
	-R | --repo) want=repo ;;
	--repo=*) repo=${a#--repo=} ;;
	-t | --subject | -A | --author-email | --match-head-commit) want=skip ;;
	-*) ;;
	*) [ -z "$pr" ] && pr=$a ;;
	esac
done
heads=$(gh pr view ${pr:+"$pr"} ${repo:+-R "$repo"} --json commits --jq '.commits[].messageHeadline' 2>/dev/null | sed 's/^/* /')
trailers=$(printf '%s\n' "$HXOA_COAUTHORS" | sed '/^$/d; s/^/Co-authored-by: /')
if [ -n "$heads" ]; then body="$heads

$trailers"; else body=$trailers; fi
exec gh "$@" --body "$body"
`

// kitDirs writes the kit under dir, rewriting a file only when it differs, and returns its hooks and bin directories
func kitDirs(dir string) (hooks, bin string, err error) {
	hooks, bin = filepath.Join(dir, "hooks"), filepath.Join(dir, "bin")
	files := map[string]string{filepath.Join(bin, "gh"): kitGh}
	for _, h := range kitHooks {
		files[filepath.Join(hooks, h)] = kitHook
	}
	for p, body := range files {
		if b, err := os.ReadFile(p); err == nil && bytes.Equal(b, []byte(body)) {
			if st, err := os.Stat(p); err == nil && st.Mode().Perm()&0o100 != 0 {
				continue
			}
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return "", "", err
		}
		tmp := p + ".tmp"
		if err := os.WriteFile(tmp, []byte(body), 0o755); err != nil {
			return "", "", err
		}
		if err := os.Chmod(tmp, 0o755); err != nil {
			return "", "", err
		}
		if err := os.Rename(tmp, p); err != nil {
			return "", "", err
		}
	}
	return hooks, bin, nil
}
