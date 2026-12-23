package auth

import (
	"net"
	"net/http"
	"sync"
	"time"
)

// Failed sign-ins are counted on the server, per address + username and per
// address alone. The counter used to live in the session cookie, so a client
// that simply dropped the cookie was never locked out.
const (
	maxUserAttempts = 5
	maxAddrAttempts = 50
	lockDuration    = time.Minute
	attemptWindow   = 15 * time.Minute // an idle counter is forgotten after this
)

type attemptCounter struct {
	count  int
	last   time.Time
	locked time.Time
}

var (
	limitMu  sync.Mutex
	attempts = map[string]*attemptCounter{}
)

// ClientAddr returns the peer IP without the port. Proxy headers are ignored on
// purpose: anyone can send them.
func ClientAddr(r *http.Request) string {
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		return host
	}
	return r.RemoteAddr
}

// BeginLogin reserves one attempt and returns how long the caller must wait (0
// = go on). The attempt is counted before the password is checked, so parallel
// requests cannot slip through together.
func BeginLogin(addr, username string) time.Duration {
	limitMu.Lock()
	defer limitMu.Unlock()
	now := time.Now()
	user, all := counterFor(addr+"|"+username, now), counterFor(addr, now)
	for _, c := range []*attemptCounter{user, all} {
		if now.Before(c.locked) {
			return c.locked.Sub(now)
		}
	}
	user.hit(now, maxUserAttempts)
	all.hit(now, maxAddrAttempts)
	return 0
}

// LoginSucceeded forgets the failures of this address for this username.
func LoginSucceeded(addr, username string) {
	limitMu.Lock()
	defer limitMu.Unlock()
	delete(attempts, addr+"|"+username)
	if c := attempts[addr]; c != nil && c.count > 0 {
		c.count--
	}
}

func counterFor(key string, now time.Time) *attemptCounter {
	c := attempts[key]
	if c == nil || (now.Sub(c.last) > attemptWindow && now.After(c.locked)) {
		c = &attemptCounter{last: now}
		attempts[key] = c
	}
	return c
}

func (c *attemptCounter) hit(now time.Time, limit int) {
	c.count++
	c.last = now
	if c.count >= limit {
		c.locked = now.Add(lockDuration)
		c.count = 0
	}
}

// pruneAttempts drops idle counters; Prune calls it hourly.
func pruneAttempts() {
	limitMu.Lock()
	defer limitMu.Unlock()
	now := time.Now()
	for key, c := range attempts {
		if now.Sub(c.last) > attemptWindow && now.After(c.locked) {
			delete(attempts, key)
		}
	}
}
