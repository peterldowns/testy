// Command testy syncs and maintains project-local test helpers.
package main

import (
	"fmt"
	"io"
	"io/fs"
	"os"

	testy "github.com/peterldowns/testy"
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
	case "lint":
		return runLint(args[1:])
	case "generate":
		return runGenerate(args[1:])
	case "skill":
		if len(args) != 1 {
			return fmt.Errorf("skill takes no arguments")
		}
		skill, err := fs.ReadFile(testy.Source(), "SKILL.md")
		if err != nil {
			return err
		}
		_, err = os.Stdout.Write(skill)
		return err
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

func usage(w io.Writer) {
	fmt.Fprintf(w, `# Docs: https://github.com/peterldowns/testy
# Version: %s

testy is a tool for maintaining your own internal test helpers library
based on peterldowns/testy.

Usage:
  testy sync [--check] [--diff] [destination]
      Copy testy into your module. --check reports drift without writing;
      --diff also shows the changes. Both exit nonzero when changes are needed.
  testy generate [destination]   generate missing assert wrappers
  testy lint [destination]       check helper signatures and wrappers
  testy skill                    print the migration skill
  testy version                  print the CLI version
  testy help                     show this message

The destination defaults to internal/testy, relative to the Go module root.
Run go mod tidy after the first sync. Keep custom helpers outside test_*.go.
`, toolVersion())
}
