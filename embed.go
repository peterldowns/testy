// Package testy embeds the source of the core helper packages (check,
// assert, and common) so that the "testy sync" command can copy them into a
// consuming module's own source tree.
//
// Normal users of testy never need to import this package; they import
// github.com/peterldowns/testy/check and github.com/peterldowns/testy/assert
// directly, or vendor them with:
//
//	go run github.com/peterldowns/testy/cmd/testy@latest sync pkg/testy
package testy

import (
	"embed"
	"io/fs"
)

//go:embed check assert common
var coreFS embed.FS

// Source returns a filesystem containing the Go source of the check, assert,
// and common packages, rooted so that files are addressed as e.g.
// "check/check.go". It is consumed by the "testy sync" command; there is no
// reason for normal users to call it.
func Source() fs.FS { return coreFS }
