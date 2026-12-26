package web

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"fmt"
	"html/template"
	"io/fs"
	"mime"
	"net/http"
	"sort"
	"strings"

	"github.com/lyq1996/diskmon/internal/logx"
	"github.com/lyq1996/diskmon/internal/service"
)

const maxLoginBodyBytes = 8192

//go:embed templates/*
var templateFS embed.FS

//go:embed assets/*
var assetsFS embed.FS

type handler struct {
	svc       *service.Service
	auth      *authManager
	templates map[string]*template.Template
}

func computeAssetVersion() string {
	var paths []string
	err := fs.WalkDir(assetsFS, "assets", func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if !d.IsDir() {
			paths = append(paths, p)
		}
		return nil
	})
	if err != nil {
		return "0"
	}
	sort.Strings(paths)
	h := sha256.New()
	for _, p := range paths {
		_, _ = h.Write([]byte(p))
		_, _ = h.Write([]byte{0})
		data, err := assetsFS.ReadFile(p)
		if err != nil {
			return "0"
		}
		_, _ = h.Write(data)
		_, _ = h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))[:12]
}

func initTemplates() (map[string]*template.Template, error) {
	assetVer := computeAssetVersion()
	funcs := template.FuncMap{
		"asset": func(name string) string {
			return "/static/" + name + "?v=" + assetVer
		},
	}
	names := []string{"login.html", "dashboard.html", "settings.html"}
	tmpls := make(map[string]*template.Template, len(names))
	for _, name := range names {
		t, err := template.New(name).Funcs(funcs).ParseFS(templateFS, "templates/"+name)
		if err != nil {
			return nil, fmt.Errorf("parse template %s: %w", name, err)
		}
		tmpls[name] = t
	}
	return tmpls, nil
}

func (h *handler) renderTemplate(w http.ResponseWriter, status int, name string, data interface{}) {
	t, ok := h.templates[name]
	if !ok {
		logx.Errorf("web: template not found name=%s", name)
		http.Error(w, "template error", http.StatusInternalServerError)
		return
	}
	var buf bytes.Buffer
	if err := t.Execute(&buf, data); err != nil {
		logx.Errorf("web: template execute error template=%s err=%v", name, err)
		http.Error(w, "template error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write(buf.Bytes())
}

func (h *handler) handleLogin(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		if h.auth.getSession(r) != nil {
			http.Redirect(w, r, "/", http.StatusFound)
			return
		}
		h.renderTemplate(w, http.StatusOK, "login.html", nil)
	case http.MethodPost:
		logx.Debugf("web: login submit remote=%s", r.RemoteAddr)
		ip := clientIPWithTrustedProxies(r, h.svc.GetTrustedProxies())
		allowed, releaseSlot := h.auth.acquireLoginSlot(ip)
		if !allowed {
			h.renderTemplate(w, http.StatusTooManyRequests, "login.html", map[string]interface{}{
				"Error": "Too many failed attempts. Please try again later.",
			})
			return
		}
		defer releaseSlot()

		if ct := strings.TrimSpace(r.Header.Get("Content-Type")); ct != "" {
			mediaType, _, err := mime.ParseMediaType(ct)
			if err != nil || !strings.EqualFold(mediaType, "application/x-www-form-urlencoded") {
				http.Error(w, "unsupported content type", http.StatusUnsupportedMediaType)
				return
			}
		}
		r.Body = http.MaxBytesReader(w, r.Body, maxLoginBodyBytes)
		if err := r.ParseForm(); err != nil {
			http.Error(w, "invalid login form", http.StatusBadRequest)
			return
		}
		username := r.PostFormValue("username")
		password := r.PostFormValue("password")
		if h.svc.Authenticate(username, password) {
			h.auth.recordLoginSuccess(ip)
			if _, err := h.auth.createSession(w, r, username); err != nil {
				logx.Errorf("web: create session failed user=%q remote=%s err=%v", username, r.RemoteAddr, err)
				http.Error(w, "internal server error", http.StatusInternalServerError)
				return
			}
			logx.Infof("web: login success user=%q remote=%s", username, r.RemoteAddr)
			http.Redirect(w, r, "/", http.StatusFound)
			return
		}
		h.auth.recordLoginFailure(ip)
		logx.Warnf("web: login failed user=%q remote=%s", username, r.RemoteAddr)
		h.renderTemplate(w, http.StatusUnauthorized, "login.html", map[string]interface{}{
			"Error":    "Invalid username or password",
			"Username": username,
		})
	default:
		w.Header().Set("Allow", "GET, POST")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (h *handler) handleLogout(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	logx.Infof("web: logout remote=%s", r.RemoteAddr)
	h.auth.deleteSession(w, r)
	http.Redirect(w, r, "/login", http.StatusFound)
}

func (h *handler) handleDashboard(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	overview := h.svc.GetDashboardOverview()
	h.renderTemplate(w, http.StatusOK, "dashboard.html", map[string]interface{}{
		"Disks":   overview.Disks,
		"Summary": overview.Summary,
	})
}

func (h *handler) handleSettings(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	view := h.svc.GetSettingsView()
	h.renderTemplate(w, http.StatusOK, "settings.html", view)
}
