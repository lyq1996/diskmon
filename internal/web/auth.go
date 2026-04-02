package web

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/lyq1996/diskmon/internal/logx"
)

const sessionCookieName = "diskmon_session"
const sessionDuration = 24 * time.Hour

type sessionData struct {
	Username  string
	ExpiresAt time.Time
}

var (
	sessionStore   = make(map[string]sessionData)
	sessionStoreMu sync.RWMutex
)

func init() {
	// Periodically clean up expired sessions to prevent unbounded memory growth.
	go func() {
		ticker := time.NewTicker(time.Hour)
		defer ticker.Stop()
		for range ticker.C {
			now := time.Now()
			removed := 0
			sessionStoreMu.Lock()
			for token, data := range sessionStore {
				if now.After(data.ExpiresAt) {
					delete(sessionStore, token)
					removed++
				}
			}
			total := len(sessionStore)
			sessionStoreMu.Unlock()
			if removed > 0 {
				logx.Debugf("web: session cleanup removed=%d remaining=%d", removed, total)
			}
		}
	}()
}

func shouldSetSecureCookie(r *http.Request) bool {
	if r != nil && r.TLS != nil {
		return true
	}
	if r != nil && strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		return true
	}
	return false
}

func createSession(w http.ResponseWriter, r *http.Request, username string) error {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		logx.Errorf("web: createSession random token generation failed user=%s err=%v", username, err)
		return errors.New("failed to generate session token")
	}
	token := hex.EncodeToString(b)

	sessionStoreMu.Lock()
	sessionStore[token] = sessionData{
		Username:  username,
		ExpiresAt: time.Now().Add(sessionDuration),
	}
	total := len(sessionStore)
	sessionStoreMu.Unlock()

	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		Secure:   shouldSetSecureCookie(r),
		SameSite: http.SameSiteStrictMode,
		Expires:  time.Now().Add(sessionDuration),
	})
	logx.Debugf("web: session created user=%s remote=%s secure_cookie=%v active_sessions=%d", username, r.RemoteAddr, shouldSetSecureCookie(r), total)
	return nil
}

func getSession(r *http.Request) *sessionData {
	cookie, err := r.Cookie(sessionCookieName)
	if err != nil {
		logx.Debugf("web: session missing remote=%s path=%s", r.RemoteAddr, r.URL.Path)
		return nil
	}
	sessionStoreMu.RLock()
	data, ok := sessionStore[cookie.Value]
	sessionStoreMu.RUnlock()
	if !ok || time.Now().After(data.ExpiresAt) {
		if !ok {
			logx.Warnf("web: session token not found remote=%s path=%s", r.RemoteAddr, r.URL.Path)
		} else {
			logx.Warnf("web: session expired user=%s remote=%s path=%s", data.Username, r.RemoteAddr, r.URL.Path)
		}
		return nil
	}
	logx.Debugf("web: session validated user=%s remote=%s path=%s", data.Username, r.RemoteAddr, r.URL.Path)
	return &data
}

func invalidateAllSessions() {
	sessionStoreMu.Lock()
	before := len(sessionStore)
	sessionStore = make(map[string]sessionData)
	sessionStoreMu.Unlock()
	logx.Warnf("web: all sessions invalidated count=%d", before)
}

func deleteSession(w http.ResponseWriter, r *http.Request) {
	cookie, err := r.Cookie(sessionCookieName)
	if err == nil {
		sessionStoreMu.Lock()
		_, existed := sessionStore[cookie.Value]
		delete(sessionStore, cookie.Value)
		total := len(sessionStore)
		sessionStoreMu.Unlock()
		logx.Debugf("web: session deleted existed=%v remote=%s remaining=%d", existed, r.RemoteAddr, total)
	}
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Secure:   shouldSetSecureCookie(r),
		SameSite: http.SameSiteStrictMode,
		MaxAge:   -1,
		Expires:  time.Unix(0, 0),
	})
}

func requireAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if getSession(r) == nil {
			logx.Warnf("web: unauthenticated access redirected remote=%s path=%s", r.RemoteAddr, r.URL.Path)
			http.Redirect(w, r, "/login", http.StatusFound)
			return
		}
		next(w, r)
	}
}

// ─── Brute-force protection ───────────────────────────────────────────────────

const (
	maxLoginFailures  = 5
	loginLockDuration = 5 * time.Minute
)

type ipLoginState struct {
	failures int
	lockedAt time.Time
}

var (
	loginStateMu sync.Mutex
	loginState   = make(map[string]*ipLoginState)
)

func init() {
	// Periodically clean up stale login state to prevent unbounded memory growth.
	go func() {
		ticker := time.NewTicker(time.Hour)
		defer ticker.Stop()
		for range ticker.C {
			now := time.Now()
			removed := 0
			loginStateMu.Lock()
			for ip, s := range loginState {
				if !s.lockedAt.IsZero() && now.After(s.lockedAt) {
					delete(loginState, ip)
					removed++
				}
			}
			total := len(loginState)
			loginStateMu.Unlock()
			if removed > 0 {
				logx.Debugf("web: login-state cleanup removed=%d remaining=%d", removed, total)
			}
		}
	}()
}

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// loginAllowed returns false if the IP is currently locked out.
func loginAllowed(ip string) bool {
	loginStateMu.Lock()
	defer loginStateMu.Unlock()
	s, ok := loginState[ip]
	if !ok {
		return true
	}
	if !s.lockedAt.IsZero() && time.Now().Before(s.lockedAt) {
		logx.Warnf("web: login blocked ip=%s locked_until=%s", ip, s.lockedAt.UTC().Format(time.RFC3339))
		return false
	}
	if !s.lockedAt.IsZero() {
		// Lockout expired; reset state.
		delete(loginState, ip)
		logx.Infof("web: login lock expired ip=%s", ip)
	}
	return true
}

func recordLoginFailure(ip string) {
	loginStateMu.Lock()
	defer loginStateMu.Unlock()
	s, ok := loginState[ip]
	if !ok {
		s = &ipLoginState{}
		loginState[ip] = s
	}
	s.failures++
	logx.Warnf("web: login failure recorded ip=%s failures=%d", ip, s.failures)
	if s.failures >= maxLoginFailures {
		s.lockedAt = time.Now().Add(loginLockDuration)
		logx.Warnf("web: login lock activated ip=%s failures=%d duration=%s", ip, s.failures, loginLockDuration)
	}
}

func recordLoginSuccess(ip string) {
	loginStateMu.Lock()
	defer loginStateMu.Unlock()
	_, hadState := loginState[ip]
	delete(loginState, ip)
	logx.Debugf("web: login success reset ip=%s had_state=%v", ip, hadState)
}
