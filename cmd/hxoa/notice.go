package main

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

// printNotices shows what rode along on a response: files you read that
// another connection changed, background jobs that ended.
func printNotices(h string) {
	if h == "" {
		return
	}
	raw, err := base64.StdEncoding.DecodeString(h)
	var list []string
	if err != nil || json.Unmarshal(raw, &list) != nil {
		return
	}
	for _, n := range list {
		for _, l := range strings.Split(n, "\n") {
			fmt.Fprintln(os.Stderr, "# "+l)
		}
	}
}

// cmdMerge merges this worker's branch into the user's current branch, the
// same as the panel's merge button; used when the repo has no remote.
func cmdMerge(c *config) error {
	var reply struct {
		Base   string `json:"base"`
		Output string `json:"output"`
	}
	if err := call(c, "POST", "/v1/merge", nil, map[string]any{}, &reply); err != nil {
		return err
	}
	fmt.Printf("已合入 %s\n%s\n", reply.Base, strings.TrimSpace(reply.Output))
	return nil
}
