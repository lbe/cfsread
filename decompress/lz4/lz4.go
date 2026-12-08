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
	"encoding/binary"
	"fmt"
	"io"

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
// For an unallocated destination, a bounded frame size hint can reduce growth.
func (*Decompressor) Decompress(dst, src []byte) ([]byte, error) {
	r := lz4pkg.NewReader(bytes.NewReader(src))
	defer r.Reset(nil)

	dst = dst[:0]
	if size := frameSizeHint(src); cap(dst) == 0 && size != 0 {
		// The first read lets the LZ4 reader validate the frame header
		// before the advertised size is used for allocation.
		var first [1]byte
		n, err := r.Read(first[:])
		if err == io.EOF && n == 0 {
			return dst, nil
		}
		if err != nil && err != io.EOF {
			return nil, fmt.Errorf("lz4: %w", err)
		}
		dst = make([]byte, n, size+bytes.MinRead)
		copy(dst, first[:n])
	} else if want := len(src) * 4; cap(dst) < want {
		dst = make([]byte, 0, want)
	}
	buf := bytes.NewBuffer(dst)
	if _, err := buf.ReadFrom(r); err != nil {
		return nil, fmt.Errorf("lz4: %w", err)
	}
	return buf.Bytes(), nil
}

const maxFrameSizeHint = 8 << 20

func frameSizeHint(src []byte) int {
	// The content-size field follows the magic, FLG, and BD bytes.
	const headerSize = 15
	const versionAndSizeFlag = 0x48
	if len(src) < headerSize || src[4]&0xC8 != versionAndSizeFlag || !bytes.HasPrefix(src, frameMagic[:]) {
		return 0
	}
	size := binary.LittleEndian.Uint64(src[6:14])
	if size > maxFrameSizeHint {
		return 0
	}
	return int(size)
}
