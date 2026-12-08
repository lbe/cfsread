package cache_test

import (
	"fmt"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/lbe/cfsread/internal/cache"
)

func TestLRU_GetPutRoundTrip(t *testing.T) {
	c := cache.New(cache.Config{MaxItems: 10, MaxBytes: 1024})
	key := cache.Key{FSName: "fs1", Path: "/a"}
	val := []byte("hello")

	c.Put(key, val)

	got, ok := c.Get(key)
	if !ok {
		t.Fatal("expected cache hit")
	}
	if string(got) != "hello" {
		t.Fatalf("expected %q, got %q", "hello", got)
	}
}

func TestLRU_EvictsLeastRecentlyUsedByCount(t *testing.T) {
	c := cache.New(cache.Config{MaxItems: 3, MaxBytes: 1 << 30})

	c.Put(cache.Key{FSName: "fs", Path: "/a"}, []byte("a"))
	c.Put(cache.Key{FSName: "fs", Path: "/b"}, []byte("b"))
	c.Put(cache.Key{FSName: "fs", Path: "/c"}, []byte("c"))

	// Access /a so it is most-recently-used.
	if _, ok := c.Get(cache.Key{FSName: "fs", Path: "/a"}); !ok {
		t.Fatal("Get /a: expected hit")
	}

	// Inserting 4th item should evict /b (least recently used after /a access)
	c.Put(cache.Key{FSName: "fs", Path: "/d"}, []byte("d"))

	if _, ok := c.Get(cache.Key{FSName: "fs", Path: "/b"}); ok {
		t.Fatal("expected /b to be evicted")
	}
	for _, k := range []cache.Key{
		{FSName: "fs", Path: "/a"},
		{FSName: "fs", Path: "/c"},
		{FSName: "fs", Path: "/d"},
	} {
		if _, ok := c.Get(k); !ok {
			t.Errorf("expected %s to be present", k.Path)
		}
	}
	if c.Len() != 3 {
		t.Fatalf("expected len 3, got %d", c.Len())
	}
}

func TestLRU_EvictsBySizeBytes(t *testing.T) {
	c := cache.New(cache.Config{MaxItems: 100, MaxBytes: 10})

	c.Put(cache.Key{FSName: "fs", Path: "/a"}, []byte("12345")) // 5 bytes
	c.Put(cache.Key{FSName: "fs", Path: "/b"}, []byte("67890")) // 5 bytes = 10 total
	c.Put(cache.Key{FSName: "fs", Path: "/c"}, []byte("abcde")) // 5 bytes, which must evict /a

	// /a should have been evicted (tail after inserting /c)
	if _, ok := c.Get(cache.Key{FSName: "fs", Path: "/a"}); ok {
		t.Fatal("expected /a to be evicted by byte size")
	}
	if c.Bytes() > 10 {
		t.Fatalf("expected bytes <= 10, got %d", c.Bytes())
	}
}

func TestLRU_UpdateExistingKeyAdjustsBytes(t *testing.T) {
	c := cache.New(cache.Config{MaxItems: 10, MaxBytes: 100})
	key := cache.Key{FSName: "fs", Path: "/x"}

	c.Put(key, []byte("short")) // 5 bytes
	if got := c.Bytes(); got != 5 {
		t.Fatalf("expected 5 bytes, got %d", got)
	}

	c.Put(key, []byte("a longer value here")) // 19 bytes
	if got := c.Bytes(); got != 19 {
		t.Fatalf("expected 19 bytes after update, got %d", got)
	}
	if c.Len() != 1 {
		t.Fatalf("expected len 1 after update, got %d", c.Len())
	}
}

func TestLRU_InvalidateRemovesEntry(t *testing.T) {
	c := cache.New(cache.Config{MaxItems: 10, MaxBytes: 1024})
	key := cache.Key{FSName: "fs", Path: "/y"}

	c.Put(key, []byte("data"))
	c.Invalidate(key)

	if _, ok := c.Get(key); ok {
		t.Fatal("expected miss after invalidate")
	}
	if c.Len() != 0 {
		t.Fatalf("expected len 0, got %d", c.Len())
	}
	if c.Bytes() != 0 {
		t.Fatalf("expected 0 bytes, got %d", c.Bytes())
	}
}

func TestLRU_InvalidatePrefixRemovesAllEntriesForFSName(t *testing.T) {
	c := cache.New(cache.Config{MaxItems: 100, MaxBytes: 1 << 30})

	c.Put(cache.Key{FSName: "alpha", Path: "/1"}, []byte("a1"))
	c.Put(cache.Key{FSName: "alpha", Path: "/2"}, []byte("a2"))
	c.Put(cache.Key{FSName: "beta", Path: "/1"}, []byte("b1"))

	c.InvalidatePrefix("alpha")

	if _, ok := c.Get(cache.Key{FSName: "alpha", Path: "/1"}); ok {
		t.Fatal("expected alpha/1 to be removed")
	}
	if _, ok := c.Get(cache.Key{FSName: "alpha", Path: "/2"}); ok {
		t.Fatal("expected alpha/2 to be removed")
	}
	if _, ok := c.Get(cache.Key{FSName: "beta", Path: "/1"}); !ok {
		t.Fatal("expected beta/1 to remain")
	}
	if c.Len() != 1 {
		t.Fatalf("expected len 1, got %d", c.Len())
	}
}

func TestLRU_PassiveAgeEvictionOnGet(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := cache.New(cache.Config{MaxAge: time.Minute})

		c.Put(cache.Key{FSName: "fs", Path: "k"}, []byte("v"))

		// Advance time past MaxAge.
		time.Sleep(2 * time.Minute)

		// Get should detect the expired entry, remove it, and return a miss.
		if _, ok := c.Get(cache.Key{FSName: "fs", Path: "k"}); ok {
			t.Fatal("expected expiry on Get")
		}
	})
}

func TestLRU_LazySweepOnPutReclaimsBytes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		now := time.Now

		c := cache.New(cache.Config{
			MaxItems: 100,
			MaxBytes: 1 << 30,
			MaxAge:   time.Minute,
			Now:      now,
		})

		c.Put(cache.Key{FSName: "fs", Path: "/old"}, []byte("expired"))
		c.Put(cache.Key{FSName: "fs", Path: "/filler"}, []byte("pad"))

		// Advance time past MaxAge
		time.Sleep(2 * time.Minute)

		// Put triggers the lazy sweep, which should reclaim expired entries.
		c.Put(cache.Key{FSName: "fs", Path: "/new"}, []byte("fresh"))

		if _, ok := c.Get(cache.Key{FSName: "fs", Path: "/old"}); ok {
			t.Fatal("expected /old to be reclaimed by lazy sweep")
		}
		if _, ok := c.Get(cache.Key{FSName: "fs", Path: "/filler"}); ok {
			t.Fatal("expected /filler to be reclaimed by lazy sweep")
		}
		if _, ok := c.Get(cache.Key{FSName: "fs", Path: "/new"}); !ok {
			t.Fatal("expected /new to be present")
		}
	})
}

func TestLRU_ConcurrentGetPutRace(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := cache.New(cache.Config{
			MaxItems: 100,
			MaxBytes: 1 << 30,
		})

		var started atomic.Int32
		const n = 20

		for i := range n {
			started.Add(1)
			go func(i int) {
				defer started.Add(-1)
				key := cache.Key{FSName: "fs", Path: fmt.Sprintf("/%d", i)}
				c.Put(key, []byte(key.Path))
				c.Get(key)
			}(i)
		}

		// synctest.Wait() blocks until all goroutines in the bubble are idle.
		synctest.Wait()
		for started.Load() > 0 {
			panic("unreachable: synctest.Wait ensures goroutines completed")
		}

		if c.Len() != n {
			t.Fatalf("expected len %d, got %d", n, c.Len())
		}
	})
}

func TestLRU_EvictionCallbackFired(t *testing.T) {
	var evictions atomic.Int32

	c := cache.New(cache.Config{
		MaxItems: 2,
		MaxBytes: 1 << 30,
		OnEvict: func(_ cache.EvictionReason) {
			evictions.Add(1)
		},
	})

	c.Put(cache.Key{FSName: "fs", Path: "/a"}, []byte("a"))
	c.Put(cache.Key{FSName: "fs", Path: "/b"}, []byte("b"))
	c.Put(cache.Key{FSName: "fs", Path: "/c"}, []byte("c")) // evicts /a

	// Invalidate should also fire OnEvict
	c.Invalidate(cache.Key{FSName: "fs", Path: "/b"})

	if got := evictions.Load(); got != 2 {
		t.Fatalf("expected 2 evictions, got %d", got)
	}
}

func BenchmarkLRU_GetHitZeroAllocs(b *testing.B) {
	c := cache.New(cache.Config{MaxItems: 100, MaxBytes: 1 << 30})
	key := cache.Key{FSName: "fs", Path: "/bench"}
	c.Put(key, make([]byte, 64))

	b.ReportAllocs()
	b.ResetTimer()

	for i := 0; i < b.N; i++ {
		_, _ = c.Get(key) // benchmark body: error impossible by construction
	}
}
