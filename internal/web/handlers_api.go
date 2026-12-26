package web

import (
	"crypto/subtle"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"github.com/lyq1996/diskmon/internal/config"
	"github.com/lyq1996/diskmon/internal/logx"
	"github.com/lyq1996/diskmon/internal/service"
)

func (h *handler) handleHealthz(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		jsonError(w, r, "method not allowed", http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED")
		return
	}
	if err := h.svc.Ping(); err != nil {
		logx.Warnf("web: health check failed err=%v", err)
		jsonError(w, r, "unhealthy", http.StatusServiceUnavailable, "UNAVAILABLE")
		return
	}
	writeAPI(w, http.StatusOK, apiResponse{Data: map[string]string{"status": "ok"}})
}

func (h *handler) handleMetrics(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	cfg := h.svc.GetMetricsConfig()
	if !cfg.Enabled {
		http.NotFound(w, r)
		return
	}
	authorized := cfg.Public || h.auth.getSession(r) != nil
	expectedToken := strings.TrimSpace(cfg.Token)
	if !authorized && expectedToken != "" {
		ip := "metrics:" + clientIPWithTrustedProxies(r, h.svc.GetTrustedProxies())
		if !h.auth.loginAllowed(ip) {
			http.Error(w, "too many failed attempts", http.StatusTooManyRequests)
			return
		}
		token := extractMetricsToken(r)
		if token != "" && subtle.ConstantTimeCompare([]byte(token), []byte(expectedToken)) == 1 {
			h.auth.recordLoginSuccess(ip)
			authorized = true
		} else if token != "" {
			h.auth.recordLoginFailure(ip)
		}
	}
	if !authorized {
		w.Header().Set("WWW-Authenticate", `Bearer realm="diskmon-metrics"`)
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	body := h.svc.RenderPrometheusMetrics()
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodGet {
		_, _ = w.Write([]byte(body))
	}
}

func extractMetricsToken(r *http.Request) string {
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	if strings.HasPrefix(strings.ToLower(auth), "bearer ") {
		return strings.TrimSpace(auth[7:])
	}
	return ""
}

func (h *handler) handleAPIDisks(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	overview := h.svc.GetDashboardOverview()
	writeAPI(w, http.StatusOK, apiResponse{Data: overview})
}

func (h *handler) handleAPIDisksScan(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	disks, svcErr := h.svc.ScanDisks(r.Context())
	if svcErr != nil {
		jsonError(w, r, svcErr.Message, svcErr.HTTPStatus, svcErr.Code)
		return
	}
	writeAPI(w, http.StatusOK, apiResponse{Data: map[string]interface{}{"disks": disks}})
}

func (h *handler) handleAPISettings(w http.ResponseWriter, r *http.Request) {
	rid := requestIDFrom(r)
	logx.Infof("web: /api/settings start request_id=%s method=%s remote=%s", rid, r.Method, r.RemoteAddr)
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	body, ok := readJSONBody(w, r)
	if !ok {
		return
	}
	req, err := service.DecodeSettingsRequest(body)
	if err != nil {
		logx.Warnf("web: /api/settings decode failed request_id=%s err=%v", rid, err)
		jsonError(w, r, "invalid JSON", http.StatusBadRequest, "INVALID_ARGUMENT")
		return
	}
	out, svcErr := h.svc.UpdateSettingsWithHook(req, h.auth.invalidateAllSessions)
	if svcErr != nil {
		jsonError(w, r, svcErr.Message, svcErr.HTTPStatus, svcErr.Code)
		return
	}
	if out.SessionInvalidated {
		h.auth.clearSessionCookie(w, r)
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
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	disk := strings.TrimSpace(r.URL.Query().Get("disk"))
	if disk == "" {
		disk = strings.TrimSpace(strings.TrimPrefix(r.URL.Path, "/api/smart/"))
		if disk != "" && !strings.HasPrefix(disk, "/") && strings.HasPrefix(disk, "dev/") {
			disk = "/" + disk
		}
	}
	logx.Debugf("web: /api/smart start disk=%q", disk)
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
	logx.Debugf("web: /api/smart done disk=%q", disk)
}

type selfTestRequest struct {
	Disk string `json:"disk"`
	Mode string `json:"mode"`
}

func (h *handler) handleAPISmartSelfTest(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	body, ok := readJSONBody(w, r)
	if !ok {
		return
	}
	var req selfTestRequest
	if err := decodeStrictJSON(body, &req); err != nil {
		jsonError(w, r, "invalid JSON", http.StatusBadRequest, "INVALID_ARGUMENT")
		return
	}
	msg, svcErr := h.svc.StartSelfTest(r.Context(), req.Disk, req.Mode)
	if svcErr != nil {
		jsonError(w, r, svcErr.Message, svcErr.HTTPStatus, svcErr.Code)
		return
	}
	writeAPI(w, http.StatusOK, apiResponse{
		Data: map[string]string{
			"status":  "started",
			"message": msg,
		},
	})
}

func (h *handler) handleAPICollect(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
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
	if !requireMethod(w, r, http.MethodPost) {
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
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	status := h.svc.GetSmartReportStatus()
	writeAPI(w, http.StatusOK, apiResponse{Data: map[string]interface{}{"status": status}})
	logx.Debugf("web: /api/report/status done request_id=%s last_status=%s", rid, status.LastStatus)
}

func (h *handler) handleAPIAlerts(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	disk := r.URL.Query().Get("disk")
	limit, ok := parsePositiveLimitStrict(r.URL.Query().Get("limit"), 50)
	if !ok {
		jsonError(w, r, "invalid limit parameter", http.StatusBadRequest, "INVALID_ARGUMENT")
		return
	}
	events, svcErr := h.svc.GetAlertEvents(disk, limit)
	if svcErr != nil {
		jsonError(w, r, svcErr.Message, svcErr.HTTPStatus, svcErr.Code)
		return
	}
	writeAPI(w, http.StatusOK, apiResponse{Data: map[string]interface{}{"events": events}})
}

func (h *handler) handleAPILogs(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	lines, ok := parsePositiveLimitStrict(r.URL.Query().Get("lines"), 200)
	if !ok {
		jsonError(w, r, "invalid lines parameter", http.StatusBadRequest, "INVALID_ARGUMENT")
		return
	}
	items, svcErr := h.svc.GetRecentLogs(lines)
	if svcErr != nil {
		jsonError(w, r, svcErr.Message, svcErr.HTTPStatus, svcErr.Code)
		return
	}
	writeAPI(w, http.StatusOK, apiResponse{Data: map[string]interface{}{"lines": items}})
}

type notifyTestRequest struct {
	Channel config.NotifyChannel `json:"channel"`
}

func (h *handler) handleAPINotifyTest(w http.ResponseWriter, r *http.Request) {
	rid := requestIDFrom(r)
	logx.Infof("web: /api/notify/test start request_id=%s method=%s remote=%s", rid, r.Method, r.RemoteAddr)
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	body, ok := readJSONBody(w, r)
	if !ok {
		return
	}
	var req notifyTestRequest
	if err := decodeStrictJSON(body, &req); err != nil {
		logx.Warnf("web: /api/notify/test decode failed request_id=%s err=%v", rid, err)
		jsonError(w, r, "invalid JSON", http.StatusBadRequest, "INVALID_ARGUMENT")
		return
	}
	logx.Debugf("web: /api/notify/test parsed request_id=%s channel_id=%q channel_type=%q enabled=%v", rid, req.Channel.ID, req.Channel.Type, req.Channel.Enabled)
	if svcErr := h.svc.TestNotifyChannel(req.Channel); svcErr != nil {
		jsonError(w, r, svcErr.Message, svcErr.HTTPStatus, svcErr.Code)
		return
	}
	writeAPI(w, http.StatusOK, apiResponse{Data: map[string]string{"status": "sent"}})
	logx.Infof("web: /api/notify/test done request_id=%s channel_id=%q channel_type=%q", rid, req.Channel.ID, req.Channel.Type)
}

func (h *handler) handleAPISmartHistory(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	disk := r.URL.Query().Get("disk")
	limit, ok := parsePositiveLimitStrict(r.URL.Query().Get("limit"), 100)
	if !ok {
		jsonError(w, r, "invalid limit parameter", http.StatusBadRequest, "INVALID_ARGUMENT")
		return
	}
	logx.Debugf("web: /api/smart/history start disk=%q limit=%d", disk, limit)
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
	logx.Debugf("web: /api/smart/history done disk=%q records=%d", disk, len(records))
}

func (h *handler) handleAPISmartRecord(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	idStr := r.URL.Query().Get("id")
	logx.Debugf("web: /api/smart/record start id=%q", idStr)
	if idStr == "" {
		jsonError(w, r, "id parameter required", http.StatusBadRequest, "INVALID_ARGUMENT")
		return
	}
	id, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil {
		jsonError(w, r, "invalid id", http.StatusBadRequest, "INVALID_ARGUMENT")
		return
	}
	res, svcErr := h.svc.GetSmartRecordDetailByID(id)
	if svcErr != nil {
		jsonError(w, r, svcErr.Message, svcErr.HTTPStatus, svcErr.Code)
		return
	}
	writeAPI(w, http.StatusOK, apiResponse{
		Data: map[string]interface{}{
			"record": res.Record,
			"detail": res.Detail,
		},
	})
	logx.Debugf("web: /api/smart/record done id=%d", id)
}

func (h *handler) handleAPISmartTrend(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	disk := r.URL.Query().Get("disk")
	path := r.URL.Query().Get("path")
	limit, ok := parsePositiveLimitStrict(r.URL.Query().Get("limit"), 100)
	if !ok {
		jsonError(w, r, "invalid limit parameter", http.StatusBadRequest, "INVALID_ARGUMENT")
		return
	}
	logx.Debugf("web: /api/smart/trend start disk=%q path=%q limit=%d", disk, path, limit)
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
	logx.Debugf("web: /api/smart/trend done disk=%q path=%q points=%d", disk, path, len(result.Points))
}

func (h *handler) handleAPISmartTrendCSV(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	disk := r.URL.Query().Get("disk")
	path := r.URL.Query().Get("path")
	limit, ok := parsePositiveLimitStrict(r.URL.Query().Get("limit"), 200)
	if !ok {
		jsonError(w, r, "invalid limit parameter", http.StatusBadRequest, "INVALID_ARGUMENT")
		return
	}
	csvBody, svcErr := h.svc.GetSmartTrendCSV(disk, path, limit)
	if svcErr != nil {
		jsonError(w, r, svcErr.Message, svcErr.HTTPStatus, svcErr.Code)
		return
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="diskmon-trend.csv"`)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(csvBody))
}

func parsePositiveLimitStrict(raw string, fallback int) (int, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return fallback, true
	}
	n, err := strconv.Atoi(trimmed)
	if err != nil || n <= 0 {
		return 0, false
	}
	return n, true
}
