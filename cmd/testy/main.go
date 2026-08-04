// Command testy vendors the core testy helper packages (check, assert, and
// common) into a consuming module's own source tree, so a team can build its
// own project-specific test-helper package on top of them.
//
// Usage:
//
//	go run github.com/peterldowns/testy/cmd/testy@latest sync [destination]
//
// The destination defaults to pkg/testy and is resolved relative to the root
// of the Go module you run the command from. Re-running sync refreshes the
// copied files but never modifies or deletes files you add yourself, so you
// can keep custom helpers right next to the generated ones.
package main

import (
	"fmt"
	"os"
	"runtime/debug"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "testy: "+err.Error())
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		usage(os.Stderr)
		return fmt.Errorf("no command given")
	}
	switch args[0] {
	case "sync":
		return runSync(args[1:])
	case "version", "-v", "--version":
		fmt.Println(toolVersion())
		return nil
	case "help", "-h", "--help":
		usage(os.Stdout)
		return nil
	default:
		usage(os.Stderr)
		return fmt.Errorf("unknown command %q", args[0])
	}
}

func usage(w *os.File) {
	fmt.Fprint(w, `testy vendors the core testy helper packages into your module.

Usage:
  testy sync [destination]   copy check, assert, and common into destination
                             (default: pkg/testy, relative to the module root)
  testy version              print the testy version this tool was built from
  testy help                 show this message

Typical use:
  go run github.com/peterldowns/testy/cmd/testy@latest sync pkg/testy
  go mod tidy
`)
}

// toolVersion reports the version of the testy module this command was built
// from. When run via "go run ...@v1.2.3" or a "go install"ed binary it is the
// module version; during local development it is "(devel)".
func toolVersion() string {
	if bi, ok := debug.ReadBuildInfo(); ok && bi.Main.Version != "" {
		return bi.Main.Version
	}
	return "(devel)"
}
