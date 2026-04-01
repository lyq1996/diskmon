package web

import (
	"crypto/rand"
	"encoding/hex"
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

func createSession(w http.ResponseWriter, username string) {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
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
		Expires:  time.Now().Add(sessionDuration),
	})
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

func deleteSession(w http.ResponseWriter, r *http.Request) {
	cookie, err := r.Cookie(sessionCookieName)
	if err == nil {
		sessionStoreMu.Lock()
		delete(sessionStore, cookie.Value)
		sessionStoreMu.Unlock()
	}
	http.SetCookie(w, &http.Cookie{
		Name:    sessionCookieName,
		Value:   "",
		Path:    "/",
		MaxAge:  -1,
		Expires: time.Unix(0, 0),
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
