package web

import (
	"crypto/rand"
	"embed"
	"encoding/json"
	"fmt"
	"html/template"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/lyq1996/diskmon/internal/config"
	"github.com/lyq1996/diskmon/internal/db"
	"github.com/lyq1996/diskmon/internal/logx"
	"github.com/lyq1996/diskmon/internal/service"
)

//go:embed templates/*
var templateFS embed.FS

//go:embed assets/*
var assetsFS embed.FS

type handler struct {
	cfg       service.ConfigStore
	svc       *service.Service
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
		logx.Debugf("web: login submit remote=%s", r.RemoteAddr)
		ip := clientIP(r)
		if !loginAllowed(ip) {
			t, err := h.tmpl("login.html")
			if err != nil {
				http.Error(w, "template error", http.StatusInternalServerError)
				return
			}
			if err := t.Execute(w, map[string]interface{}{"Error": "Too many failed attempts. Please try again later."}); err != nil {
				logx.Errorf("web: template execute error template=login.html err=%v", err)
			}
			return
		}

		username := r.FormValue("username")
		password := r.FormValue("password")
		auth := h.cfg.GetAuth()
		if username == auth.Username && bcrypt.CompareHashAndPassword([]byte(auth.PasswordHash), []byte(password)) == nil {
			recordLoginSuccess(ip)
			if err := createSession(w, r, username); err != nil {
				logx.Errorf("web: create session failed user=%s remote=%s err=%v", username, r.RemoteAddr, err)
				http.Error(w, "internal server error", http.StatusInternalServerError)
				return
			}
			logx.Infof("web: login success user=%s remote=%s", username, r.RemoteAddr)
			http.Redirect(w, r, "/", http.StatusFound)
			return
		}
		recordLoginFailure(ip)
		logx.Warnf("web: login failed user=%s remote=%s", username, r.RemoteAddr)
		t, err := h.tmpl("login.html")
		if err != nil {
			http.Error(w, "template error", http.StatusInternalServerError)
			return
		}
		if err := t.Execute(w, map[string]interface{}{"Error": "Invalid username or password"}); err != nil {
			logx.Errorf("web: template execute error template=login.html err=%v", err)
		}
		return
	}
	t, err := h.tmpl("login.html")
	if err != nil {
		http.Error(w, "template error", http.StatusInternalServerError)
		return
	}
	if err := t.Execute(w, nil); err != nil {
		logx.Errorf("web: template execute error template=login.html err=%v", err)
	}
}

func (h *handler) handleLogout(w http.ResponseWriter, r *http.Request) {
	logx.Infof("web: logout remote=%s", r.RemoteAddr)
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
		record, err := h.svc.GetLatestSmartRecordModel(entry.Path)
		if err != nil {
			logx.Warnf("web: dashboard smart record unavailable disk=%s err=%v", entry.Path, err)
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
		logx.Errorf("web: template execute error template=dashboard.html err=%v", err)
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
		"Host":           h.cfg.GetHost(),
		"LogPath":        h.cfg.GetLogPath(),
		"SmartReport":    h.cfg.GetSmartReport(),
		"Username":       h.cfg.GetAuth().Username,
		"RetentionCount": h.cfg.GetRetentionCount(),
		"NotifyChannels": h.cfg.GetNotify().Channels,
	}); err != nil {
		logx.Errorf("web: template execute error template=settings.html err=%v", err)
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
	rid := fmt.Sprintf("%x", b[:])
	r.Header.Set("X-Request-ID", rid)
	return rid
}

func writeAPI(w http.ResponseWriter, code int, payload apiResponse) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(payload)
}

func jsonError(w http.ResponseWriter, r *http.Request, message string, code int, errCode string) {
	rid := requestIDFrom(r)
	logx.Warnf("web: api error request_id=%s method=%s path=%s code=%s status=%d message=%q", rid, r.Method, r.URL.Path, errCode, code, message)
	writeAPI(w, code, apiResponse{
		Error: &apiError{
			Code:      errCode,
			Message:   message,
			RequestID: rid,
		},
	})
}

func (h *handler) handleAPISettings(w http.ResponseWriter, r *http.Request) {
	rid := requestIDFrom(r)
	logx.Infof("web: /api/settings start request_id=%s method=%s remote=%s", rid, r.Method, r.RemoteAddr)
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
		logx.Warnf("web: /api/settings decode failed request_id=%s err=%v", rid, err)
		jsonError(w, r, "invalid JSON", http.StatusBadRequest, "INVALID_ARGUMENT")
		return
	}
	logPath := "<nil>"
	if req.LoggingPath != nil {
		logPath = strings.TrimSpace(*req.LoggingPath)
	}
	logx.Debugf("web: /api/settings parsed request_id=%s disks=%d notify_channels=%d logging_path=%s", rid, len(req.Disks), len(req.NotifyChannels), logPath)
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
	logx.Infof("web: /api/settings done request_id=%s session_invalidated=%v", rid, out.SessionInvalidated)
}

func (h *handler) handleAPISmart(w http.ResponseWriter, r *http.Request) {
	disk := strings.TrimPrefix(r.URL.Path, "/api/smart/")
	logx.Debugf("web: /api/smart start disk=%s", disk)
	raw, svcErr := h.svc.GetLatestSmartRecordRaw(disk)
	if svcErr != nil {
		jsonError(w, r, svcErr.Message, svcErr.HTTPStatus, svcErr.Code)
		return
	}
	writeAPI(w, http.StatusOK, apiResponse{
		Data: map[string]interface{}{
			"record": json.RawMessage(raw),
		},
	})
	logx.Debugf("web: /api/smart done disk=%s", disk)
}

func (h *handler) handleAPICollect(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		jsonError(w, r, "method not allowed", http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED")
		return
	}
	logx.Infof("web: /api/collect start remote=%s", r.RemoteAddr)
	h.svc.CollectNow()
	writeAPI(w, http.StatusOK, apiResponse{Data: map[string]string{"status": "collecting"}})
	logx.Infof("web: /api/collect done remote=%s", r.RemoteAddr)
}

func (h *handler) handleAPIReportSendNow(w http.ResponseWriter, r *http.Request) {
	rid := requestIDFrom(r)
	logx.Infof("web: /api/report/send-now start request_id=%s method=%s remote=%s", rid, r.Method, r.RemoteAddr)
	if r.Method != http.MethodPost {
		jsonError(w, r, "method not allowed", http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED")
		return
	}
	if svcErr := h.svc.SendSmartReportNow(); svcErr != nil {
		jsonError(w, r, svcErr.Message, svcErr.HTTPStatus, svcErr.Code)
		return
	}
	writeAPI(w, http.StatusOK, apiResponse{Data: map[string]string{"status": "queued"}})
	logx.Infof("web: /api/report/send-now done request_id=%s", rid)
}

func (h *handler) handleAPIReportStatus(w http.ResponseWriter, r *http.Request) {
	rid := requestIDFrom(r)
	logx.Debugf("web: /api/report/status start request_id=%s method=%s remote=%s", rid, r.Method, r.RemoteAddr)
	if r.Method != http.MethodGet {
		jsonError(w, r, "method not allowed", http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED")
		return
	}
	status := h.svc.GetSmartReportStatus()
	writeAPI(w, http.StatusOK, apiResponse{Data: map[string]interface{}{"status": status}})
	logx.Debugf("web: /api/report/status done request_id=%s last_status=%s", rid, status.LastStatus)
}

type notifyTestRequest struct {
	Channel config.NotifyChannel `json:"channel"`
}

func (h *handler) handleAPINotifyTest(w http.ResponseWriter, r *http.Request) {
	rid := requestIDFrom(r)
	logx.Infof("web: /api/notify/test start request_id=%s method=%s remote=%s", rid, r.Method, r.RemoteAddr)
	if r.Method != http.MethodPost {
		jsonError(w, r, "method not allowed", http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED")
		return
	}
	if ct := r.Header.Get("Content-Type"); !strings.HasPrefix(strings.ToLower(strings.TrimSpace(ct)), "application/json") {
		jsonError(w, r, "content-type must be application/json", http.StatusUnsupportedMediaType, "INVALID_CONTENT_TYPE")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var req notifyTestRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		logx.Warnf("web: /api/notify/test decode failed request_id=%s err=%v", rid, err)
		jsonError(w, r, "invalid JSON", http.StatusBadRequest, "INVALID_ARGUMENT")
		return
	}
	logx.Debugf("web: /api/notify/test parsed request_id=%s channel_id=%s channel_type=%s enabled=%v", rid, req.Channel.ID, req.Channel.Type, req.Channel.Enabled)
	svcErr := h.svc.TestNotifyChannel(req.Channel)
	if svcErr != nil {
		jsonError(w, r, svcErr.Message, svcErr.HTTPStatus, svcErr.Code)
		return
	}
	writeAPI(w, http.StatusOK, apiResponse{Data: map[string]string{"status": "sent"}})
	logx.Infof("web: /api/notify/test done request_id=%s channel_id=%s channel_type=%s", rid, req.Channel.ID, req.Channel.Type)
}

// handleAPISmartHistory returns the list of record metadata (id + collected_at)
// for a disk, newest first.  Query params: disk, limit (default 100).
func (h *handler) handleAPISmartHistory(w http.ResponseWriter, r *http.Request) {
	disk := r.URL.Query().Get("disk")
	logx.Debugf("web: /api/smart/history start disk=%s", disk)
	limit := 100
	if l := r.URL.Query().Get("limit"); l != "" {
		if n, err := strconv.Atoi(l); err == nil && n > 0 {
			limit = n
		}
	}
	records, svcErr := h.svc.GetSmartHistory(disk, limit)
	if svcErr != nil {
		jsonError(w, r, svcErr.Message, svcErr.HTTPStatus, svcErr.Code)
		return
	}
	writeAPI(w, http.StatusOK, apiResponse{
		Data: map[string]interface{}{
			"records": records,
		},
	})
	logx.Debugf("web: /api/smart/history done disk=%s records=%d", disk, len(records))
}

// handleAPISmartRecord returns the full raw JSON for a single record by id.
// Query param: id.
func (h *handler) handleAPISmartRecord(w http.ResponseWriter, r *http.Request) {
	idStr := r.URL.Query().Get("id")
	logx.Debugf("web: /api/smart/record start id=%s", idStr)
	if idStr == "" {
		jsonError(w, r, "id parameter required", http.StatusBadRequest, "INVALID_ARGUMENT")
		return
	}
	id, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil {
		jsonError(w, r, "invalid id", http.StatusBadRequest, "INVALID_ARGUMENT")
		return
	}
	raw, svcErr := h.svc.GetSmartRecordRawByID(id)
	if svcErr != nil {
		jsonError(w, r, svcErr.Message, svcErr.HTTPStatus, svcErr.Code)
		return
	}
	writeAPI(w, http.StatusOK, apiResponse{
		Data: map[string]interface{}{
			"record": json.RawMessage(raw),
		},
	})
	logx.Debugf("web: /api/smart/record done id=%d", id)
}

// handleAPISmartTrend returns chronological time-series values for a specific
// JSON path across all history records of a disk.
// Query params: disk, path (dot-separated), limit (default 100).
func (h *handler) handleAPISmartTrend(w http.ResponseWriter, r *http.Request) {
	disk := r.URL.Query().Get("disk")
	path := r.URL.Query().Get("path")
	logx.Debugf("web: /api/smart/trend start disk=%s path=%s", disk, path)
	limit := 100
	if l := r.URL.Query().Get("limit"); l != "" {
		if n, err := strconv.Atoi(l); err == nil && n > 0 {
			limit = n
		}
	}
	result, svcErr := h.svc.GetSmartTrend(disk, path, limit)
	if svcErr != nil {
		jsonError(w, r, svcErr.Message, svcErr.HTTPStatus, svcErr.Code)
		return
	}
	writeAPI(w, http.StatusOK, apiResponse{
		Data: map[string]interface{}{
			"points":            result.Points,
			"total_records":     result.TotalRecords,
			"matched_records":   result.MatchedRecords,
			"non_numeric_count": result.NonNumericCount,
		},
	})
	logx.Debugf("web: /api/smart/trend done disk=%s path=%s points=%d", disk, path, len(result.Points))
}
