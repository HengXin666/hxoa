// Package prompts holds the shipped sections of the connection prompt.
package prompts

import "embed"

// FS holds base.md, copy.md, standalone.md, home.md, pstack.md and parallel.md.
//
//go:embed *.md
var FS embed.FS
