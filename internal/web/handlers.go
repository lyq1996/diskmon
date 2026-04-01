package web

import (
	"crypto/rand"
	"embed"
	"encoding/json"
	"fmt"
	"html/template"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/lyq1996/diskmon/internal/db"
	"github.com/lyq1996/diskmon/internal/service"
)

//go:embed templates/*
var templateFS embed.FS

type handler struct {
	cfg      service.ConfigStore
	db       service.SmartStore
	svc      *service.Service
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
			if err := createSession(w, r, username); err != nil {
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

type apiError struct {
	Code      string `json:"code"`
	Message   string `json:"message"`
	RequestID string `json:"request_id,omitempty"`
}

type apiResponse struct {
	Data  interface{} `json:"data,omitempty"`
	Error *apiError   `json:"error,omitempty"`
}

func requestIDFrom(r *http.Request) string {
	if rid := strings.TrimSpace(r.Header.Get("X-Request-ID")); rid != "" {
		return rid
	}
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return ""
	}
	return fmt.Sprintf("%x", b[:])
}

func writeAPI(w http.ResponseWriter, code int, payload apiResponse) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(payload)
}

func jsonError(w http.ResponseWriter, r *http.Request, message string, code int, errCode string) {
	writeAPI(w, code, apiResponse{
		Error: &apiError{
			Code:      errCode,
			Message:   message,
			RequestID: requestIDFrom(r),
		},
	})
}

func (h *handler) handleAPISettings(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		jsonError(w, r, "method not allowed", http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED")
		return
	}
	if ct := r.Header.Get("Content-Type"); !strings.HasPrefix(strings.ToLower(strings.TrimSpace(ct)), "application/json") {
		jsonError(w, r, "content-type must be application/json", http.StatusUnsupportedMediaType, "INVALID_CONTENT_TYPE")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20) // 1 MiB
	body, err := io.ReadAll(r.Body)
	if err != nil {
		jsonError(w, r, "invalid request body", http.StatusBadRequest, "INVALID_ARGUMENT")
		return
	}
	req, err := service.DecodeSettingsRequest(body)
	if err != nil {
		jsonError(w, r, "invalid JSON", http.StatusBadRequest, "INVALID_ARGUMENT")
		return
	}
	out, svcErr := h.svc.UpdateSettings(req)
	if svcErr != nil {
		jsonError(w, r, svcErr.Message, svcErr.HTTPStatus, svcErr.Code)
		return
	}
	if out.SessionInvalidated {
		invalidateAllSessions()
	}
	writeAPI(w, http.StatusOK, apiResponse{
		Data: map[string]interface{}{
			"status":              "ok",
			"session_invalidated": out.SessionInvalidated,
		},
	})
}

func (h *handler) handleAPISmart(w http.ResponseWriter, r *http.Request) {
	disk := strings.TrimPrefix(r.URL.Path, "/api/smart/")
	if disk == "" {
		jsonError(w, r, "disk not specified", http.StatusBadRequest, "INVALID_ARGUMENT")
		return
	}
	record, err := h.db.GetLatestSmartRecord(disk)
	if err != nil {
		jsonError(w, r, "database error", http.StatusInternalServerError, "INTERNAL")
		return
	}
	if record == nil {
		jsonError(w, r, "no data", http.StatusNotFound, "NOT_FOUND")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Write([]byte(record.RawJSON))
}

func (h *handler) handleAPICollect(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		jsonError(w, r, "method not allowed", http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED")
		return
	}
	h.svc.CollectNow()
	writeAPI(w, http.StatusOK, apiResponse{Data: map[string]string{"status": "collecting"}})
}

// handleAPISmartHistory returns the list of record metadata (id + collected_at)
// for a disk, newest first.  Query params: disk, limit (default 100).
func (h *handler) handleAPISmartHistory(w http.ResponseWriter, r *http.Request) {
	disk := r.URL.Query().Get("disk")
	if disk == "" {
		jsonError(w, r, "disk parameter required", http.StatusBadRequest, "INVALID_ARGUMENT")
		return
	}
	limit := 100
	if l := r.URL.Query().Get("limit"); l != "" {
		if n, err := strconv.Atoi(l); err == nil && n > 0 {
			limit = n
		}
	}
	records, err := h.db.GetSmartRecordsMeta(disk, limit)
	if err != nil {
		jsonError(w, r, "database error", http.StatusInternalServerError, "INTERNAL")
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
	writeAPI(w, http.StatusOK, apiResponse{Data: map[string]interface{}{"records": metas}})
}

// handleAPISmartRecord returns the full raw JSON for a single record by id.
// Query param: id.
func (h *handler) handleAPISmartRecord(w http.ResponseWriter, r *http.Request) {
	idStr := r.URL.Query().Get("id")
	if idStr == "" {
		jsonError(w, r, "id parameter required", http.StatusBadRequest, "INVALID_ARGUMENT")
		return
	}
	id, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil {
		jsonError(w, r, "invalid id", http.StatusBadRequest, "INVALID_ARGUMENT")
		return
	}
	record, err := h.db.GetSmartRecordByID(id)
	if err != nil {
		jsonError(w, r, "database error", http.StatusInternalServerError, "INTERNAL")
		return
	}
	if record == nil {
		jsonError(w, r, "record not found", http.StatusNotFound, "NOT_FOUND")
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
		jsonError(w, r, "disk and path parameters required", http.StatusBadRequest, "INVALID_ARGUMENT")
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
		jsonError(w, r, "database error", http.StatusInternalServerError, "INTERNAL")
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
	writeAPI(w, http.StatusOK, apiResponse{Data: map[string]interface{}{"points": points}})
}
