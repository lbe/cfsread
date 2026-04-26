package decompress_test

import (
	"testing"

	"go.local/cfsread/decompress"
)

// fakeDecompressor is a test double.
type fakeDecompressor struct {
	name   string
	magics [][]byte
}

func (f *fakeDecompressor) Name() string                                    { return f.name }
func (f *fakeDecompressor) Magic() [][]byte                                 { return f.magics }
func (f *fakeDecompressor) Decompress(_ []byte, src []byte) ([]byte, error) { return src, nil }

func TestRegistry_MatchByMagic(t *testing.T) {
	r := decompress.NewRegistry()
	d := &fakeDecompressor{name: "zip", magics: [][]byte{{0x50, 0x4B}}}
	if err := r.Register(d); err != nil {
		t.Fatalf("register: %v", err)
	}
	got := r.Match([]byte{0x50, 0x4B, 0x03, 0x04})
	if got == nil {
		t.Fatal("expected match, got nil")
	}
	if got.Name() != "zip" {
		t.Fatalf("expected zip, got %s", got.Name())
	}
}

func TestRegistry_NoMatchReturnsNil(t *testing.T) {
	r := decompress.NewRegistry()
	d := &fakeDecompressor{name: "zip", magics: [][]byte{{0x50, 0x4B}}}
	if err := r.Register(d); err != nil {
		t.Fatalf("register: %v", err)
	}
	got := r.Match([]byte{0x00, 0x00, 0x00})
	if got != nil {
		t.Fatalf("expected nil, got %v", got)
	}
}

func TestRegistry_LongestMagicWins(t *testing.T) {
	r := decompress.NewRegistry()
	short := &fakeDecompressor{name: "short", magics: [][]byte{{0x50, 0x4B}}}
	long := &fakeDecompressor{name: "long", magics: [][]byte{{0x50, 0x4B, 0x03, 0x04}}}
	if err := r.Register(short); err != nil {
		t.Fatalf("register short: %v", err)
	}
	if err := r.Register(long); err != nil {
		t.Fatalf("register long: %v", err)
	}
	got := r.Match([]byte{0x50, 0x4B, 0x03, 0x04, 0xFF})
	if got == nil {
		t.Fatal("expected match, got nil")
	}
	if got.Name() != "long" {
		t.Fatalf("expected long match, got %s", got.Name())
	}
}

func TestRegistry_DuplicateMagicErrors(t *testing.T) {
	r := decompress.NewRegistry()
	d1 := &fakeDecompressor{name: "a", magics: [][]byte{{0x50, 0x4B}}}
	d2 := &fakeDecompressor{name: "b", magics: [][]byte{{0x50, 0x4B}}}
	if err := r.Register(d1); err != nil {
		t.Fatalf("register d1: %v", err)
	}
	err := r.Register(d2)
	if err == nil {
		t.Fatal("expected error for duplicate magic, got nil")
	}
}

func TestRegistry_ShortInputNoFalseMatch(t *testing.T) {
	r := decompress.NewRegistry()
	d := &fakeDecompressor{name: "zip", magics: [][]byte{{0x50, 0x4B, 0x03}}}
	if err := r.Register(d); err != nil {
		t.Fatalf("register: %v", err)
	}
	got := r.Match([]byte{0x50})
	if got != nil {
		t.Fatalf("expected nil for short input, got %v", got)
	}
}

func TestRegistry_MaxMagicLenTracksRegistrations(t *testing.T) {
	r := decompress.NewRegistry()
	if got := r.MaxMagicLen(); got != 0 {
		t.Fatalf("expected 0, got %d", got)
	}
	d1 := &fakeDecompressor{name: "a", magics: [][]byte{{0x01}}}
	if err := r.Register(d1); err != nil {
		t.Fatalf("register d1: %v", err)
	}
	if got := r.MaxMagicLen(); got != 1 {
		t.Fatalf("expected 1, got %d", got)
	}
	d2 := &fakeDecompressor{name: "b", magics: [][]byte{{0x01, 0x02, 0x03}}}
	if err := r.Register(d2); err != nil {
		t.Fatalf("register d2: %v", err)
	}
	if got := r.MaxMagicLen(); got != 3 {
		t.Fatalf("expected 3, got %d", got)
	}
}

func TestRegistry_MultipleMagicsPerDecompressor(t *testing.T) {
	r := decompress.NewRegistry()
	d := &fakeDecompressor{
		name:   "multi",
		magics: [][]byte{{0x50, 0x4B}, {0xFD, 0x37}},
	}
	if err := r.Register(d); err != nil {
		t.Fatalf("register: %v", err)
	}

	cases := []struct {
		input []byte
		want  string
	}{
		{[]byte{0x50, 0x4B, 0xAA}, "multi"},
		{[]byte{0xFD, 0x37, 0xBB}, "multi"},
	}
	for _, tc := range cases {
		got := r.Match(tc.input)
		if got == nil {
			t.Errorf("Match(%v): expected %s, got nil", tc.input, tc.want)
			continue
		}
		if got.Name() != tc.want {
			t.Errorf("Match(%v): expected %s, got %s", tc.input, tc.want, got.Name())
		}
	}

	// Duplicate across multi-magics should error
	d2 := &fakeDecompressor{name: "other", magics: [][]byte{{0xFD, 0x37}}}
	if err := r.Register(d2); err == nil {
		t.Fatal("expected error for conflicting magic across decompressors")
	}

}
