// Command typecompat performs offline type-compatibility checks for the
// synthetic in-house message type language. It only manipulates abstract byte
// symbols; it never emits a real serialized payload.
//
// Usage:
//
//	typecompat [-max N] [-old old.txt -new new.txt]
//
// With no files it runs a built-in demonstration of the migration gap where
// skipping an unknown field shifts the valid received range.
package main

import (
	"flag"
	"fmt"
	"os"
	"strings"

	fixture "example.invalid/localfixture"
)

func main() {
	maxLen := flag.Int("max", 8, "maximum symbol sequence length to enumerate")
	oldPath := flag.String("old", "", "path to the old schema text")
	newPath := flag.String("new", "", "path to the new schema text")
	flag.Parse()

	if *oldPath != "" || *newPath != "" {
		if err := runFiles(*oldPath, *newPath, *maxLen); err != nil {
			fatal(err)
		}
		return
	}
	runDemo(*maxLen)
}

func runFiles(oldPath, newPath string, maxLen int) error {
	if oldPath == "" || newPath == "" {
		return fmt.Errorf("both -old and -new are required together")
	}
	oldRaw, err := os.ReadFile(oldPath)
	if err != nil {
		return err
	}
	newRaw, err := os.ReadFile(newPath)
	if err != nil {
		return err
	}
	old, err := fixture.ParseSchema(string(oldRaw))
	if err != nil {
		return fmt.Errorf("old schema: %w", err)
	}
	new, err := fixture.ParseSchema(string(newRaw))
	if err != nil {
		return fmt.Errorf("new schema: %w", err)
	}
	rep, err := fixture.Compare(old, new, maxLen)
	if err != nil {
		return err
	}
	printReport(rep)
	return nil
}

const demoOld = `
schema demo root M
message M {
    1 a i32
    2 legacy i32
}
`

const demoNew = `
schema demo root M
message M {
    1 a i32
    2 legacy i32 opt
}
`

func runDemo(maxLen int) {
	fmt.Println("typecompat offline check — symbols only, no wire payloads")
	old, err := fixture.ParseSchema(demoOld)
	if err != nil {
		fatal(err)
	}
	new, err := fixture.ParseSchema(demoNew)
	if err != nil {
		fatal(err)
	}
	rep, err := fixture.Compare(old, new, maxLen)
	if err != nil {
		fatal(err)
	}
	printReport(rep)

	// Demonstrate the truncation rule directly.
	seq := []fixture.Token{
		{Kind: fixture.TTag, Val: 9}, {Kind: fixture.TLen, Val: 3},
		{Kind: fixture.TTag, Val: 1}, {Kind: fixture.TLen, Val: 1},
		{Kind: fixture.TVal, Val: 0},
		{Kind: fixture.TEnd, Val: 0},
	}
	fmt.Println()
	fmt.Println("truncation probe:", fixture.RenderTokens(seq))
	fmt.Println("  path reached:", fixture.WitnessPath(old, seq))
	fmt.Println("  verdict:", fixture.RejectReason(old, seq))
}

func printReport(rep *fixture.ComparisonReport) {
	fmt.Printf("old accepted sequences: %d\n", rep.OldAccepted)
	fmt.Printf("new accepted sequences: %d\n", rep.NewAccepted)
	fmt.Printf("accepted sets equal:    %v\n", rep.Equal)
	if rep.Equal {
		return
	}
	fmt.Println("shortest semantic differences:")
	limit := 5
	if len(rep.Differences) < limit {
		limit = len(rep.Differences)
	}
	for i := 0; i < limit; i++ {
		d := rep.Differences[i]
		fmt.Printf("  [%d] %s len=%d path=%s\n", i+1, d.Kind, d.Length, d.Path)
		fmt.Printf("      witness: %s\n", fixture.RenderTokens(d.Witness))
		fmt.Printf("      %s\n", strings.ReplaceAll(d.Reject, "rejected: ", "rejecting side: "))
	}
	if len(rep.Differences) > 5 {
		fmt.Printf("  ... and %d more\n", len(rep.Differences)-5)
	}
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "typecompat:", err)
	os.Exit(1)
}
