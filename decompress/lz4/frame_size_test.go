package lz4

import (
	"bytes"
	"testing"

	lz4pkg "github.com/pierrec/lz4/v4"
)

func TestFrameSizeHint(t *testing.T) {
	for _, test := range []struct {
		size uint64
		want int
	}{
		{size: 0, want: 0},
		{size: 1024, want: 1024},
		{size: maxFrameSizeHint + 1, want: 0},
	} {
		var frame bytes.Buffer
		writer := lz4pkg.NewWriter(&frame)
		if err := writer.Apply(lz4pkg.SizeOption(test.size)); err != nil {
			t.Fatal(err)
		}
		if _, err := writer.Write([]byte("asset")); err != nil {
			t.Fatal(err)
		}
		if err := writer.Close(); err != nil {
			t.Fatal(err)
		}
		if got := frameSizeHint(frame.Bytes()); got != test.want {
			t.Errorf("frameSizeHint(declared size %d) = %d, want %d", test.size, got, test.want)
		}
	}
}
