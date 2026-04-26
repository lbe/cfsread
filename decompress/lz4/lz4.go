// Package lz4 provides an LZ4 frame-format decompressor plugin.
package lz4

import (
	"bytes"
	"fmt"

	lz4pkg "github.com/pierrec/lz4/v4"
)

var frameMagic = []byte{0x04, 0x22, 0x4D, 0x18}

// Decompressor decompresses LZ4 frame-format data.
type Decompressor struct{}

// New returns a new LZ4 Decompressor.
func New() *Decompressor { return &Decompressor{} }

// Name returns the codec name.
func (*Decompressor) Name() string { return "lz4" }

// Magic returns the LZ4 frame magic byte sequences.
func (*Decompressor) Magic() [][]byte { return [][]byte{frameMagic} }

// Decompress decompresses src (LZ4 frame format) into dst.
// If dst has sufficient capacity it is reused; otherwise a new slice is allocated.
func (*Decompressor) Decompress(dst, src []byte) ([]byte, error) {
	const ratio = 4
	want := len(src) * ratio
	if cap(dst) < want {
		dst = make([]byte, 0, want)
	} else {
		dst = dst[:0]
	}
	r := lz4pkg.NewReader(bytes.NewReader(src))
	buf := bytes.NewBuffer(dst)
	if _, err := buf.ReadFrom(r); err != nil {
		return nil, fmt.Errorf("lz4: %w", err)
	}
	return buf.Bytes(), nil
}
