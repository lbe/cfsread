//nolint:gosec
package lz4_test

import (
	"bytes"
	"testing"

	lz4pkg "github.com/pierrec/lz4/v4"

	"github.com/lbe/cfsread/decompress"
	"github.com/lbe/cfsread/decompress/lz4"
)

func TestLZ4_Name(t *testing.T) {
	d := lz4.New()
	if got := d.Name(); got != "lz4" {
		t.Fatalf("expected %q, got %q", "lz4", got)
	}
}

func TestLZ4_Magic(t *testing.T) {
	d := lz4.New()
	want := [][]byte{{0x04, 0x22, 0x4D, 0x18}}
	got := d.Magic()
	if len(got) != len(want) {
		t.Fatalf("expected %d magics, got %d", len(want), len(got))
	}
	for i := range want {
		if !bytes.Equal(got[i], want[i]) {
			t.Errorf("magic[%d]: expected %x, got %x", i, want[i], got[i])
		}
	}
}

func TestLZ4_RoundTrip(t *testing.T) {
	// Original data with varied byte patterns.
	original := []byte("LZ4 round-trip test: the quick brown fox jumps over the lazy dog. 0123456789")

	// Compress externally using pierrec/lz4.
	var buf bytes.Buffer
	w := lz4pkg.NewWriter(&buf)
	if _, err := w.Write(original); err != nil {
		t.Fatalf("lz4 write: %v", err)
	}
	if err := w.Close(); err != nil {
		t.Fatalf("lz4 close: %v", err)
	}
	compressed := buf.Bytes()

	// Decompress with our plugin.
	d := lz4.New()
	got, err := d.Decompress(nil, compressed)
	if err != nil {
		t.Fatalf("Decompress: %v", err)
	}
	if !bytes.Equal(got, original) {
		t.Fatalf("round-trip mismatch\nwant %q\n got %q", original, got)
	}
}

func TestLZ4_DecompressReusesDstCapacityWhenSufficient(t *testing.T) {
	original := []byte("reuse check")
	var buf bytes.Buffer
	w := lz4pkg.NewWriter(&buf)
	if _, err := w.Write(original); err != nil {
		t.Fatalf("lz4 write: %v", err)
	}
	if err := w.Close(); err != nil {
		t.Fatalf("lz4 close: %v", err)
	}
	compressed := buf.Bytes()

	d := lz4.New()
	// Leave room for the bytes.Buffer reader's minimum read size.
	dst := make([]byte, len(original), len(original)+2*bytes.MinRead)
	got, err := d.Decompress(dst, compressed)
	if err != nil {
		t.Fatalf("Decompress: %v", err)
	}
	if !bytes.Equal(got, original) {
		t.Fatalf("mismatch\nwant %q\n got %q", original, got)
	}
	if &got[0] != &dst[0] {
		t.Error("Decompress replaced a destination with sufficient capacity")
	}
}

func TestLZ4_ConcatenatedFramesWithDifferentBlockSizes(t *testing.T) {
	first := bytes.Repeat([]byte("first frame"), 1000)
	second := bytes.Repeat([]byte("second frame"), 25000)
	var stream bytes.Buffer
	for _, frame := range []struct {
		payload   []byte
		blockSize lz4pkg.BlockSize
	}{
		{payload: first, blockSize: lz4pkg.Block64Kb},
		{payload: second, blockSize: lz4pkg.Block256Kb},
	} {
		writer := lz4pkg.NewWriter(&stream)
		if err := writer.Apply(lz4pkg.BlockSizeOption(frame.blockSize)); err != nil {
			t.Fatal(err)
		}
		if _, err := writer.Write(frame.payload); err != nil {
			t.Fatal(err)
		}
		if err := writer.Close(); err != nil {
			t.Fatal(err)
		}
	}
	got, err := lz4.New().Decompress(nil, stream.Bytes())
	if err != nil || !bytes.Equal(got, append(first, second...)) {
		t.Errorf("Decompress(concatenated frames) = %d bytes, %v, want %d original bytes", len(got), err, len(first)+len(second))
	}
}

func TestLZ4_CorruptInputReturnsError(t *testing.T) {
	d := lz4.New()
	_, err := d.Decompress(nil, []byte("this is not lz4 data at all"))
	if err == nil {
		t.Fatal("expected error for corrupt input, got nil")
	}
}

func TestLZ4_DecompressWithPreallocatedDstFewerAllocs(t *testing.T) {
	original := []byte("allocation check data for lz4 decompression")
	var buf bytes.Buffer
	w := lz4pkg.NewWriter(&buf)
	if _, err := w.Write(original); err != nil {
		t.Fatalf("lz4 write: %v", err)
	}
	if err := w.Close(); err != nil {
		t.Fatalf("lz4 close: %v", err)
	}
	compressed := buf.Bytes()

	d := lz4.New()

	allocsWithoutDst := testing.AllocsPerRun(10, func() {
		_, _ = d.Decompress(nil, compressed) // valid data by construction
	})

	dst := make([]byte, 0, len(compressed)*10)
	allocsWithDst := testing.AllocsPerRun(10, func() {
		_, _ = d.Decompress(dst, compressed) // valid data by construction
	})

	if allocsWithDst >= allocsWithoutDst {
		t.Errorf("expected fewer allocs with pre-allocated dst (%.0f) than without (%.0f)",
			allocsWithDst, allocsWithoutDst)
	}
}

func TestLZ4_ImplementsDecompressInterface(_ *testing.T) {
	// Compile-time check.
	var _ decompress.Decompressor = lz4.New()
}

func TestLZ4_MagicReturnsFreshCopy(t *testing.T) {
	d := lz4.New()
	m1 := d.Magic()
	m2 := d.Magic()

	// Must be different slice instances.
	if &m1[0] == &m2[0] {
		t.Fatal("Magic() returned the same outer slice; want a fresh copy")
	}

	// Mutate one and verify the other is unchanged.
	m1[0][0] = 0xFF
	if m2[0][0] == 0xFF {
		t.Fatal("mutation of one Magic() result affected a subsequent call")
	}

	// Fresh call should still return canonical magic.
	m3 := d.Magic()
	want := []byte{0x04, 0x22, 0x4D, 0x18}
	if !bytes.Equal(m3[0], want) {
		t.Errorf("after mutation, Magic() = %x, want %x", m3[0], want)
	}
}
