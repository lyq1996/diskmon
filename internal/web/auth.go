package web

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net/http"
	"sync"
	"time"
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
			sessionStoreMu.Lock()
			for token, data := range sessionStore {
				if now.After(data.ExpiresAt) {
					delete(sessionStore, token)
				}
			}
			sessionStoreMu.Unlock()
		}
	}()
}

func createSession(w http.ResponseWriter, username string) error {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return errors.New("failed to generate session token")
	}
	token := hex.EncodeToString(b)

	sessionStoreMu.Lock()
	sessionStore[token] = sessionData{
		Username:  username,
		ExpiresAt: time.Now().Add(sessionDuration),
	}
	sessionStoreMu.Unlock()

	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteStrictMode,
		Expires:  time.Now().Add(sessionDuration),
	})
	return nil
}

func getSession(r *http.Request) *sessionData {
	cookie, err := r.Cookie(sessionCookieName)
	if err != nil {
		return nil
	}
	sessionStoreMu.RLock()
	data, ok := sessionStore[cookie.Value]
	sessionStoreMu.RUnlock()
	if !ok || time.Now().After(data.ExpiresAt) {
		return nil
	}
	return &data
}

func invalidateAllSessions() {
	sessionStoreMu.Lock()
	sessionStore = make(map[string]sessionData)
	sessionStoreMu.Unlock()
}

func deleteSession(w http.ResponseWriter, r *http.Request) {
	cookie, err := r.Cookie(sessionCookieName)
	if err == nil {
		sessionStoreMu.Lock()
		delete(sessionStore, cookie.Value)
		sessionStoreMu.Unlock()
	}
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteStrictMode,
		MaxAge:   -1,
		Expires:  time.Unix(0, 0),
	})
}

func requireAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if getSession(r) == nil {
			http.Redirect(w, r, "/login", http.StatusFound)
			return
		}
		next(w, r)
	}
}
