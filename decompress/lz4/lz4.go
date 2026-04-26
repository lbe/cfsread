// Package lz4 provides an LZ4 frame-format decompressor plugin for the
// decompress registry. Register it with decompress.Registry to enable
// automatic LZ4 decompression in a cfsread.Reader:
//
//	reg := decompress.NewRegistry()
//	reg.Register(lz4.New())
//	r := cfsread.New(cfsread.Options{Registry: reg})
package lz4

import (
	"bytes"
	"fmt"

	lz4pkg "github.com/pierrec/lz4/v4"
)

// frameMagic is the LZ4 frame-format magic number. Kept unexported to
// prevent external mutation. Magic() returns a fresh copy each call.
var frameMagic = [4]byte{0x04, 0x22, 0x4D, 0x18}

// Decompressor decompresses LZ4 frame-format data. It implements the
// decompress.Decompressor interface and is safe for concurrent use.
type Decompressor struct{}

// New returns a new LZ4 Decompressor.
func New() *Decompressor { return &Decompressor{} }

// Name returns the codec name.
func (*Decompressor) Name() string { return "lz4" }

// Magic returns the LZ4 frame magic byte sequences. Each call returns a
// fresh copy so the caller cannot mutate the plugin's internal state.
func (*Decompressor) Magic() [][]byte {
	m := make([]byte, len(frameMagic))
	copy(m, frameMagic[:])
	return [][]byte{m}
}

// Decompress decompresses src (LZ4 frame format) into dst.
// If dst has sufficient capacity it is reused; otherwise a new slice is allocated.
// The initial expansion ratio is 4× the compressed size.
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
