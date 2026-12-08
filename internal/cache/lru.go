// Package cache provides an in-memory LRU bounded by total byte size,
// item count, and entry age. Age eviction is passive: expired entries are
// removed on access (Get) and during bounded incremental sweeps on Put.
// No background goroutines are used.
//
// This package is internal to cfsread and not intended for direct use
// outside the module.
package cache

import (
	"container/list"
	"sync"
	"time"
)

// EvictionReason indicates why an entry was removed from the cache.
type EvictionReason int

const (
	// EvictionSize indicates an entry was removed to stay under MaxBytes.
	EvictionSize EvictionReason = iota
	// EvictionCount indicates an entry was removed to stay under MaxItems.
	EvictionCount
	// EvictionIdle indicates an entry exceeded MaxAge.
	EvictionIdle
	// EvictionManual indicates an entry was explicitly invalidated.
	EvictionManual
)

// Key identifies a cached entry by filesystem name and path.
type Key struct {
	// FSName is the Source.ID that namespaces the entry.
	FSName string
	// Path is the file path within that source.
	Path string
}

// Config controls the behaviour of the LRU cache. Zero-value fields
// mean that dimension is unlimited.
type Config struct {
	// MaxBytes is the maximum total decompressed bytes across all entries.
	// When exceeded, the least-recently-used entry is evicted.
	MaxBytes int64
	// MaxItems caps the number of cached entries.
	MaxItems int
	// MaxAge is the maximum idle duration before an entry becomes eligible
	// for eviction. Expired entries are reclaimed lazily during Get and Put.
	MaxAge time.Duration
	// Now returns the current time. nil defaults to time.Now. Override in
	// tests for deterministic time advancement with synctest.
	Now func() time.Time
	// OnEvict is called (under the LRU mutex) whenever an entry is removed
	// for any reason except overwrite. nil means no callback.
	OnEvict func(reason EvictionReason)
}

type entry struct {
	key        Key
	value      []byte
	size       int64
	lastAccess time.Time
}

// LRU is an in-memory least-recently-used cache bounded by byte size,
// item count, and idle entry age.
type LRU struct {
	mu      sync.Mutex
	cfg     Config
	now     func() time.Time
	ll      *list.List
	items   map[Key]*list.Element
	bytes   int64
	sweepIx *list.Element
}

// New creates a new LRU cache using the supplied configuration.
// The internal map is preallocated with capacity matching MaxItems
// (or 64 if unlimited).
func New(cfg Config) *LRU {
	capHint := cfg.MaxItems
	if capHint <= 0 {
		capHint = 64
	}
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	return &LRU{
		cfg:   cfg,
		now:   now,
		ll:    list.New(),
		items: make(map[Key]*list.Element, capHint),
	}
}

// Get retrieves the value for key. Returns the cached byte slice and true
// on hit, or nil, false on miss. A cache hit does not allocate. The
// returned slice is shared with the cache and must not be mutated.
// If the entry has exceeded MaxAge, it is evicted and a miss is returned.
func (c *LRU) Get(key Key) ([]byte, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	elem, ok := c.items[key]
	if !ok {
		return nil, false
	}

	e := elem.Value.(*entry)

	// Check expiration
	if c.cfg.MaxAge > 0 && c.now().Sub(e.lastAccess) > c.cfg.MaxAge {
		c.removeElement(elem, EvictionIdle)
		return nil, false
	}

	e.lastAccess = c.now()
	c.ll.MoveToFront(elem)
	return e.value, true
}

// Put inserts or replaces a value in the cache, then evicts as needed.
// If the key already exists, the old entry is silently replaced without
// triggering OnEvict. After insertion, the cache evicts in this order:
//  1. Lazy sweep of expired entries (if MaxAge is set)
//  2. Count-based eviction of the least-recently-used tail
//  3. Byte-size-based eviction of the least-recently-used tail
func (c *LRU) Put(key Key, value []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()

	now := c.now()
	size := int64(len(value))

	// Upsert: if key exists, remove old entry (no OnEvict on overwrite)
	if elem, ok := c.items[key]; ok {
		old := elem.Value.(*entry)
		c.bytes -= old.size
		c.ll.Remove(elem)
		delete(c.items, key)
	}

	// Insert new entry at front
	e := &entry{
		key:        key,
		value:      value,
		size:       size,
		lastAccess: now,
	}
	elem := c.ll.PushFront(e)
	c.items[key] = elem
	c.bytes += size

	// Lazy sweep: advance sweep cursor and drop expired entries.
	c.lazySweep()

	// Evict by count
	for c.cfg.MaxItems > 0 && c.ll.Len() > c.cfg.MaxItems {
		c.evictTail(EvictionCount)
	}

	// Evict by byte size
	for c.cfg.MaxBytes > 0 && c.bytes > c.cfg.MaxBytes {
		c.evictTail(EvictionSize)
	}
}

func (c *LRU) lazySweep() {
	if c.cfg.MaxAge <= 0 {
		return
	}
	now := c.now()

	// Sweep at most min(8, len/16+1) elements from the tail end of the list.
	steps := c.ll.Len()/16 + 1
	if steps > 8 {
		steps = 8
	}

	for i := 0; i < steps; i++ {
		if c.sweepIx == nil {
			c.sweepIx = c.ll.Back()
		}

		// Validate that sweepIx is still in the list.
		if c.sweepIx == nil {
			return
		}

		// Use the items map as authority: if sweepIx was removed, its key
		// was deleted from the map, so elementInList returns false and we
		// re-anchor to the list tail.
		if !c.elementInList(c.sweepIx) {
			c.sweepIx = c.ll.Back()
			if c.sweepIx == nil {
				return
			}
		}

		cur := c.sweepIx
		ent := cur.Value.(*entry)

		// Advance cursor before potential removal
		c.sweepIx = cur.Prev()

		if now.Sub(ent.lastAccess) > c.cfg.MaxAge {
			c.removeElement(cur, EvictionIdle)
		}
	}
}

// elementInList checks whether e is still an element of c.ll.
//
// After removal, a list.Element has both Prev() and Next() as nil.
// Rather than walking the list, we use the items map as the authority:
// a removed element's key is deleted from the map, so if the key still
// maps to this element, it is still valid.
func (c *LRU) elementInList(e *list.Element) bool {
	if e == nil {
		return false
	}
	ent := e.Value.(*entry)
	return c.items[ent.key] == e
}

func (c *LRU) evictTail(reason EvictionReason) {
	tail := c.ll.Back()
	if tail == nil {
		return
	}
	c.removeElement(tail, reason)
}

func (c *LRU) removeElement(elem *list.Element, reason EvictionReason) {
	ent := elem.Value.(*entry)

	// Invalidate sweep cursor if it points to the removed element
	if c.sweepIx == elem {
		c.sweepIx = elem.Prev()
	}

	c.ll.Remove(elem)
	delete(c.items, ent.key)
	c.bytes -= ent.size

	if c.cfg.OnEvict != nil {
		c.cfg.OnEvict(reason)
	}
}

// Invalidate removes a single entry by key. Fires OnEvict(EvictionManual)
// if the entry exists. Does nothing if the key is not present.
func (c *LRU) Invalidate(key Key) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if elem, ok := c.items[key]; ok {
		c.removeElement(elem, EvictionManual)
	}
}

// InvalidatePrefix removes all entries whose Key.FSName matches fsName.
// Fires OnEvict(EvictionManual) for each removed entry.
func (c *LRU) InvalidatePrefix(fsName string) {
	c.mu.Lock()
	defer c.mu.Unlock()

	// Walk the list and collect matching elements
	var toRemove []*list.Element
	for e := c.ll.Front(); e != nil; e = e.Next() {
		ent := e.Value.(*entry)
		if ent.key.FSName == fsName {
			toRemove = append(toRemove, e)
		}
	}
	for _, elem := range toRemove {
		c.removeElement(elem, EvictionManual)
	}
}

// Len returns the number of entries in the cache.
func (c *LRU) Len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.ll.Len()
}

// Bytes returns the total byte size of all cached values.
func (c *LRU) Bytes() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.bytes
}
