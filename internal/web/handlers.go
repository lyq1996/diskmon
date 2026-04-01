package web

import (
	"embed"
	"encoding/json"
	"fmt"
	"html/template"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode"

	"golang.org/x/crypto/bcrypt"

	"github.com/lyq1996/diskmon/internal/config"
	"github.com/lyq1996/diskmon/internal/db"
	"github.com/lyq1996/diskmon/internal/smart"
)

//go:embed templates/*
var templateFS embed.FS

type handler struct {
	cfg       *config.Config
	db        *db.DB
	collector *smart.Collector
	templates map[string]*template.Template
}

func initTemplates() (map[string]*template.Template, error) {
	names := []string{"login.html", "dashboard.html", "settings.html"}
	tmpls := make(map[string]*template.Template, len(names))
	for _, name := range names {
		t, err := template.ParseFS(templateFS, "templates/"+name)
		if err != nil {
			return nil, fmt.Errorf("parse template %s: %w", name, err)
		}
		tmpls[name] = t
	}
	return tmpls, nil
}

func (h *handler) tmpl(name string) (*template.Template, error) {
	t, ok := h.templates[name]
	if !ok {
		return nil, fmt.Errorf("template %q not found", name)
	}
	return t, nil
}

func (h *handler) handleLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		ip := clientIP(r)
		if !loginAllowed(ip) {
			t, err := h.tmpl("login.html")
			if err != nil {
				http.Error(w, "template error", http.StatusInternalServerError)
				return
			}
			if err := t.Execute(w, map[string]interface{}{"Error": "Too many failed attempts. Please try again later."}); err != nil {
				log.Printf("template execute error: %v", err)
			}
			return
		}

		username := r.FormValue("username")
		password := r.FormValue("password")
		auth := h.cfg.GetAuth()
		if username == auth.Username && bcrypt.CompareHashAndPassword([]byte(auth.PasswordHash), []byte(password)) == nil {
			recordLoginSuccess(ip)
			if err := createSession(w, username); err != nil {
				log.Printf("failed to create session: %v", err)
				http.Error(w, "internal server error", http.StatusInternalServerError)
				return
			}
			http.Redirect(w, r, "/", http.StatusFound)
			return
		}
		recordLoginFailure(ip)
		t, err := h.tmpl("login.html")
		if err != nil {
			http.Error(w, "template error", http.StatusInternalServerError)
			return
		}
		if err := t.Execute(w, map[string]interface{}{"Error": "Invalid username or password"}); err != nil {
			log.Printf("template execute error: %v", err)
		}
		return
	}
	t, err := h.tmpl("login.html")
	if err != nil {
		http.Error(w, "template error", http.StatusInternalServerError)
		return
	}
	if err := t.Execute(w, nil); err != nil {
		log.Printf("template execute error: %v", err)
	}
}

func (h *handler) handleLogout(w http.ResponseWriter, r *http.Request) {
	deleteSession(w, r)
	http.Redirect(w, r, "/login", http.StatusFound)
}

type diskInfo struct {
	Disk        string
	Model       string
	Capacity    string
	Temperature string
	Health      string
	SmartStatus string
	LastUpdated string
}

func parseSMARTData(record *db.SmartRecord) diskInfo {
	info := diskInfo{Disk: record.Disk}
	info.LastUpdated = record.CollectedAt.Format(time.RFC3339)

	var data map[string]interface{}
	if err := json.Unmarshal([]byte(record.RawJSON), &data); err != nil {
		return info
	}

	if model, ok := data["model_name"].(string); ok {
		info.Model = model
	}

	if userCap, ok := data["user_capacity"].(map[string]interface{}); ok {
		if bytes, ok := userCap["bytes"].(float64); ok {
			info.Capacity = fmt.Sprintf("%.0f GB", bytes/1e9)
		}
	}

	if temp, ok := data["temperature"].(map[string]interface{}); ok {
		if current, ok := temp["current"].(float64); ok {
			info.Temperature = fmt.Sprintf("%.0f°C", current)
		}
	}

	if smartStatus, ok := data["smart_status"].(map[string]interface{}); ok {
		if passed, ok := smartStatus["passed"].(bool); ok {
			if passed {
				info.SmartStatus = "PASSED"
				info.Health = "Good"
			} else {
				info.SmartStatus = "FAILED"
				info.Health = "Warning"
			}
		}
	}

	return info
}

func (h *handler) handleDashboard(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}

	entries := h.cfg.GetDiskEntries()

	var diskInfos []diskInfo
	for _, entry := range entries {
		record, err := h.db.GetLatestSmartRecord(entry.Path)
		if err != nil {
			log.Printf("failed to get SMART record for %s: %v", entry.Path, err)
			diskInfos = append(diskInfos, diskInfo{Disk: entry.Path})
			continue
		}
		if record == nil {
			diskInfos = append(diskInfos, diskInfo{Disk: entry.Path})
			continue
		}
		diskInfos = append(diskInfos, parseSMARTData(record))
	}

	t, err := h.tmpl("dashboard.html")
	if err != nil {
		http.Error(w, "template error", http.StatusInternalServerError)
		return
	}
	if err := t.Execute(w, map[string]interface{}{
		"Disks": diskInfos,
	}); err != nil {
		log.Printf("template execute error: %v", err)
	}
}

func (h *handler) handleSettings(w http.ResponseWriter, r *http.Request) {
	t, err := h.tmpl("settings.html")
	if err != nil {
		http.Error(w, "template error", http.StatusInternalServerError)
		return
	}
	if err := t.Execute(w, map[string]interface{}{
		"Disks":          h.cfg.GetDiskEntries(),
		"Interval":       h.cfg.GetInterval(),
		"Port":           h.cfg.GetPort(),
		"Username":       h.cfg.GetAuth().Username,
		"RetentionCount": h.cfg.GetRetentionCount(),
		"WebhookURL":     h.cfg.GetNotify().WebhookURL,
	}); err != nil {
		log.Printf("template execute error: %v", err)
	}
}

// jsonError writes a JSON {"error": message} response with the given HTTP status.
func jsonError(w http.ResponseWriter, message string, code int) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(map[string]string{"error": message})
}

// isValidDiskPath checks that a device path is an absolute path with no
// whitespace or shell-dangerous characters.
func isValidDiskPath(p string) bool {
	if len(p) < 2 || len(p) > 256 || p[0] != '/' {
		return false
	}
	for _, r := range p {
		if unicode.IsSpace(r) || strings.ContainsRune(";|&><`$", r) {
			return false
		}
	}
	return true
}

// isValidDiskType checks that the smartctl device type contains only safe
// characters (letters, digits, commas, hyphens, plus signs, slashes) and is
// within a sane length.  The slash is needed for types such as areca,N/E.
func isValidDiskType(t string) bool {
	if len(t) == 0 || len(t) > 32 {
		return false
	}
	for _, r := range t {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != ',' && r != '-' && r != '+' && r != '/' {
			return false
		}
	}
	return true
}


type settingsRequest struct {
	// Config fields
	Disks          []config.DiskEntry `json:"disks"`
	Interval       int                `json:"interval"`
	Port           int                `json:"port"`
	RetentionCount int                `json:"retention_count"`
	WebhookURL     string             `json:"webhook_url"`
	// Account fields (account update only happens when CurrentPassword is provided)
	Username        string `json:"username"`
	CurrentPassword string `json:"current_password"`
	NewPassword     string `json:"new_password"`
}

func (h *handler) handleAPISettings(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req settingsRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonError(w, "invalid JSON", http.StatusBadRequest)
		return
	}

	// --- Validate config fields ---
	if req.Interval < 60 || req.Interval > 365*24*3600 {
		jsonError(w, "interval must be between 60 and 31536000 seconds", http.StatusBadRequest)
		return
	}
	if req.RetentionCount < 10 || req.RetentionCount > 100000 {
		jsonError(w, "retention_count must be between 10 and 100000", http.StatusBadRequest)
		return
	}
	if req.Port < 1 || req.Port > 65535 {
		jsonError(w, "port must be between 1 and 65535", http.StatusBadRequest)
		return
	}
	for _, d := range req.Disks {
		if !isValidDiskPath(d.Path) {
			jsonError(w, fmt.Sprintf("invalid disk path: %q", d.Path), http.StatusBadRequest)
			return
		}
		if d.Type != "" && !isValidDiskType(d.Type) {
			jsonError(w, fmt.Sprintf("invalid disk type: %q", d.Type), http.StatusBadRequest)
			return
		}
	}

	// --- Optionally validate and apply account update ---
	sessionInvalidated := false
	if req.CurrentPassword != "" {
		auth := h.cfg.GetAuth()
		if bcrypt.CompareHashAndPassword([]byte(auth.PasswordHash), []byte(req.CurrentPassword)) != nil {
			jsonError(w, "current password is incorrect", http.StatusUnauthorized)
			return
		}

		newUsername := req.Username
		if newUsername == "" {
			newUsername = auth.Username
		}
		if len(newUsername) < 1 || len(newUsername) > 64 {
			jsonError(w, "username must be between 1 and 64 characters", http.StatusBadRequest)
			return
		}
		for _, ch := range newUsername {
			if unicode.IsControl(ch) {
				jsonError(w, "username contains invalid characters", http.StatusBadRequest)
				return
			}
		}

		newAuth := auth
		newAuth.Username = newUsername
		if req.NewPassword != "" {
			if len(req.NewPassword) < 8 {
				jsonError(w, "new password must be at least 8 characters", http.StatusBadRequest)
				return
			}
			hash, err := bcrypt.GenerateFromPassword([]byte(req.NewPassword), bcrypt.DefaultCost)
			if err != nil {
				log.Printf("failed to hash password: %v", err)
				jsonError(w, "internal server error", http.StatusInternalServerError)
				return
			}
			newAuth.PasswordHash = string(hash)
			sessionInvalidated = true
		} else if newAuth.Username != auth.Username {
			sessionInvalidated = true
		}
		h.cfg.SetAuth(newAuth)
	}

	// --- Apply config changes ---
	oldInterval := h.cfg.GetInterval()
	var newDisks []config.DiskEntry
	if req.Disks != nil {
		oldPaths := make(map[string]bool)
		for _, e := range h.cfg.GetDiskEntries() {
			oldPaths[e.Path] = true
		}
		for _, e := range req.Disks {
			if !oldPaths[e.Path] {
				newDisks = append(newDisks, e)
			}
		}
		h.cfg.SetDiskEntries(req.Disks)
	}
	h.cfg.SetInterval(req.Interval)
	h.cfg.SetPort(req.Port)
	h.cfg.SetRetentionCount(req.RetentionCount)

	if err := h.cfg.Save(); err != nil {
		log.Printf("failed to save config: %v", err)
		jsonError(w, "failed to save config", http.StatusInternalServerError)
		return
	}

	// Reset collector timer when interval changed.
	if req.Interval != oldInterval {
		h.collector.Reconfigure()
	}
	// Trigger immediate collection for newly added disks.
	for _, e := range newDisks {
		h.collector.CollectDiskAsync(e)
	}
	// Invalidate sessions if credentials changed.
	if sessionInvalidated {
		invalidateAllSessions()
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"status":              "ok",
		"session_invalidated": sessionInvalidated,
	})
}

func (h *handler) handleAPISmart(w http.ResponseWriter, r *http.Request) {
	disk := strings.TrimPrefix(r.URL.Path, "/api/smart/")
	if disk == "" {
		http.Error(w, "disk not specified", http.StatusBadRequest)
		return
	}
	record, err := h.db.GetLatestSmartRecord(disk)
	if err != nil {
		http.Error(w, "database error", http.StatusInternalServerError)
		return
	}
	if record == nil {
		http.Error(w, "no data", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Write([]byte(record.RawJSON))
}

func (h *handler) handleAPICollect(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	h.collector.CollectNow()
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{"status": "collecting"})
}

type accountRequest struct {
	Username        string `json:"username"`
	CurrentPassword string `json:"current_password"`
	NewPassword     string `json:"new_password"`
}

func (h *handler) handleAPIAccount(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req accountRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid JSON", http.StatusBadRequest)
		return
	}

	auth := h.cfg.GetAuth()
	if bcrypt.CompareHashAndPassword([]byte(auth.PasswordHash), []byte(req.CurrentPassword)) != nil {
		http.Error(w, "current password is incorrect", http.StatusUnauthorized)
		return
	}

	newAuth := auth
	if req.Username != "" {
		newAuth.Username = req.Username
	}
	if req.NewPassword != "" {
		hash, err := bcrypt.GenerateFromPassword([]byte(req.NewPassword), bcrypt.DefaultCost)
		if err != nil {
			log.Printf("failed to hash password: %v", err)
			http.Error(w, "internal server error", http.StatusInternalServerError)
			return
		}
		newAuth.PasswordHash = string(hash)
	}

	h.cfg.SetAuth(newAuth)
	if err := h.cfg.Save(); err != nil {
		log.Printf("failed to save config: %v", err)
		http.Error(w, "failed to save config", http.StatusInternalServerError)
		return
	}
	// Invalidate all sessions so the user must re-login with new credentials (1.2)
	invalidateAllSessions()
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
}

// handleAPISmartHistory returns the list of record metadata (id + collected_at)
// for a disk, newest first.  Query params: disk, limit (default 100).
func (h *handler) handleAPISmartHistory(w http.ResponseWriter, r *http.Request) {
	disk := r.URL.Query().Get("disk")
	if disk == "" {
		http.Error(w, "disk parameter required", http.StatusBadRequest)
		return
	}
	limit := 100
	if l := r.URL.Query().Get("limit"); l != "" {
		if n, err := strconv.Atoi(l); err == nil && n > 0 {
			limit = n
		}
	}
	records, err := h.db.GetSmartRecords(disk, limit)
	if err != nil {
		http.Error(w, "database error", http.StatusInternalServerError)
		return
	}
	type recordMeta struct {
		ID          int64  `json:"id"`
		CollectedAt string `json:"collected_at"`
	}
	metas := make([]recordMeta, 0, len(records))
	for _, rec := range records {
		metas = append(metas, recordMeta{
			ID:          rec.ID,
			CollectedAt: rec.CollectedAt.Format(time.RFC3339),
		})
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{"records": metas})
}

// handleAPISmartRecord returns the full raw JSON for a single record by id.
// Query param: id.
func (h *handler) handleAPISmartRecord(w http.ResponseWriter, r *http.Request) {
	idStr := r.URL.Query().Get("id")
	if idStr == "" {
		http.Error(w, "id parameter required", http.StatusBadRequest)
		return
	}
	id, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil {
		http.Error(w, "invalid id", http.StatusBadRequest)
		return
	}
	record, err := h.db.GetSmartRecordByID(id)
	if err != nil {
		http.Error(w, "database error", http.StatusInternalServerError)
		return
	}
	if record == nil {
		http.Error(w, "record not found", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Write([]byte(record.RawJSON))
}

// extractValueByPath traverses a decoded JSON value using a dot-separated path.
// Array indices are expressed as numeric segments, e.g. "ata_smart_attributes.table.0.raw.value".
func extractValueByPath(data interface{}, path string) (interface{}, bool) {
	if path == "" {
		return data, true
	}
	dotIdx := strings.Index(path, ".")
	var key, rest string
	if dotIdx < 0 {
		key = path
	} else {
		key = path[:dotIdx]
		rest = path[dotIdx+1:]
	}
	switch v := data.(type) {
	case map[string]interface{}:
		val, ok := v[key]
		if !ok {
			return nil, false
		}
		if rest == "" {
			return val, true
		}
		return extractValueByPath(val, rest)
	case []interface{}:
		idx, err := strconv.Atoi(key)
		if err != nil || idx < 0 || idx >= len(v) {
			return nil, false
		}
		if rest == "" {
			return v[idx], true
		}
		return extractValueByPath(v[idx], rest)
	}
	return nil, false
}

// handleAPISmartTrend returns chronological time-series values for a specific
// JSON path across all history records of a disk.
// Query params: disk, path (dot-separated), limit (default 100).
func (h *handler) handleAPISmartTrend(w http.ResponseWriter, r *http.Request) {
	disk := r.URL.Query().Get("disk")
	path := r.URL.Query().Get("path")
	if disk == "" || path == "" {
		http.Error(w, "disk and path parameters required", http.StatusBadRequest)
		return
	}
	limit := 100
	if l := r.URL.Query().Get("limit"); l != "" {
		if n, err := strconv.Atoi(l); err == nil && n > 0 {
			limit = n
		}
	}
	records, err := h.db.GetSmartRecords(disk, limit)
	if err != nil {
		http.Error(w, "database error", http.StatusInternalServerError)
		return
	}
	type trendPoint struct {
		CollectedAt string  `json:"collected_at"`
		Value       float64 `json:"value"`
	}
	points := make([]trendPoint, 0)
	// records are newest-first; reverse to chronological order for chart
	for i := len(records) - 1; i >= 0; i-- {
		rec := records[i]
		var parsed interface{}
		if err := json.Unmarshal([]byte(rec.RawJSON), &parsed); err != nil {
			continue
		}
		val, ok := extractValueByPath(parsed, path)
		if !ok {
			continue
		}
		fval, ok := val.(float64)
		if !ok {
			continue
		}
		points = append(points, trendPoint{
			CollectedAt: rec.CollectedAt.Format(time.RFC3339),
			Value:       fval,
		})
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{"points": points})
}
