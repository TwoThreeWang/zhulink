package utils

import (
	"testing"
	"time"
)

func TestCacheEvictionAndInvalidation(t *testing.T) {
	c := NewCache[string](2, time.Minute)
	_, _, v := c.Get("a")
	c.SetIfCurrent("a", "A", v)
	c.SetIfCurrent("b", "B", v)
	c.Get("a")
	c.SetIfCurrent("c", "C", v)
	if _, ok, _ := c.Get("b"); ok {
		t.Fatal("LRU did not evict the least recent key")
	}
	c.Delete("a")
	c.SetIfCurrent("a", "stale", v)
	if _, ok, _ := c.Get("a"); ok {
		t.Fatal("deleted entry was restored by a late writer")
	}
	if s, ok, _ := c.Get("c"); !ok || s != "C" {
		t.Fatal("unrelated entry lost")
	}
	c.Purge()
	if c.items.Len() != 0 {
		t.Fatal("purged entries still occupy capacity")
	}
	expired := NewCache[string](1, -time.Second)
	expired.SetIfCurrent("old", "old", 0)
	if _, ok, _ := expired.Get("old"); ok || expired.items.Len() != 0 {
		t.Fatal("expired entry still cached")
	}
}
