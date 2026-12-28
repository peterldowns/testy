package main

import (
	"bytes"
	"fmt"
	"io"
)

// A single unified hunk per file, trimming unchanged ends to three lines of
// context. No external diff program or temporary files are needed in CI.
func (change syncChange) printDiff(w io.Writer) {
	oldName, newName := "a/"+change.name, "b/"+change.name
	if change.before == nil {
		oldName = "/dev/null"
	}
	if change.after == nil {
		newName = "/dev/null"
	}
	fmt.Fprintf(w, "--- %s\n+++ %s\n", oldName, newName)
	old, next := diffLines(change.before), diffLines(change.after)
	prefix := 0
	for prefix < len(old) && prefix < len(next) && bytes.Equal(old[prefix], next[prefix]) {
		prefix++
	}
	endOld, endNew := len(old), len(next)
	for endOld > prefix && endNew > prefix && bytes.Equal(old[endOld-1], next[endNew-1]) {
		endOld--
		endNew--
	}
	start, tail := max(0, prefix-3), min(3, len(old)-endOld)
	fmt.Fprintf(w, "@@ -%d,%d +%d,%d @@\n",
		min(start+1, len(old)), endOld+tail-start,
		min(start+1, len(next)), endNew+tail-start)
	printLines := func(mark string, lines [][]byte) {
		for _, line := range lines {
			fmt.Fprintf(w, "%s%s", mark, line)
			if line[len(line)-1] != '\n' {
				fmt.Fprintln(w, "\n\\ No newline at end of file")
			}
		}
	}
	printLines(" ", old[start:prefix])
	printLines("-", old[prefix:endOld])
	printLines("+", next[prefix:endNew])
	printLines(" ", old[endOld:endOld+tail])
}

func diffLines(data []byte) [][]byte {
	lines := bytes.SplitAfter(data, []byte{'\n'})
	if len(lines[len(lines)-1]) == 0 {
		lines = lines[:len(lines)-1]
	}
	return lines
}
