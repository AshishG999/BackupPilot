// Package auth implements session cookies, login throttling and request guards.
package auth

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"backuppilot/internal/secure"
	"backuppilot/internal/store"
)

const CookieName = "bp_session"

type ctxKey struct{}

type Session struct {
	User      *store.User
	TokenHash string
}

func FromContext(ctx context.Context) *Session {
	s, _ := ctx.Value(ctxKey{}).(*Session)
	return s
}

type Auth struct {
	Store        *store.Store
	TTL          time.Duration
	CookieSecure bool
	TrustProxy   bool
	Limiter      *Limiter
}

var ErrInvalid = errors.New("invalid username or password")

func (a *Auth) ClientIP(r *http.Request) string {
	if a.TrustProxy {
		if xf := r.Header.Get("X-Forwarded-For"); xf != "" {
			return strings.TrimSpace(strings.Split(xf, ",")[0])
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// Login verifies credentials (constant work for unknown users) and issues a session cookie.
func (a *Auth) Login(w http.ResponseWriter, r *http.Request, username, password string) (*store.User, error) {
	ip := a.ClientIP(r)
	if wait := a.Limiter.Blocked(ip); wait > 0 {
		return nil, &RateLimitError{Wait: wait}
	}
	u, err := a.Store.UserByName(r.Context(), strings.TrimSpace(username))
	if err != nil {
		secure.DummyVerify(password)
		a.Limiter.Fail(ip)
		return nil, ErrInvalid
	}
	if !secure.VerifyPassword(password, u.PasswordHash) {
		a.Limiter.Fail(ip)
		return nil, ErrInvalid
	}
	a.Limiter.Reset(ip)
	if err := a.IssueSession(w, r, u.ID); err != nil {
		return nil, err
	}
	return u, nil
}

func (a *Auth) IssueSession(w http.ResponseWriter, r *http.Request, userID int64) error {
	token := secure.RandomToken(32)
	if err := a.Store.CreateSession(r.Context(), secure.SHA256Hex(token), userID, a.TTL, a.ClientIP(r), r.UserAgent()); err != nil {
		return err
	}
	http.SetCookie(w, &http.Cookie{
		Name: CookieName, Value: token, Path: "/", HttpOnly: true, Secure: a.CookieSecure,
		SameSite: http.SameSiteStrictMode, MaxAge: 7 * 24 * 3600,
	})
	return nil
}

func (a *Auth) Logout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(CookieName); err == nil {
		a.Store.DeleteSession(r.Context(), secure.SHA256Hex(c.Value))
	}
	http.SetCookie(w, &http.Cookie{Name: CookieName, Value: "", Path: "/", HttpOnly: true, Secure: a.CookieSecure, SameSite: http.SameSiteStrictMode, MaxAge: -1})
}

// Session resolves the request's session, or nil.
func (a *Auth) Session(r *http.Request) *Session {
	c, err := r.Cookie(CookieName)
	if err != nil || c.Value == "" {
		return nil
	}
	h := secure.SHA256Hex(c.Value)
	uid, err := a.Store.TouchSession(r.Context(), h, a.TTL)
	if err != nil {
		return nil
	}
	u, err := a.Store.UserByID(r.Context(), uid)
	if err != nil {
		return nil
	}
	return &Session{User: u, TokenHash: h}
}

// Require enforces authentication. Users that must change their password can
// only reach the paths in allowWhilePwChange.
func (a *Auth) Require(allowWhilePwChange map[string]bool, writeJSONErr func(http.ResponseWriter, int, string)) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			s := a.Session(r)
			if s == nil {
				writeJSONErr(w, http.StatusUnauthorized, "authentication required")
				return
			}
			if s.User.MustChangePassword && !allowWhilePwChange[r.URL.Path] {
				writeJSONErr(w, http.StatusForbidden, "password change required")
				return
			}
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, s)))
		})
	}
}

// CSRFGuard: state-changing requests must carry X-Requested-With (which forces a
// CORS preflight cross-origin, and we never answer preflights) and, when present,
// an Origin matching the Host. Together with SameSite=Strict cookies this blocks CSRF.
func CSRFGuard(writeJSONErr func(http.ResponseWriter, int, string)) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.Method {
			case http.MethodGet, http.MethodHead, http.MethodOptions:
				next.ServeHTTP(w, r)
				return
			}
			if r.Header.Get("X-Requested-With") != "BackupPilot" {
				writeJSONErr(w, http.StatusForbidden, "missing CSRF header")
				return
			}
			if o := r.Header.Get("Origin"); o != "" && o != "null" {
				u, err := url.Parse(o)
				if err != nil || !strings.EqualFold(u.Host, r.Host) {
					writeJSONErr(w, http.StatusForbidden, "cross-origin request rejected")
					return
				}
			}
			next.ServeHTTP(w, r)
		})
	}
}

// ---------------- login rate limiter ----------------

type RateLimitError struct{ Wait time.Duration }

func (e *RateLimitError) Error() string {
	return "too many failed attempts, try again in " + e.Wait.Round(time.Second).String()
}

// Limiter: after 5 failures per IP within 15 minutes, lock out with exponential backoff.
type Limiter struct {
	mu sync.Mutex
	m  map[string]*entry
}

type entry struct {
	fails     int
	first     time.Time
	blockedTo time.Time
}

func NewLimiter() *Limiter { return &Limiter{m: map[string]*entry{}} }

func (l *Limiter) Blocked(ip string) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	if e := l.m[ip]; e != nil && time.Now().Before(e.blockedTo) {
		return time.Until(e.blockedTo)
	}
	return 0
}

func (l *Limiter) Fail(ip string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	e := l.m[ip]
	if e == nil || now.Sub(e.first) > 15*time.Minute {
		e = &entry{first: now}
		l.m[ip] = e
	}
	e.fails++
	if e.fails >= 5 {
		d := time.Duration(1<<min(e.fails-5, 8)) * 30 * time.Second // 30s, 1m, 2m … ~2h
		e.blockedTo = now.Add(d)
	}
	if len(l.m) > 10000 { // bound memory
		for k, v := range l.m {
			if now.Sub(v.first) > 15*time.Minute && now.After(v.blockedTo) {
				delete(l.m, k)
			}
		}
	}
}

func (l *Limiter) Reset(ip string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.m, ip)
}
