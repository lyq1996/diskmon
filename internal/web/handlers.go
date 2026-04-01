package web

import (
	"embed"
	"encoding/json"
	"fmt"
	"html/template"
	"log"
	"net/http"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/lyq1996/diskmon/internal/config"
	"github.com/lyq1996/diskmon/internal/db"
	"github.com/lyq1996/diskmon/internal/smart"
)

//go:embed templates/*
var templateFS embed.FS

type handler struct {
	cfg       *config.Config
	cfgPath   string
	db        *db.DB
	collector *smart.Collector
}

func (h *handler) tmpl(name string) (*template.Template, error) {
	return template.ParseFS(templateFS, "templates/"+name)
}

func (h *handler) handleLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		username := r.FormValue("username")
		password := r.FormValue("password")
		auth := h.cfg.GetAuth()
		if username == auth.Username && bcrypt.CompareHashAndPassword([]byte(auth.PasswordHash), []byte(password)) == nil {
			if err := createSession(w, username); err != nil {
				log.Printf("failed to create session: %v", err)
				http.Error(w, "internal server error", http.StatusInternalServerError)
				return
			}
			http.Redirect(w, r, "/", http.StatusFound)
			return
		}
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

	var disks []string
	if h.cfg.GetMode() == "manual" {
		disks = h.cfg.GetDisks()
	} else {
		available, err := smart.GetAvailableDisks()
		if err != nil {
			log.Printf("failed to list disks: %v", err)
		} else {
			exclude := h.cfg.GetExclude()
			excludeSet := make(map[string]struct{})
			for _, e := range exclude {
				excludeSet[e] = struct{}{}
			}
			for _, d := range available {
				if _, skip := excludeSet[d]; !skip {
					disks = append(disks, d)
				}
			}
		}
	}

	var diskInfos []diskInfo
	for _, disk := range disks {
		record, err := h.db.GetLatestSmartRecord(disk)
		if err != nil {
			log.Printf("failed to get SMART record for %s: %v", disk, err)
			diskInfos = append(diskInfos, diskInfo{Disk: disk})
			continue
		}
		if record == nil {
			diskInfos = append(diskInfos, diskInfo{Disk: disk})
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
		"Mode":     h.cfg.GetMode(),
		"Disks":    h.cfg.GetDisks(),
		"Exclude":  h.cfg.GetExclude(),
		"Interval": h.cfg.GetInterval(),
	}); err != nil {
		log.Printf("template execute error: %v", err)
	}
}

type settingsRequest struct {
	Mode     string   `json:"mode"`
	Disks    []string `json:"disks"`
	Exclude  []string `json:"exclude"`
	Interval int      `json:"interval"`
}

func (h *handler) handleAPISettings(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req settingsRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid JSON", http.StatusBadRequest)
		return
	}
	if req.Mode == "auto" || req.Mode == "manual" {
		h.cfg.SetMode(req.Mode)
	}
	if req.Disks != nil {
		h.cfg.SetDisks(req.Disks)
	}
	if req.Exclude != nil {
		h.cfg.SetExclude(req.Exclude)
	}
	if req.Interval > 0 {
		h.cfg.SetInterval(req.Interval)
	}
	if err := h.cfg.Save(); err != nil {
		log.Printf("failed to save config: %v", err)
		http.Error(w, "failed to save config", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
}

func (h *handler) handleAPIAvailableDisks(w http.ResponseWriter, r *http.Request) {
	disks, err := smart.GetAvailableDisks()
	if err != nil {
		disks = []string{}
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(disks)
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
