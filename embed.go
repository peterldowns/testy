// Package testy provides helpers shared by the check and assert packages.
package testy

import (
	"embed"
	"io/fs"
)

//go:embed helpers.go helpers_test.go check/*.go assert/*.go common/*.go LICENSE SKILL.md
var coreFS embed.FS

// Source returns the source, license, and migration skill used by the testy CLI.
func Source() fs.FS { return coreFS }
