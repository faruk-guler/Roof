// Package auth provides in-memory sessions, bcrypt verification compatible
// with PHP password_hash ($2y$) hashes, and CSRF tokens.
package auth

import (
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"
)

const CookieName = "fantom_sid"
const sessionTTL = 12 * time.Hour

type Session struct {
	Role     string // "admin" | "readonly" | "" (guest)
	Username string
	CSRF     string
	Attempts int
	Lockout  time.Time
	Created  time.Time
	// MustChange is set when the user signed in with a factory credential
	// (root/admin, readonly/readonly). It lives in the session rather than in
	// the schema so it survives page reloads and clears itself on restart.
	MustChange bool
}

var (
	mu       sync.Mutex
	sessions = map[string]*Session{}
)

func randomToken() string {
	b := make([]byte, 32)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// FromRequest returns the session for the request cookie, or nil.
func FromRequest(r *http.Request) *Session {
	c, err := r.Cookie(CookieName)
	if err != nil || c.Value == "" {
		return nil
	}
	mu.Lock()
	defer mu.Unlock()
	s := sessions[c.Value]
	if s == nil {
		return nil
	}
	if time.Since(s.Created) > sessionTTL {
		delete(sessions, c.Value)
		return nil
	}
	return s
}

// GetOrCreate returns the existing session or creates a guest session
// (used by login to track brute-force attempts per client, like PHP).
func GetOrCreate(w http.ResponseWriter, r *http.Request) *Session {
	if s := FromRequest(r); s != nil {
		return s
	}
	token := randomToken()
	s := &Session{Created: time.Now()}
	mu.Lock()
	sessions[token] = s
	mu.Unlock()
	http.SetCookie(w, &http.Cookie{
		Name:     CookieName,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
	return s
}

// Login authenticates a session. The pre-login (guest) token is dropped and a
// fresh cookie is issued, so a token planted before authentication cannot be
// reused afterwards (session fixation). The caller must keep the returned
// session: the one passed in is no longer registered.
func Login(w http.ResponseWriter, s *Session, role, username string, mustChange bool) *Session {
	fresh := &Session{
		Role:       role,
		Username:   username,
		CSRF:       randomToken(),
		MustChange: mustChange,
		Created:    time.Now(),
	}
	token := randomToken()
	mu.Lock()
	for old, existing := range sessions {
		if existing == s {
			delete(sessions, old)
			break
		}
	}
	sessions[token] = fresh
	mu.Unlock()

	http.SetCookie(w, &http.Cookie{
		Name:     CookieName,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
	return fresh
}

// EnsureCSRF issues a CSRF token for an already authenticated session that lost
// it. Unlike Login it never rotates the cookie, because check_auth polls it.
func EnsureCSRF(s *Session) {
	mu.Lock()
	defer mu.Unlock()
	if s.CSRF == "" {
		s.CSRF = randomToken()
	}
}

// ClearMustChange drops the factory-credential warning once a new password is set.
func ClearMustChange(s *Session) {
	mu.Lock()
	defer mu.Unlock()
	s.MustChange = false
}

// Logout clears the session and drops the cookie.
func Logout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(CookieName); err == nil {
		mu.Lock()
		delete(sessions, c.Value)
		mu.Unlock()
	}
	http.SetCookie(w, &http.Cookie{Name: CookieName, Value: "", Path: "/", MaxAge: -1})
}

// SessionInfo is the admin-facing view of one authenticated session.
type SessionInfo struct {
	ID       string `json:"id"`
	Username string `json:"username"`
	Role     string `json:"role"`
	Created  string `json:"created"`
	Current  bool   `json:"current"`
}

// TokenFromRequest returns the raw session cookie value ("" when absent).
func TokenFromRequest(r *http.Request) string {
	if c, err := r.Cookie(CookieName); err == nil {
		return c.Value
	}
	return ""
}

// Snapshot lists authenticated sessions (guests and expired ones excluded) for
// the Administration > Sessions screen. IDs are masked token prefixes so the
// raw cookie value never leaves the server; the session owned by currentToken
// is flagged, which lets the UI warn before an admin revokes their own login.
func Snapshot(currentToken string) []SessionInfo {
	mu.Lock()
	defer mu.Unlock()
	out := []SessionInfo{}
	for token, s := range sessions {
		if s.Role == "" || s.Username == "" {
			continue
		}
		if time.Since(s.Created) > sessionTTL {
			continue
		}
		out = append(out, SessionInfo{
			ID:       maskToken(token),
			Username: s.Username,
			Role:     s.Role,
			Created:  s.Created.Format("2006-01-02 15:04:05"),
			Current:  token == currentToken,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Created > out[j].Created })
	return out
}

// Revoke drops one session by its masked ID. The caller's own session is
// refused so an admin cannot lock themselves out of the UI, and an ambiguous
// prefix (two sessions sharing it) revokes nothing rather than guessing.
func Revoke(maskedID, currentToken string) bool {
	mu.Lock()
	defer mu.Unlock()
	match := ""
	found := 0
	for token, s := range sessions {
		if s.Role == "" || maskToken(token) != maskedID {
			continue
		}
		if token == currentToken {
			return false
		}
		match, found = token, found+1
	}
	if found != 1 {
		return false
	}
	delete(sessions, match)
	return true
}

// RevokeUserExcept drops every session of one user except the caller's own.
// Deleting a user, changing their role or resetting their password must not
// leave an already authenticated session running with the old identity for the
// rest of its 12 hour TTL.
func RevokeUserExcept(username, currentToken string) int {
	if username == "" {
		return 0
	}
	mu.Lock()
	defer mu.Unlock()
	n := 0
	for token, s := range sessions {
		if s.Username != username || token == currentToken {
			continue
		}
		delete(sessions, token)
		n++
	}
	return n
}

// Prune drops sessions whose TTL has elapsed. GetOrCreate hands a guest session
// to every unauthenticated login attempt, so without this the map grows without
// bound. The poller calls it hourly.
func Prune() int {
	mu.Lock()
	defer mu.Unlock()
	n := 0
	for token, s := range sessions {
		if time.Since(s.Created) > sessionTTL {
			delete(sessions, token)
			n++
		}
	}
	return n
}

// maskToken keeps enough of the token to be a usable session ID without
// exposing it: 16 hex characters is 64 bits, so accidental collisions between
// a handful of concurrent sessions are not a practical concern.
func maskToken(t string) string {
	if len(t) > 16 {
		return t[:16]
	}
	return t
}

// VerifyPassword accepts PHP bcrypt hashes ($2y$) as well as Go's $2a$.
func VerifyPassword(hash, password string) bool {
	if hash == "" {
		return false
	}
	if strings.HasPrefix(hash, "$2y$") {
		hash = "$2a$" + hash[4:]
	}
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) == nil
}

// HashPassword produces a PHP-compatible bcrypt hash.
func HashPassword(password string) (string, error) {
	b, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return "", err
	}
	h := string(b)
	if strings.HasPrefix(h, "$2a$") {
		h = "$2y$" + h[4:]
	}
	return h, nil
}
