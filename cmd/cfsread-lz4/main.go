// The cfsread-lz4 command compresses files in-place using LZ4 frames.
//
// Deprecated: Use cfsread-compress -codec=lz4 for new projects.
package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/lbe/cfsread/internal/assetcompress"
)

const deprecationNotice = "Deprecated: use cfsread-compress -codec=lz4."

func main() {
	defaultUsage := flag.Usage
	flag.Usage = func() {
		defaultUsage()
		fmt.Fprintln(os.Stderr, deprecationNotice)
	}
	flag.Parse()
	if flag.NArg() != 1 {
		fmt.Fprintf(os.Stderr, "usage: cfsread-lz4 <directory>\n")
		fmt.Fprintf(os.Stderr, "  Recursively compresses files in <directory> using LZ4 frame format.\n")
		fmt.Fprintf(os.Stderr, "  Files already compressed in a known format are skipped.\n")
		fmt.Fprintln(os.Stderr, "  File names are not changed.")
		fmt.Fprintln(os.Stderr, deprecationNotice)
		os.Exit(1)
	}

	dir := flag.Arg(0)
	if err := assetcompress.Run(dir, assetcompress.Options{Encode: assetcompress.EncodeLZ4, Output: os.Stdout}); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}
