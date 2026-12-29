package ghpool

import "testing"

func TestClassify(t *testing.T) {
	author, review := Use{Role: RoleAuthor}, Use{Role: RoleReview}
	core, gql := Use{Res: Core}, Use{Res: GraphQL}
	for cmd, want := range map[string]Use{
		"git commit -m x":                                           author,
		"cd x && git -C y push origin HEAD":                         author,
		"git status && git log -1":                                  author, // no GitHub call: the author as before
		"gh pr create --fill":                                       author,
		"gh issue create -t x -b y":                                 author,
		"gh pr merge 3 --squash":                                    author,
		"gh pr comment 3 -b hi":                                     author,
		"gh pr review 3 --approve":                                  review,
		"gh pr review 3 -c -b 'nit: x'":                             review,
		"gh api repos/a/b/pulls/3/reviews -f event=APPROVE":         review,
		"gh api -X POST /repos/a/b/pulls/3/comments --input c.json": review,
		"gh api repos/a/b/pulls/comments/9/replies -f body=ok":      review,
		"gh pr view 3 --json state":                                 gql,
		"gh pr checks 3":                                            gql,
		"gh run list -L 5":                                          core,
		"gh api repos/a/b/pulls":                                    core,
		"gh api --method GET search/issues -f q=x":                  core,
		"gh api -XPATCH repos/a/b/issues/1 -f state=closed":         author,
		"gh api repos/a/b/issues -f title=x":                        author,
		"gh api graphql -f query='query { viewer { login } }'":      gql,
		"gh api graphql -f query='mutation { addStar }'":            author,
		"for i in 1 2; do gh pr checks 3; sleep 5; done":            gql,
		"x=$(gh api user --jq .login); echo $x":                     core,
		"gh pr view 3 && gh pr review 3 --approve":                  review,
		"gh pr view 3 && gh pr review 3 --approve && git push":      author,
		"GH_DEBUG=1 gh pr list":                                     gql,
		"{ gh run view 1; }":                                        core,
		"gh auth status && gh pr list":                              gql,
		"echo 'gh pr merge 3'":                                      author,
		"gh pr diff 3 | head":                                       core,
		"/usr/bin/gh pr list":                                       gql,
	} {
		if got := Classify(cmd); got != want {
			t.Errorf("%q -> %+v, want %+v", cmd, got, want)
		}
	}
}
