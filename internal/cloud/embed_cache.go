package cloud

import (
	"container/list"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"sync"
	"time"

	"github.com/memtwig/memtwig/internal/config"
)

// queryEmbedCache is an in-process LRU of query embeddings keyed by provider, model and the
// normalized query text, with a TTL, plus in-flight de-duplication so concurrent identical
// queries share one provider call. Vectors are never returned to clients.
type queryEmbedCache struct {
	mu      sync.Mutex
	max     int
	ttl     time.Duration
	now     func() time.Time
	lru     *list.List // front = most recent
	items   map[string]*list.Element
	pending map[string]*embedCall
}

type embedCacheItem struct {
	key     string
	vec     []float32
	expires time.Time
}

type embedCall struct {
	done chan struct{}
	vec  []float32
}

func newQueryEmbedCache(max int, ttl time.Duration, now func() time.Time) *queryEmbedCache {
	if now == nil {
		now = time.Now
	}
	return &queryEmbedCache{
		max:     max,
		ttl:     ttl,
		now:     now,
		lru:     list.New(),
		items:   make(map[string]*list.Element),
		pending: make(map[string]*embedCall),
	}
}

// normalizeQuery lowercases and collapses whitespace so trivially different queries share a vector.
func normalizeQuery(q string) string {
	return strings.Join(strings.Fields(strings.ToLower(q)), " ")
}

func embedCacheKey(cfg config.EmbeddingsConfig, query string) string {
	sum := sha256.Sum256([]byte(cfg.Provider + "\x00" + cfg.Model + "\x00" + normalizeQuery(query)))
	return hex.EncodeToString(sum[:])
}

func (c *queryEmbedCache) get(key string) ([]float32, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	el, ok := c.items[key]
	if !ok {
		return nil, false
	}
	it := el.Value.(*embedCacheItem)
	if !c.now().Before(it.expires) {
		c.lru.Remove(el)
		delete(c.items, key)
		return nil, false
	}
	c.lru.MoveToFront(el)
	return it.vec, true
}

func (c *queryEmbedCache) put(key string, vec []float32) {
	c.mu.Lock()
	defer c.mu.Unlock()
	exp := c.now().Add(c.ttl)
	if el, ok := c.items[key]; ok {
		it := el.Value.(*embedCacheItem)
		it.vec, it.expires = vec, exp
		c.lru.MoveToFront(el)
		return
	}
	c.items[key] = c.lru.PushFront(&embedCacheItem{key: key, vec: vec, expires: exp})
	for c.lru.Len() > c.max {
		back := c.lru.Back()
		c.lru.Remove(back)
		delete(c.items, back.Value.(*embedCacheItem).key)
	}
}

// inflight returns the shared call for key; leader=true means the caller must run it and finish it.
func (c *queryEmbedCache) inflight(key string) (*embedCall, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if call, ok := c.pending[key]; ok {
		return call, false
	}
	call := &embedCall{done: make(chan struct{})}
	c.pending[key] = call
	return call, true
}

func (c *queryEmbedCache) finish(key string, call *embedCall, vec []float32) {
	c.mu.Lock()
	call.vec = vec
	delete(c.pending, key)
	c.mu.Unlock()
	close(call.done)
}

// Len returns the number of cached vectors.
func (c *queryEmbedCache) Len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.lru.Len()
}
