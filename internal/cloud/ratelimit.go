package cloud

import (
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"
)

// DefaultMaxRateBuckets caps the in-memory bucket map so rotating keys cannot grow it without bound.
const DefaultMaxRateBuckets = 100_000

type rateBucket struct {
	count   int
	resetAt time.Time
}

// RateLimiter is a lightweight, thread-safe fixed-window in-memory rate limiter.
// It also resolves the client IP used as key, trusting forwarding headers only
// from configured proxies.
type RateLimiter struct {
	mu         sync.Mutex
	buckets    map[string]rateBucket
	now        func() time.Time
	lastGC     time.Time
	maxBuckets int
	trusted    []netip.Prefix
}

func NewRateLimiter(nowFn func() time.Time) *RateLimiter {
	if nowFn == nil {
		nowFn = time.Now
	}
	return &RateLimiter{
		buckets:    make(map[string]rateBucket),
		now:        nowFn,
		maxBuckets: DefaultMaxRateBuckets,
	}
}

// SetMaxBuckets overrides the bucket cap (values <= 0 restore the default).
func (rl *RateLimiter) SetMaxBuckets(n int) {
	if n <= 0 {
		n = DefaultMaxRateBuckets
	}
	rl.mu.Lock()
	rl.maxBuckets = n
	rl.mu.Unlock()
}

// SetTrustedProxies sets the CIDRs (or bare IPs) whose CF-Connecting-IP and
// X-Forwarded-For headers are honoured. Empty means: use RemoteAddr only.
func (rl *RateLimiter) SetTrustedProxies(entries []string) error {
	var out []netip.Prefix
	for _, e := range entries {
		e = strings.TrimSpace(e)
		if e == "" {
			continue
		}
		if !strings.Contains(e, "/") {
			a, err := netip.ParseAddr(e)
			if err != nil {
				return fmt.Errorf("invalid trusted proxy %q: %w", e, err)
			}
			a = a.Unmap()
			out = append(out, netip.PrefixFrom(a, a.BitLen()))
			continue
		}
		p, err := netip.ParsePrefix(e)
		if err != nil {
			return fmt.Errorf("invalid trusted proxy %q: %w", e, err)
		}
		if p.Addr().Is4In6() {
			p = netip.PrefixFrom(p.Addr().Unmap(), p.Bits()-96)
		}
		out = append(out, p.Masked())
	}
	rl.mu.Lock()
	rl.trusted = out
	rl.mu.Unlock()
	return nil
}

// Allow reports whether key is within limit for the given window and records one hit.
// When the bucket map is full of live buckets, new keys are refused (fail closed).
func (rl *RateLimiter) Allow(key string, limit int, window time.Duration) bool {
	if rl == nil || limit <= 0 || window <= 0 {
		return true
	}
	now := rl.now().UTC()
	rl.mu.Lock()
	defer rl.mu.Unlock()

	maxB := rl.maxBuckets
	if maxB <= 0 {
		maxB = DefaultMaxRateBuckets
	}
	if (len(rl.buckets) > 1000 && now.Sub(rl.lastGC) > time.Minute) ||
		(len(rl.buckets) >= maxB && now.Sub(rl.lastGC) > time.Second) {
		rl.gcLocked(now)
	}

	b, ok := rl.buckets[key]
	if !ok || !b.resetAt.After(now) {
		if !ok && len(rl.buckets) >= maxB {
			return false
		}
		rl.buckets[key] = rateBucket{count: 1, resetAt: now.Add(window)}
		return true
	}
	if b.count >= limit {
		return false
	}
	b.count++
	rl.buckets[key] = b
	return true
}

func (rl *RateLimiter) gcLocked(now time.Time) {
	for k, b := range rl.buckets {
		if !b.resetAt.After(now) {
			delete(rl.buckets, k)
		}
	}
	rl.lastGC = now
}

func (rl *RateLimiter) isTrusted(a netip.Addr) bool {
	a = a.Unmap()
	for _, p := range rl.trusted {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

// ClientIP returns the rate-limit key IP for r. Forwarding headers are used only
// when the direct peer (RemoteAddr) is a trusted proxy; for X-Forwarded-For the
// rightmost hop that is not itself a trusted proxy wins, since entries to its
// left are client-controlled.
func (rl *RateLimiter) ClientIP(r *http.Request) string {
	peerStr := remoteHost(r.RemoteAddr)
	if rl == nil {
		return peerStr
	}
	peer, err := netip.ParseAddr(peerStr)
	if err != nil {
		return peerStr
	}
	rl.mu.Lock()
	trustedPeer := rl.isTrusted(peer)
	rl.mu.Unlock()
	if !trustedPeer {
		return peer.Unmap().String()
	}
	if cf, err := netip.ParseAddr(strings.TrimSpace(r.Header.Get("CF-Connecting-IP"))); err == nil {
		return cf.Unmap().String()
	}
	if xff := r.Header.Values("X-Forwarded-For"); len(xff) > 0 {
		hops := strings.Split(strings.Join(xff, ","), ",")
		rl.mu.Lock()
		defer rl.mu.Unlock()
		for i := len(hops) - 1; i >= 0; i-- {
			a, err := netip.ParseAddr(strings.TrimSpace(hops[i]))
			if err != nil {
				break // malformed hop: stop trusting anything further left
			}
			if !rl.isTrusted(a) {
				return a.Unmap().String()
			}
		}
	}
	return peer.Unmap().String()
}

func remoteHost(remoteAddr string) string {
	remoteAddr = strings.TrimSpace(remoteAddr)
	if host, _, err := net.SplitHostPort(remoteAddr); err == nil && host != "" {
		return host
	}
	return remoteAddr
}
