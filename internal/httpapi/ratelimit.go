package httpapi

import (
	"sync"
	"time"
)

type rateWindow struct {
	minute int64
	count  int
}

type ipRateLimiter struct {
	limit       int
	mu          sync.Mutex
	windows     map[string]rateWindow
	lastCleanup int64
	now         func() time.Time
}

func newIPRateLimiter(limit int) *ipRateLimiter {
	return &ipRateLimiter{
		limit:   limit,
		windows: make(map[string]rateWindow),
		now:     time.Now,
	}
}

func (l *ipRateLimiter) allow(key string) (bool, int) {
	if l.limit <= 0 {
		return true, 0
	}
	now := l.now()
	minute := now.Unix() / 60

	l.mu.Lock()
	defer l.mu.Unlock()

	if minute != l.lastCleanup {
		for k, w := range l.windows {
			if w.minute < minute-1 {
				delete(l.windows, k)
			}
		}
		l.lastCleanup = minute
	}

	w := l.windows[key]
	if w.minute != minute {
		w = rateWindow{minute: minute}
	}
	if w.count >= l.limit {
		retry := 60 - int(now.Unix()%60)
		if retry <= 0 {
			retry = 60
		}
		return false, retry
	}
	w.count++
	l.windows[key] = w
	return true, 0
}
