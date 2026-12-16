package translator

import (
	"strings"
	"sync"
	"time"
)

type cacheItem struct {
	val     string
	expires time.Time
}

// cache 带 TTL 与容量上限的内存缓存。
type cache struct {
	mu   sync.Mutex
	ttl  time.Duration
	max  int
	data map[string]cacheItem
	now  func() time.Time
}

func newCache(ttl time.Duration, max int) *cache {
	return &cache{ttl: ttl, max: max, data: make(map[string]cacheItem), now: time.Now}
}

func (c *cache) key(provider, target, kind, text string) string {
	return strings.Join([]string{provider, target, kind, text}, "\x00")
}

func (c *cache) get(k string) (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	it, ok := c.data[k]
	if !ok {
		return "", false
	}
	if !c.now().Before(it.expires) {
		delete(c.data, k)
		return "", false
	}
	return it.val, true
}

func (c *cache) set(k, v string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	if _, exists := c.data[k]; !exists && len(c.data) >= c.max {
		// 先清过期项；仍满则淘汰最早过期的
		for kk, it := range c.data {
			if !now.Before(it.expires) {
				delete(c.data, kk)
			}
		}
		if len(c.data) >= c.max {
			var oldK string
			var oldT time.Time
			first := true
			for kk, it := range c.data {
				if first || it.expires.Before(oldT) {
					oldK, oldT, first = kk, it.expires, false
				}
			}
			delete(c.data, oldK)
		}
	}
	c.data[k] = cacheItem{val: v, expires: now.Add(c.ttl)}
}
