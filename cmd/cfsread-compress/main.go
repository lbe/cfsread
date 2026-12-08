// The cfsread-compress command compresses assets in-place for cfsread.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	zstdpkg "github.com/klauspost/compress/zstd"
	lz4pkg "github.com/pierrec/lz4/v4"

	"github.com/lbe/cfsread/decompress/zstd"
	"github.com/lbe/cfsread/internal/assetcompress"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("cfsread-compress", flag.ContinueOnError)
	flags.SetOutput(stderr)
	codec := flags.String("codec", "lz4", "compression codec (lz4 or zstd)")
	level := flags.String("level", "default", "LZ4: default, 3, 6, or 9. Zstd: fastest, default, better, or best")
	flags.Usage = func() {
		_, _ = fmt.Fprintln(stderr, "usage: cfsread-compress [-codec=lz4|zstd] [-level=level] <directory>")
		flags.PrintDefaults()
	}
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if flags.NArg() != 1 {
		flags.Usage()
		return 2
	}

	opts := assetcompress.Options{Output: stdout}
	switch *codec {
	case "lz4":
		levels := map[string]lz4pkg.CompressionLevel{
			"default": lz4pkg.Fast,
			"3":       lz4pkg.Level3,
			"6":       lz4pkg.Level6,
			"9":       lz4pkg.Level9,
		}
		compression, ok := levels[*level]
		if !ok {
			_, _ = fmt.Fprintf(stderr, "error: invalid LZ4 level %q, want default, 3, 6, or 9\n", *level)
			return 2
		}
		levelOption := lz4pkg.CompressionLevelOption(compression)
		opts.Encode = func(data []byte) ([]byte, error) {
			return assetcompress.EncodeLZ4WithOptions(data, levelOption, lz4pkg.SizeOption(uint64(len(data))))
		}
	case "zstd":
		levels := map[string]zstdpkg.EncoderLevel{
			"fastest": zstdpkg.SpeedFastest,
			"default": zstdpkg.SpeedDefault,
			"better":  zstdpkg.SpeedBetterCompression,
			"best":    zstdpkg.SpeedBestCompression,
		}
		compression, ok := levels[*level]
		if !ok {
			_, _ = fmt.Fprintf(stderr, "error: invalid Zstd level %q, want fastest, default, better, or best\n", *level)
			return 2
		}
		encoder, err := zstdpkg.NewWriter(nil, zstdpkg.WithEncoderConcurrency(1), zstdpkg.WithEncoderLevel(compression))
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "error: initialize zstd encoder: %v\n", err)
			return 1
		}
		opts.Encode = func(data []byte) ([]byte, error) {
			return encoder.EncodeAll(data, nil), nil
		}
		opts.MaxInputBytes = zstd.DefaultMaxDecodedBytes
	default:
		_, _ = fmt.Fprintf(stderr, "error: unknown codec %q, want lz4 or zstd\n", *codec)
		return 2
	}
	if err := assetcompress.Run(flags.Arg(0), opts); err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	return 0
}
