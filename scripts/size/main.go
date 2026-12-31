// Command size prints the lines of each size group and the characters of each
// injected text, beside the baseline. With -update, it writes the baseline.
package main

import (
	"flag"
	"fmt"
	"maps"
	"os"
	"slices"

	"github.com/pedropaccola/gomcp/scripts/devkit"
)

func main() {
	update := flag.Bool("update", false, "write the sizes of now as the baseline")
	flag.Parse()
	if err := run(*update); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// run prints each size beside its baseline. With update, it writes the
// baseline.
func run(update bool) error {
	root, err := devkit.Root()
	if err != nil {
		return err
	}
	now, err := devkit.NewSizes(root)
	if err != nil {
		return err
	}
	if update {
		return devkit.WriteBaseline(root, now)
	}
	base, err := devkit.ReadBaseline(root)
	if err != nil {
		return err
	}
	for _, name := range slices.Sorted(maps.Keys(now.Lines)) {
		fmt.Printf("%-12s %7d -> %7d lines\n", name, base.Lines[name], now.Lines[name])
	}
	for _, name := range slices.Sorted(maps.Keys(now.Context)) {
		fmt.Printf("%-12s %7d -> %7d characters\n", name, base.Context[name], now.Context[name])
	}
	return nil
}
