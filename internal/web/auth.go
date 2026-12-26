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

const (
	sessionCookieName  = "diskmon_session"
	sessionDuration    = 24 * time.Hour
	maxLoginFailures   = 5
	loginLockDuration  = 5 * time.Minute
	loginFailureWindow = 15 * time.Minute
	authCleanupPeriod  = 10 * time.Minute
	maxActiveSessions  = 1024
	maxLoginStateSize  = 4096
)

type sessionData struct {
	Username  string
	ExpiresAt time.Time
}

type ipLoginState struct {
	failures    int
	inFlight    int
	lastFailure time.Time
	lockedAt    time.Time
}

type authManager struct {
	sessionMu sync.RWMutex
	sessions  map[string]sessionData

	loginMu    sync.Mutex
	loginState map[string]*ipLoginState

	trustedProxiesFn func() []string

	stopCh   chan struct{}
	stopOnce sync.Once
	wg       sync.WaitGroup
}

func newAuthManager(trustedProxiesFn ...func() []string) *authManager {
	var fn func() []string
	if len(trustedProxiesFn) > 0 {
		fn = trustedProxiesFn[0]
	}
	m := &authManager{
		sessions:         make(map[string]sessionData),
		loginState:       make(map[string]*ipLoginState),
		trustedProxiesFn: fn,
		stopCh:           make(chan struct{}),
	}
	m.wg.Add(1)
	go m.cleanupLoop()
	return m
}

func (m *authManager) trustedProxies() []string {
	if m != nil && m.trustedProxiesFn != nil {
		return m.trustedProxiesFn()
	}
	return nil
}

func (m *authManager) Close() {
	m.stopOnce.Do(func() {
		close(m.stopCh)
		m.wg.Wait()
	})
}

func (m *authManager) cleanupLoop() {
	defer m.wg.Done()
	ticker := time.NewTicker(authCleanupPeriod)
	defer ticker.Stop()
	for {
		select {
		case <-m.stopCh:
			return
		case now := <-ticker.C:
			m.sweepExpired(now)
		}
	}
}

func (m *authManager) sweepExpired(now time.Time) {
	removedSessions := 0
	m.sessionMu.Lock()
	for token, data := range m.sessions {
		if now.After(data.ExpiresAt) {
			delete(m.sessions, token)
			removedSessions++
		}
	}
	remainingSessions := len(m.sessions)
	m.sessionMu.Unlock()
	if removedSessions > 0 {
		logx.Debugf("web: session cleanup removed=%d remaining=%d", removedSessions, remainingSessions)
	}

	removedLogins := 0
	m.loginMu.Lock()
	for ip, state := range m.loginState {
		if state.inFlight > 0 {
			continue
		}
		lockExpired := !state.lockedAt.IsZero() && now.After(state.lockedAt)
		staleUnLocked := state.lockedAt.IsZero() && !state.lastFailure.IsZero() && now.Sub(state.lastFailure) > loginFailureWindow
		if lockExpired || staleUnLocked {
			delete(m.loginState, ip)
			removedLogins++
		}
	}
	remainingLogins := len(m.loginState)
	m.loginMu.Unlock()
	if removedLogins > 0 {
		logx.Debugf("web: login-state cleanup removed=%d remaining=%d", removedLogins, remainingLogins)
	}
}

func shouldSetSecureCookie(r *http.Request, trusted ...[]string) bool {
	if r == nil {
		return false
	}
	if r.TLS != nil {
		return true
	}
	var proxies []string
	if len(trusted) > 0 {
		proxies = trusted[0]
	}
	if len(proxies) == 0 {
		return false
	}
	remoteIP := net.ParseIP(clientIP(r))
	if remoteIP == nil || !ipMatchesTrusted(remoteIP, proxies) {
		return false
	}
	xfpVals := r.Header.Values("X-Forwarded-Proto")
	for i := len(xfpVals) - 1; i >= 0; i-- {
		parts := strings.Split(xfpVals[i], ",")
		for j := len(parts) - 1; j >= 0; j-- {
			proto := strings.TrimSpace(parts[j])
			if proto != "" {
				return strings.EqualFold(proto, "https")
			}
		}
	}
	return false
}

func (m *authManager) createSession(w http.ResponseWriter, r *http.Request, username string) (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		logx.Errorf("web: createSession random token generation failed user=%q err=%v", username, err)
		return "", errors.New("failed to generate session token")
	}
	token := hex.EncodeToString(b)
	now := time.Now()
	expiresAt := now.Add(sessionDuration)

	m.sessionMu.Lock()
	if r != nil {
		if oldCookie, err := r.Cookie(sessionCookieName); err == nil && oldCookie.Value != "" {
			delete(m.sessions, oldCookie.Value)
		}
	}
	if len(m.sessions) >= maxActiveSessions {
		for tok, s := range m.sessions {
			if now.After(s.ExpiresAt) {
				delete(m.sessions, tok)
			}
		}
		if len(m.sessions) >= maxActiveSessions {
			var oldestTok string
			var oldestExp time.Time
			for tok, s := range m.sessions {
				if oldestTok == "" || s.ExpiresAt.Before(oldestExp) {
					oldestTok = tok
					oldestExp = s.ExpiresAt
				}
			}
			if oldestTok != "" {
				delete(m.sessions, oldestTok)
			}
		}
	}
	m.sessions[token] = sessionData{
		Username:  username,
		ExpiresAt: expiresAt,
	}
	total := len(m.sessions)
	m.sessionMu.Unlock()

	secure := shouldSetSecureCookie(r, m.trustedProxies())
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteStrictMode,
		Expires:  expiresAt,
	})
	logx.Debugf("web: session created user=%q remote=%s secure_cookie=%v active_sessions=%d", username, r.RemoteAddr, secure, total)
	return token, nil
}

func (m *authManager) getSession(r *http.Request) *sessionData {
	cookie, err := r.Cookie(sessionCookieName)
	if err != nil {
		logx.Debugf("web: session missing remote=%s path=%s", r.RemoteAddr, r.URL.Path)
		return nil
	}
	m.sessionMu.RLock()
	data, ok := m.sessions[cookie.Value]
	m.sessionMu.RUnlock()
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

func (m *authManager) invalidateAllSessions() {
	m.sessionMu.Lock()
	before := len(m.sessions)
	m.sessions = make(map[string]sessionData)
	m.sessionMu.Unlock()
	logx.Warnf("web: all sessions invalidated count=%d", before)
}

func (m *authManager) clearSessionCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Secure:   shouldSetSecureCookie(r, m.trustedProxies()),
		SameSite: http.SameSiteStrictMode,
		MaxAge:   -1,
		Expires:  time.Unix(0, 0),
	})
}

func (m *authManager) deleteSession(w http.ResponseWriter, r *http.Request) {
	cookie, err := r.Cookie(sessionCookieName)
	if err == nil {
		m.sessionMu.Lock()
		_, existed := m.sessions[cookie.Value]
		delete(m.sessions, cookie.Value)
		total := len(m.sessions)
		m.sessionMu.Unlock()
		logx.Debugf("web: session deleted existed=%v remote=%s remaining=%d", existed, r.RemoteAddr, total)
	}
	m.clearSessionCookie(w, r)
}

func (m *authManager) requirePageAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if m.getSession(r) == nil {
			logx.Warnf("web: unauthenticated page access redirected remote=%s path=%s", r.RemoteAddr, r.URL.Path)
			http.Redirect(w, r, "/login", http.StatusFound)
			return
		}
		next(w, r)
	}
}

func (m *authManager) requireAPIAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if m.getSession(r) == nil {
			jsonError(w, r, "authentication required", http.StatusUnauthorized, "UNAUTHENTICATED")
			return
		}
		next(w, r)
	}
}

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func clientIPWithTrustedProxies(r *http.Request, trusted []string) string {
	remote := clientIP(r)
	if len(trusted) == 0 {
		return remote
	}
	remoteIP := net.ParseIP(remote)
	if remoteIP == nil || !ipMatchesTrusted(remoteIP, trusted) {
		return remote
	}
	xffVals := r.Header.Values("X-Forwarded-For")
	if len(xffVals) > 0 {
		joined := strings.TrimSpace(strings.Join(xffVals, ","))
		if joined != "" {
			parts := strings.Split(joined, ",")
			for i := len(parts) - 1; i >= 0; i-- {
				candidate := strings.TrimSpace(parts[i])
				ip := net.ParseIP(candidate)
				if ip == nil {
					return remote
				}
				if !ipMatchesTrusted(ip, trusted) {
					return ip.String()
				}
			}
			return remote
		}
	}
	if xri := strings.TrimSpace(r.Header.Get("X-Real-IP")); xri != "" {
		if ip := net.ParseIP(xri); ip != nil {
			return ip.String()
		}
	}
	return remote
}

func ipMatchesTrusted(ip net.IP, trusted []string) bool {
	for _, entry := range trusted {
		trimmed := strings.TrimSpace(entry)
		if trimmed == "" {
			continue
		}
		if strings.Contains(trimmed, "/") {
			if _, cidr, err := net.ParseCIDR(trimmed); err == nil && cidr.Contains(ip) {
				return true
			}
			continue
		}
		if tIP := net.ParseIP(trimmed); tIP != nil && tIP.Equal(ip) {
			return true
		}
	}
	return false
}

func (m *authManager) evictLoginStatesLocked(now time.Time) {
	if len(m.loginState) < maxLoginStateSize {
		return
	}
	for ip, st := range m.loginState {
		if st.inFlight > 0 {
			continue
		}
		if (!st.lockedAt.IsZero() && now.After(st.lockedAt)) ||
			(st.lockedAt.IsZero() && !st.lastFailure.IsZero() && now.Sub(st.lastFailure) > loginFailureWindow) {
			delete(m.loginState, ip)
		}
	}
	if len(m.loginState) < maxLoginStateSize {
		return
	}
	var oldestIP string
	var oldestTime time.Time
	for ip, st := range m.loginState {
		if st.inFlight > 0 || (!st.lockedAt.IsZero() && now.Before(st.lockedAt)) {
			continue
		}
		if oldestIP == "" || st.lastFailure.Before(oldestTime) {
			oldestIP = ip
			oldestTime = st.lastFailure
		}
	}
	if oldestIP != "" {
		delete(m.loginState, oldestIP)
	}
}

func (m *authManager) acquireLoginSlot(ip string) (bool, func()) {
	now := time.Now()
	m.loginMu.Lock()
	s, ok := m.loginState[ip]
	if ok {
		if !s.lockedAt.IsZero() {
			if now.Before(s.lockedAt) {
				m.loginMu.Unlock()
				logx.Warnf("web: login blocked ip=%s locked_until=%s", ip, s.lockedAt.UTC().Format(time.RFC3339))
				return false, func() {}
			}
			if s.inFlight == 0 {
				delete(m.loginState, ip)
				s = nil
				ok = false
			} else {
				s.lockedAt = time.Time{}
				s.failures = 0
			}
		} else if !s.lastFailure.IsZero() && now.Sub(s.lastFailure) > loginFailureWindow && s.inFlight == 0 {
			delete(m.loginState, ip)
			s = nil
			ok = false
		}
	}
	if !ok || s == nil {
		m.evictLoginStatesLocked(now)
		s = &ipLoginState{}
		m.loginState[ip] = s
	}
	if s.failures+s.inFlight >= maxLoginFailures {
		m.loginMu.Unlock()
		logx.Warnf("web: login blocked concurrent/limit ip=%s failures=%d in_flight=%d", ip, s.failures, s.inFlight)
		return false, func() {}
	}
	s.inFlight++
	m.loginMu.Unlock()

	var releaseOnce sync.Once
	return true, func() {
		releaseOnce.Do(func() {
			m.loginMu.Lock()
			if cur, exists := m.loginState[ip]; exists {
				if cur.inFlight > 0 {
					cur.inFlight--
				}
				if cur.inFlight == 0 && cur.failures == 0 && cur.lockedAt.IsZero() {
					delete(m.loginState, ip)
				}
			}
			m.loginMu.Unlock()
		})
	}
}

func (m *authManager) loginAllowed(ip string) bool {
	now := time.Now()
	m.loginMu.Lock()
	defer m.loginMu.Unlock()
	s, ok := m.loginState[ip]
	if !ok {
		return true
	}
	if !s.lockedAt.IsZero() {
		if now.Before(s.lockedAt) {
			logx.Warnf("web: login blocked ip=%s locked_until=%s", ip, s.lockedAt.UTC().Format(time.RFC3339))
			return false
		}
		if s.inFlight == 0 {
			delete(m.loginState, ip)
		}
		logx.Infof("web: login lock expired ip=%s", ip)
		return true
	}
	if !s.lastFailure.IsZero() && now.Sub(s.lastFailure) > loginFailureWindow && s.inFlight == 0 {
		delete(m.loginState, ip)
	}
	return s.failures+s.inFlight < maxLoginFailures
}

func (m *authManager) recordLoginFailure(ip string) {
	now := time.Now()
	m.loginMu.Lock()
	defer m.loginMu.Unlock()
	s, ok := m.loginState[ip]
	if !ok {
		m.evictLoginStatesLocked(now)
		s = &ipLoginState{}
		m.loginState[ip] = s
	} else if !s.lastFailure.IsZero() && now.Sub(s.lastFailure) > loginFailureWindow && s.lockedAt.IsZero() {
		s.failures = 0
	}
	s.failures++
	s.lastFailure = now
	logx.Warnf("web: login failure recorded ip=%s failures=%d", ip, s.failures)
	if s.failures >= maxLoginFailures {
		s.lockedAt = now.Add(loginLockDuration)
		logx.Warnf("web: login lock activated ip=%s failures=%d duration=%s", ip, s.failures, loginLockDuration)
	}
}

func (m *authManager) recordLoginSuccess(ip string) {
	m.loginMu.Lock()
	defer m.loginMu.Unlock()
	if s, ok := m.loginState[ip]; ok {
		if s.inFlight > 0 {
			s.failures = 0
			s.lockedAt = time.Time{}
			s.lastFailure = time.Time{}
		} else {
			delete(m.loginState, ip)
		}
	}
	logx.Debugf("web: login success reset ip=%s", ip)
}
