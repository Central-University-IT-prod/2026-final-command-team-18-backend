package auth

import (
	"net/http"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
)

type rateLimitEntry struct {
	count   int
	resetAt time.Time
}

type ipRateLimiter struct {
	mu          sync.Mutex
	maxRequests int
	window      time.Duration
	entries     map[string]rateLimitEntry
	nextSweep   time.Time
}

func IPRateLimitMiddleware(maxRequests int, window time.Duration) gin.HandlerFunc {
	limiter := &ipRateLimiter{
		maxRequests: maxRequests,
		window:      window,
		entries:     make(map[string]rateLimitEntry),
	}

	return func(c *gin.Context) {
		clientIP := c.ClientIP()
		if clientIP == "" {
			clientIP = "unknown"
		}

		if !limiter.allow(clientIP) {
			RespondWithError(c, http.StatusTooManyRequests, "Too many requests, please try again later")
			return
		}

		c.Next()
	}
}

func (l *ipRateLimiter) allow(key string) bool {
	now := time.Now()

	l.mu.Lock()
	defer l.mu.Unlock()

	if now.After(l.nextSweep) {
		for ip, entry := range l.entries {
			if now.After(entry.resetAt) {
				delete(l.entries, ip)
			}
		}
		l.nextSweep = now.Add(l.window)
	}

	entry, exists := l.entries[key]
	if !exists || now.After(entry.resetAt) {
		entry = rateLimitEntry{
			count:   0,
			resetAt: now.Add(l.window),
		}
	}

	if entry.count >= l.maxRequests {
		l.entries[key] = entry
		return false
	}

	entry.count++
	l.entries[key] = entry
	return true
}
