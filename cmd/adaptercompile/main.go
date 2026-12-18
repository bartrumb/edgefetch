// Command adaptercompile checks the repository's site adapters and search providers and writes the files generated from
// them. hub/scripts/compile-adapters.mjs (`npm run adapter:compile`, `npm run adapter:check`) runs it with the parsed
// YAML on standard input, from the root of this module. Releases do not contain it.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"

	"github.com/bartrumb/edgefetch/v2/internal/adaptercompile"
)

func main() {
	root := flag.String("root", ".", "repository root")
	check := flag.Bool("check", false, "report generated files that are out of date instead of writing them")
	host := flag.String("host", "", "print what the domain rules make of this host, and do nothing else")
	flag.Parse()
	if *host != "" {
		_ = json.NewEncoder(os.Stdout).Encode(adaptercompile.DescribeHost(*host))
		return
	}
	if err := run(*root, *check); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(root string, check bool) error {
	var in adaptercompile.Input
	if err := json.NewDecoder(os.Stdin).Decode(&in); err != nil {
		return fmt.Errorf("reading the parsed manifests: %w", err)
	}
	outputs, err := adaptercompile.Compile(root, ".", in)
	if err != nil || in.ValidateOnly {
		return err
	}
	counts := fmt.Sprintf("%d adapters and %d search providers", len(in.Adapters), len(in.Providers))
	if check {
		if err := adaptercompile.Check(root, outputs); err != nil {
			return err
		}
		fmt.Printf("✔ Verified %s: the generated files are current.\n", counts)
		return nil
	}
	if err := adaptercompile.Write(root, outputs); err != nil {
		return err
	}
	fmt.Printf("✔ Compiled %s.\n", counts)
	return nil
}
