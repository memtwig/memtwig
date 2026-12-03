package cloud

import (
	"container/list"
	"fmt"
	"log"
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
	key     string
	count   int
	resetAt time.Time
}

// RateLimiter is a lightweight, thread-safe fixed-window in-memory rate limiter.
// It also resolves the client IP used as key, trusting forwarding headers only
// from configured proxies.
type RateLimiter struct {
	mu         sync.Mutex
	buckets    map[string]*list.Element // value *rateBucket
	order      *list.List               // oldest window start at the front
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
		buckets:    make(map[string]*list.Element),
		order:      list.New(),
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
// When the bucket map is full, the bucket with the oldest window is evicted to make
// room: a flood of new keys can at worst reset someone's counter, never lock new
// users out (Ugo R5).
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
	if len(rl.buckets) > 1000 && now.Sub(rl.lastGC) > time.Minute {
		rl.gcLocked(now)
	}

	if el, ok := rl.buckets[key]; ok {
		b := el.Value.(*rateBucket)
		if !b.resetAt.After(now) {
			b.count, b.resetAt = 1, now.Add(window)
			rl.order.MoveToBack(el)
			return true
		}
		if b.count >= limit {
			return false
		}
		b.count++
		return true
	}
	for len(rl.buckets) >= maxB {
		oldest := rl.order.Front()
		rl.order.Remove(oldest)
		delete(rl.buckets, oldest.Value.(*rateBucket).key)
	}
	rl.buckets[key] = rl.order.PushBack(&rateBucket{key: key, count: 1, resetAt: now.Add(window)})
	return true
}

func (rl *RateLimiter) gcLocked(now time.Time) {
	for el := rl.order.Front(); el != nil; {
		next := el.Next()
		if b := el.Value.(*rateBucket); !b.resetAt.After(now) {
			rl.order.Remove(el)
			delete(rl.buckets, b.key)
		}
		el = next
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

// rateKey turns an address into a rate-limit key: IPv4 per address, IPv6 per /64,
// since one host usually controls a whole /64 (Ugo R5).
func rateKey(a netip.Addr) string {
	a = a.Unmap()
	if a.Is6() {
		return netip.PrefixFrom(a, 64).Masked().String()
	}
	return a.String()
}

// ClientIP returns the rate-limit key for r (IPv4 address or IPv6 /64). Forwarding headers are used only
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
		return rateKey(peer)
	}
	if cf, err := netip.ParseAddr(strings.TrimSpace(r.Header.Get("CF-Connecting-IP"))); err == nil {
		return rateKey(cf)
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
				return rateKey(a)
			}
		}
	}
	return rateKey(peer)
}

func remoteHost(remoteAddr string) string {
	remoteAddr = strings.TrimSpace(remoteAddr)
	if host, _, err := net.SplitHostPort(remoteAddr); err == nil && host != "" {
		return host
	}
	return remoteAddr
}

// Caps on outward-facing side effects (Ugo re-review-3 #1, reshaped for R7 so a flood
// can pause new signups or new client rows but never logins or real connectors).
const (
	DefaultMaxSignupsPerHour       = 30   // global, signup mails to unknown emails
	DefaultMaxSignupsPerNetPerHour = 10   // per IPv4 address or IPv6 /48 (SignupNetworkKey)
	DefaultMaxDCRPerNetPerHour     = 20   // new DCR rows per IPv4 /24 or IPv6 /48
	DefaultDCRAlertPerHour         = 1000 // global new DCR rows: alert only, never blocks
	UnusedOAuthClientTTL           = 24 * time.Hour
)

// NetworkKey widens a ClientIP key to the network a single actor usually controls:
// IPv4 /24, IPv6 /48. Unparseable keys are returned unchanged.
func NetworkKey(ipKey string) string {
	if p, err := netip.ParsePrefix(ipKey); err == nil {
		return netip.PrefixFrom(p.Addr(), 48).Masked().String()
	}
	a, err := netip.ParseAddr(ipKey)
	if err != nil {
		return ipKey
	}
	a = a.Unmap()
	if a.Is4() {
		return netip.PrefixFrom(a, 24).Masked().String()
	}
	return netip.PrefixFrom(a, 48).Masked().String()
}

// SignupNetworkKey is the key for the per-network signup quota: IPv4 per address (/32),
// IPv6 per /48. IPv4 is not widened to /24 because offices, campuses and carrier NAT
// put many real people in one /24, and over the quota their mail is silently dropped
// (Ugo re-review-5 R8a). Unparseable keys are returned unchanged.
func SignupNetworkKey(ipKey string) string {
	if a, err := netip.ParseAddr(ipKey); err == nil && a.Unmap().Is4() {
		return a.Unmap().String()
	}
	return NetworkKey(ipKey)
}

// AlertCounter counts events in a fixed window and logs them at [cloud-alert] level:
// on the first event of each window and again at every power of ten (10, 100, ...), so
// the operator sees both the start and the size of a burst without one line per event.
type AlertCounter struct {
	mu          sync.Mutex
	name        string
	window      time.Duration
	now         func() time.Time
	count       int
	windowStart time.Time
	resetAt     time.Time
}

// NewAlertCounter returns a counter for name over window (default one hour).
func NewAlertCounter(name string, window time.Duration, nowFn func() time.Time) *AlertCounter {
	if nowFn == nil {
		nowFn = time.Now
	}
	if window <= 0 {
		window = time.Hour
	}
	return &AlertCounter{name: name, window: window, now: nowFn}
}

// Hit records one event with a short detail (no personal data) and returns the count
// in the current window.
func (c *AlertCounter) Hit(detail string) int {
	if c == nil {
		return 0
	}
	now := c.now().UTC()
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.resetAt.After(now) {
		c.count, c.windowStart, c.resetAt = 0, now, now.Add(c.window)
	}
	c.count++
	if isAlertMilestone(c.count) {
		log.Printf("[cloud-alert] %s count=%d window=%s window_start=%s %s",
			c.name, c.count, c.window, c.windowStart.Format(time.RFC3339), detail)
	}
	return c.count
}

func isAlertMilestone(n int) bool {
	for n >= 10 && n%10 == 0 {
		n /= 10
	}
	return n == 1
}

// GlobalCap is a fixed-window counter shared by every caller: once limit hits are
// recorded in the window, Allow refuses until the window resets. It lives outside the
// per-key bucket map so eviction can never reset it.
type GlobalCap struct {
	mu      sync.Mutex
	name    string
	limit   int
	window  time.Duration
	now     func() time.Time
	count   int
	resetAt time.Time
	alerted bool
}

// NewGlobalCap returns a cap of limit hits per window; limit <= 0 disables it.
func NewGlobalCap(name string, limit int, window time.Duration, nowFn func() time.Time) *GlobalCap {
	if nowFn == nil {
		nowFn = time.Now
	}
	return &GlobalCap{name: name, limit: limit, window: window, now: nowFn}
}

// Allow records one hit and reports whether it is within the cap. The first refusal in
// a window is logged at alert level so the operator sees floods (mail quota, DCR rows).
func (g *GlobalCap) Allow() bool {
	if g == nil || g.limit <= 0 || g.window <= 0 {
		return true
	}
	now := g.now().UTC()
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.resetAt.After(now) {
		g.count, g.resetAt, g.alerted = 0, now.Add(g.window), false
	}
	if g.count >= g.limit {
		if !g.alerted {
			g.alerted = true
			log.Printf("[cloud-alert] global cap %s reached: %d per %s, refusing until %s",
				g.name, g.limit, g.window, g.resetAt.Format(time.RFC3339))
		}
		return false
	}
	g.count++
	return true
}
