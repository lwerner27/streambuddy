package sfu

import (
	"sync"
	"time"
)

const (
	defaultMaxAuthFailures = 5
	defaultAuthWindow      = 5 * time.Minute
	defaultAuthLockout     = 5 * time.Minute
	maxTrackedIPs          = 10000
)

type ipAttempt struct {
	failures    int
	windowStart time.Time
	lockedUntil time.Time
}

// authRateLimiter throttles repeated failed password attempts per client IP.
type authRateLimiter struct {
	mu          sync.Mutex
	entries     map[string]*ipAttempt
	maxFailures int
	window      time.Duration
	lockout     time.Duration
}

func newAuthRateLimiter() *authRateLimiter {
	return &authRateLimiter{
		entries:     make(map[string]*ipAttempt),
		maxFailures: defaultMaxAuthFailures,
		window:      defaultAuthWindow,
		lockout:     defaultAuthLockout,
	}
}

func (l *authRateLimiter) Allow(ip string) bool {
	if ip == "" {
		return true
	}
	now := time.Now()
	l.mu.Lock()
	defer l.mu.Unlock()

	e, ok := l.entries[ip]
	if !ok {
		return true
	}
	if !e.lockedUntil.IsZero() && now.Before(e.lockedUntil) {
		return false
	}
	if now.Sub(e.windowStart) > l.window && (e.lockedUntil.IsZero() || now.After(e.lockedUntil)) {
		delete(l.entries, ip)
	}
	return true
}

// RecordFailure increments the failed login counter for ip and returns true if ip is now locked out.
func (l *authRateLimiter) RecordFailure(ip string) bool {
	if ip == "" {
		return false
	}
	now := time.Now()
	l.mu.Lock()
	defer l.mu.Unlock()

	if len(l.entries) >= maxTrackedIPs {
		l.pruneLocked(now)
	}

	e, ok := l.entries[ip]
	if !ok || now.Sub(e.windowStart) > l.window {
		e = &ipAttempt{windowStart: now}
		l.entries[ip] = e
	}
	e.failures++
	if e.failures >= l.maxFailures {
		e.lockedUntil = now.Add(l.lockout)
		return true
	}
	return false
}

func (l *authRateLimiter) Reset(ip string) {
	if ip == "" {
		return
	}
	l.mu.Lock()
	delete(l.entries, ip)
	l.mu.Unlock()
}

func (l *authRateLimiter) pruneLocked(now time.Time) {
	for ip, e := range l.entries {
		expiredLock := e.lockedUntil.IsZero() || now.After(e.lockedUntil)
		if expiredLock && now.Sub(e.windowStart) > l.window {
			delete(l.entries, ip)
		}
	}
	// If still at capacity under an extreme flood, clear oldest entries defensively.
	if len(l.entries) >= maxTrackedIPs {
		l.entries = make(map[string]*ipAttempt)
	}
}
