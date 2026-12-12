package api

import (
	"math"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	defaultDetectRatePerMin   = 10
	defaultModelsRatePerMin   = 20
	defaultAskRatePerMin      = 10
	defaultMaxActiveJobsPerIP = 3
	maxRateLimiterKeys        = 8192
)

// clientIP resolves the caller's IP address. Proxy headers (CF-Connecting-IP,
// X-Real-IP, X-Forwarded-For) are trusted ONLY when the direct socket peer
// (r.RemoteAddr) is loopback (127.0.0.1 / ::1), preventing direct callers from
// spoofing headers to bypass per-IP rate limits or active-job caps.
func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr))
	if err != nil {
		host = strings.TrimSpace(r.RemoteAddr)
	}
	host = strings.Trim(host, "[]")
	ip := net.ParseIP(host)
	if ip != nil && ip.IsLoopback() {
		for _, hdr := range []string{"CF-Connecting-IP", "X-Real-IP"} {
			if candidate := strings.TrimSpace(r.Header.Get(hdr)); candidate != "" {
				if parsed := net.ParseIP(candidate); parsed != nil {
					return parsed.String()
				}
			}
		}
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			for _, part := range strings.Split(xff, ",") {
				if parsed := net.ParseIP(strings.TrimSpace(part)); parsed != nil {
					return parsed.String()
				}
			}
		}
	}
	if ip != nil {
		return ip.String()
	}
	return host
}

// slidingLimiter tracks per-IP timestamps inside a rolling time window.
type slidingLimiter struct {
	mu      sync.Mutex
	limit   int
	window  time.Duration
	maxKeys int
	hits    map[string][]time.Time
}

func newSlidingLimiter(limit int, window time.Duration) *slidingLimiter {
	return &slidingLimiter{
		limit:   limit,
		window:  window,
		maxKeys: maxRateLimiterKeys,
		hits:    map[string][]time.Time{},
	}
}

// allow records one attempt for key when under the limit and returns
// (true, 0), or (false, retryAfterSeconds) when rate-limited.
func (l *slidingLimiter) allow(key string) (bool, int) {
	if l == nil || l.limit <= 0 {
		return true, 0
	}
	now := time.Now()
	cutoff := now.Add(-l.window)
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.hits == nil {
		l.hits = map[string][]time.Time{}
	}
	// Periodically prune expired keys when the map grows.
	if len(l.hits) >= l.maxKeys/2 {
		for k, times := range l.hits {
			pruned := pruneWindow(times, cutoff)
			if len(pruned) == 0 {
				delete(l.hits, k)
			} else {
				l.hits[k] = pruned
			}
		}
	}
	times := pruneWindow(l.hits[key], cutoff)
	if len(times) == 0 {
		delete(l.hits, key)
	}
	if len(times) >= l.limit {
		l.hits[key] = times
		wait := times[0].Add(l.window).Sub(now)
		secs := int(math.Ceil(wait.Seconds()))
		if secs < 1 {
			secs = 1
		}
		return false, secs
	}
	if _, exists := l.hits[key]; !exists && len(l.hits) >= l.maxKeys {
		// Evict expired keys first; if still full, reject cleanly to cap memory.
		for k, v := range l.hits {
			pruned := pruneWindow(v, cutoff)
			if len(pruned) == 0 {
				delete(l.hits, k)
			} else {
				l.hits[k] = pruned
			}
		}
		if len(l.hits) >= l.maxKeys {
			secs := int(math.Ceil(l.window.Seconds()))
			if secs < 1 {
				secs = 1
			}
			return false, secs
		}
	}
	l.hits[key] = append(times, now)
	return true, 0
}

func pruneWindow(times []time.Time, cutoff time.Time) []time.Time {
	keep := 0
	for keep < len(times) && !times[keep].After(cutoff) {
		keep++
	}
	if keep == 0 {
		return times
	}
	if keep >= len(times) {
		return nil
	}
	return append([]time.Time(nil), times[keep:]...)
}

func (s *Server) activeCapPerIP() int {
	if s.opts.MaxActiveJobsPerIP > 0 {
		return s.opts.MaxActiveJobsPerIP
	}
	return defaultMaxActiveJobsPerIP
}

// takeActiveJobLocked reserves one active job slot for ip (caller holds s.mu).
func (s *Server) takeActiveJobLocked(ip string) bool {
	if ip == "" {
		return true
	}
	if s.activeByIP == nil {
		s.activeByIP = map[string]int{}
	}
	if s.activeByIP[ip] >= s.activeCapPerIP() {
		return false
	}
	s.activeByIP[ip]++
	return true
}

func (s *Server) releaseActiveJob(ip string) {
	if ip == "" {
		return
	}
	s.mu.Lock()
	if s.activeByIP != nil {
		if n := s.activeByIP[ip]; n <= 1 {
			delete(s.activeByIP, ip)
		} else {
			s.activeByIP[ip] = n - 1
		}
	}
	s.mu.Unlock()
}
