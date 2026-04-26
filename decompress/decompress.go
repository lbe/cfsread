// Package decompress defines a pluggable decompression interface and a
// registry that dispatches on leading magic bytes.
package decompress

import (
	"bytes"
	"fmt"
	"sort"
	"sync"
)

// Decompressor decompresses bytes produced by a specific codec.
// Implementations must be safe for concurrent use.
type Decompressor interface {
	// Name returns the codec name for logging and error messages.
	Name() string
	// Magic returns the byte sequences that identify this codec.
	// Each inner slice is a distinct magic prefix. At least one is required.
	Magic() [][]byte
	// Decompress decompresses src into dst. If dst has sufficient capacity,
	// it is reused; otherwise a new slice is allocated.
	Decompress(dst, src []byte) ([]byte, error)
}

// magicEntry pairs a magic prefix with its owning Decompressor.
type magicEntry struct {
	prefix []byte
	dec    Decompressor
}

// Registry dispatches Decompressors by leading-byte (magic) match.
// Entries are stored sorted by descending magic length so the first
// prefix match is also the longest.
type Registry struct {
	mu       sync.RWMutex
	entries  []magicEntry
	maxMagic int
}

// NewRegistry returns an empty registry.
func NewRegistry() *Registry {
	return &Registry{entries: make([]magicEntry, 0, 8)}
}

// Register adds d to the registry. Returns an error if any of d's magic
// sequences conflict with an already-registered decompressor.
// Entries are re-sorted by descending magic length after insertion.
func (r *Registry) Register(d Decompressor) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	for _, m := range d.Magic() {
		for _, e := range r.entries {
			if bytes.Equal(e.prefix, m) {
				return fmt.Errorf("decompress: magic %x already registered by %q",
					m, e.dec.Name())
			}
		}
		r.entries = append(r.entries, magicEntry{prefix: m, dec: d})
		if len(m) > r.maxMagic {
			r.maxMagic = len(m)
		}
	}

	sort.Slice(r.entries, func(i, j int) bool {
		return len(r.entries[i].prefix) > len(r.entries[j].prefix)
	})

	return nil
}

// Match returns the Decompressor whose magic prefix matches head, or nil.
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
func (r *Registry) MaxMagicLen() int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.maxMagic
}
