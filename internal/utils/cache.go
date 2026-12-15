package utils

import (
	"sync"
	"time"

	"github.com/hashicorp/golang-lru/v2/simplelru"
)

type cacheItem[T any] struct {
	data    T
	expires time.Time
}

// Cache 按条数限制的本地缓存。版本只用于防止失效前发起的慢查询回填旧结果。
type Cache[T any] struct {
	mu      sync.Mutex
	items   *simplelru.LRU[string, cacheItem[T]]
	version uint64
	ttl     time.Duration
}

func NewCache[T any](capacity int, ttl time.Duration) *Cache[T] {
	items, err := simplelru.NewLRU[string, cacheItem[T]](capacity, nil)
	if err != nil {
		panic(err)
	}
	return &Cache[T]{items: items, ttl: ttl}
}

func (c *Cache[T]) Get(key string) (T, bool, uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	item, ok := c.items.Get(key)
	if ok && time.Now().Before(item.expires) {
		return item.data, true, c.version
	}
	if ok {
		c.items.Remove(key)
	}
	var zero T
	return zero, false, c.version
}

func (c *Cache[T]) SetIfCurrent(key string, data T, version uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.version == version {
		c.items.Add(key, cacheItem[T]{data: data, expires: time.Now().Add(c.ttl)})
	}
}

func (c *Cache[T]) Delete(key string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.version++
	c.items.Remove(key)
}

func (c *Cache[T]) DeleteMatching(matches func(string, T) bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.version++
	for _, key := range c.items.Keys() {
		item, _ := c.items.Peek(key)
		if matches(key, item.data) {
			c.items.Remove(key)
		}
	}
}

func (c *Cache[T]) Purge() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.version++
	c.items.Purge()
}
