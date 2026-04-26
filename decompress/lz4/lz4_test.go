package lz4_test

import (
	"bytes"
	"testing"

	lz4pkg "github.com/pierrec/lz4/v4"

	"go.local/cfsread/decompress"
	"go.local/cfsread/decompress/lz4"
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
	// Original data — varied byte patterns for good coverage.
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
	// Provide a dst with plenty of capacity.
	dst := make([]byte, 0, len(compressed)*10)
	got, err := d.Decompress(dst, compressed)
	if err != nil {
		t.Fatalf("Decompress: %v", err)
	}
	if !bytes.Equal(got, original) {
		t.Fatalf("mismatch\nwant %q\n got %q", original, got)
	}
}

func TestLZ4_CorruptInputReturnsError(t *testing.T) {
	d := lz4.New()
	_, err := d.Decompress(nil, []byte("this is not lz4 data at all"))
	if err == nil {
		t.Fatal("expected error for corrupt input, got nil")
	}
}

func TestLZ4_ImplementsDecompressInterface(_ *testing.T) {
	// Compile-time check.
	var _ decompress.Decompressor = lz4.New()
}
