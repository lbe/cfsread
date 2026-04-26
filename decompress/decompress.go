// Package decompress defines a pluggable decompression interface and a
// registry that dispatches on leading magic bytes.
package decompress

import (
	"bytes"
	"errors"
	"fmt"
	"sort"
	"sync"
)

// Sentinel errors returned by Register.
var (
	// ErrNilDecompressor is returned when a nil Decompressor is registered.
	ErrNilDecompressor = errors.New("decompress: nil decompressor")
	// ErrNoMagic is returned when a Decompressor provides zero magic sequences.
	ErrNoMagic = errors.New("decompress: no magic sequences")
	// ErrEmptyMagic is returned when a Decompressor provides an empty byte
	// slice as one of its magic entries.
	ErrEmptyMagic = errors.New("decompress: empty magic entry")
	// ErrDuplicateMagic is returned when a magic sequence is already
	// registered by another Decompressor.
	ErrDuplicateMagic = errors.New("decompress: duplicate magic")
)

// Decompressor decompresses bytes produced by a specific codec.
// Implementations must be safe for concurrent use.
//
// To create a plugin, implement this interface and register it with a
// Registry:
//
//	reg := decompress.NewRegistry()
//	if err := reg.Register(myCodec{}); err != nil {
//		// handle duplicate magic conflict
//	}
//
// The Reader will automatically invoke Match on file contents and call
// Decompress when a magic prefix is detected.
type Decompressor interface {
	// Name returns the codec name for logging and error messages.
	Name() string
	// Magic returns the byte sequences that identify this codec.
	// Each inner slice is a distinct magic prefix. At least one is required.
	// Multiple magics allow one decompressor to handle related formats
	// (e.g. different versions of the same container).
	Magic() [][]byte
	// Decompress decompresses src into dst. If dst has sufficient capacity,
	// it is reused; otherwise a new slice is allocated. The caller must not
	// mutate the returned slice.
	Decompress(dst, src []byte) ([]byte, error)
}

// magicEntry pairs a magic prefix with its owning Decompressor.
type magicEntry struct {
	prefix []byte
	dec    Decompressor
}

// Registry dispatches Decompressors by leading-byte (magic) match.
// Entries are stored sorted by descending magic length so the first
// prefix match is also the longest. Registry is safe for concurrent use;
// Register acquires a write lock and Match acquires a read lock.
type Registry struct {
	mu       sync.RWMutex
	entries  []magicEntry
	maxMagic int
}

// NewRegistry returns an empty registry.
func NewRegistry() *Registry {
	return &Registry{entries: make([]magicEntry, 0, 8)}
}

// Register adds d to the registry. Returns an error if d is nil, provides
// zero magic sequences, includes an empty magic entry, or conflicts with an
// already-registered decompressor. Entries are re-sorted by descending magic
// length after insertion.
func (r *Registry) Register(d Decompressor) error {
	if d == nil {
		return ErrNilDecompressor
	}

	magics := d.Magic()
	if len(magics) == 0 {
		return ErrNoMagic
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	for _, m := range magics {
		if len(m) == 0 {
			return ErrEmptyMagic
		}
		for _, e := range r.entries {
			if bytes.Equal(e.prefix, m) {
				return fmt.Errorf("%w: %x already registered by %q",
					ErrDuplicateMagic, m, e.dec.Name())
			}
		}
		// Defensive copy to guarantee immutability of stored prefixes.
		cloned := make([]byte, len(m))
		copy(cloned, m)
		r.entries = append(r.entries, magicEntry{prefix: cloned, dec: d})
		if len(cloned) > r.maxMagic {
			r.maxMagic = len(cloned)
		}
	}

	sort.Slice(r.entries, func(i, j int) bool {
		return len(r.entries[i].prefix) > len(r.entries[j].prefix)
	})

	return nil
}

// Match returns the Decompressor whose magic prefix matches head, or nil.
// When multiple decompressors share a common prefix, the longest match wins.
func (r *Registry) Match(head []byte) Decompressor {
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, e := range r.entries {
		if bytes.HasPrefix(head, e.prefix) {
			return e.dec
		}
	}
	return nil
}

// MaxMagicLen returns the length of the longest registered magic sequence.
// Callers can use this to size a head buffer: only the first MaxMagicLen bytes
// of a file need to be inspected for magic matching.
func (r *Registry) MaxMagicLen() int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.maxMagic
}
