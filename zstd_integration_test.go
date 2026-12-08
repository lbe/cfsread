package cfsread_test

import (
	"bytes"
	"os"
	"testing"
	"testing/fstest"

	"github.com/lbe/cfsread"
	"github.com/lbe/cfsread/decompress"
	"github.com/lbe/cfsread/decompress/lz4"
	"github.com/lbe/cfsread/decompress/zstd"
)

func TestReaderOptInZstd(t *testing.T) {
	frame, err := os.ReadFile("decompress/zstd/testdata/reference.zst")
	if err != nil {
		t.Fatal(err)
	}
	plain := []byte("plain text")
	source := cfsread.Source{ID: "mixed", FS: fstest.MapFS{
		"plain": {Data: plain},
		"lz4":   {Data: compressLZ4(t, plain)},
		"zstd":  {Data: frame},
	}}
	got, err := cfsread.New(cfsread.Options{}).Read(t.Context(), source, "zstd")
	if err != nil || !bytes.Equal(got, frame) {
		t.Errorf("Read(zstd without registration) = %x, %v, want original frame %x", got, err, frame)
	}

	dec, err := zstd.New(zstd.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(dec.Close)
	reg := decompress.NewRegistry()
	if err := reg.Register(lz4.New()); err != nil {
		t.Fatal(err)
	}
	if err := reg.Register(dec); err != nil {
		t.Fatal(err)
	}
	metrics := &mockMetrics{}
	reader := cfsread.New(cfsread.Options{Registry: reg, Metrics: metrics})
	zstdPlain := []byte("cfsread Zstandard interoperability fixture\n")
	for _, tc := range []struct {
		name string
		want []byte
	}{
		{name: "plain", want: plain},
		{name: "lz4", want: plain},
		{name: "zstd", want: zstdPlain},
		{name: "zstd", want: zstdPlain},
	} {
		got, err := reader.Read(t.Context(), source, tc.name)
		if err != nil || !bytes.Equal(got, tc.want) {
			t.Errorf("Read(%q) = %q, %v, want %q and nil", tc.name, got, err, tc.want)
		}
	}
	if len(metrics.decompress) != 2 || metrics.decompress[1].name != "zstd" || metrics.hits != 1 {
		t.Errorf("mixed reads recorded %+v and %d hits, want one decode per codec and one hit", metrics.decompress, metrics.hits)
	}
}
