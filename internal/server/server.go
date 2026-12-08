package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"path"
	"path/filepath"
	"strings"
	"sync"

	"mytoolcamera/internal/batch"
	"mytoolcamera/internal/export"
	"mytoolcamera/internal/model"
	"mytoolcamera/internal/netutil"
	"mytoolcamera/internal/scanner"
	"mytoolcamera/internal/storage"
	"regexp"
	"time"
)

const maxJSONBodyBytes = 2 * 1024 * 1024

var mimeTypes = map[string]string{
	".html": "text/html; charset=utf-8",
	".css":  "text/css; charset=utf-8",
	".js":   "application/javascript; charset=utf-8",
	".json": "application/json; charset=utf-8",
	".svg":  "image/svg+xml",
}

// App serves the MyToolCamera HTTP API, SSE progress stream, and embedded static UI.
type App struct {
	publicFS   fs.FS
	portGetter func() int
	store      *storage.Manager
	sseMu      sync.Mutex
	sseClients map[chan string]struct{}
	scanMu     sync.Mutex
	activeScan uint64
	scanCancel context.CancelFunc
}

// New creates a new App backed by publicFS (embedded or on-disk).
func New(publicFS fs.FS, portGetter func() int) *App {
	return &App{
		publicFS:   publicFS,
		portGetter: portGetter,
		store:      storage.NewManager(""),
		sseClients: make(map[chan string]struct{}),
	}
}

// SetStorage overrides the storage Manager (useful in tests).
func (a *App) SetStorage(mgr *storage.Manager) {
	if mgr != nil {
		a.store = mgr
	}
}

func (a *App) broadcastProgress(p model.ScanProgress) {
	b, err := json.Marshal(p)
	if err != nil {
		return
	}
	msg := "data: " + string(b) + "\n\n"
	a.sseMu.Lock()
	for ch := range a.sseClients {
		select {
		case ch <- msg:
		default:
		}
	}
	a.sseMu.Unlock()
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	b, err := json.Marshal(payload)
	if err != nil {
		http.Error(w, `{"error":"Lỗi mã hóa JSON"}`, http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Content-Length", fmt.Sprintf("%d", len(b)))
	w.WriteHeader(status)
	_, _ = w.Write(b)
}

func writeJSONError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func (a *App) isAllowedOrigin(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	parsed, err := url.Parse(origin)
	if err != nil {
		return false
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return false
	}
	host := parsed.Hostname()
	if host != "localhost" && host != "127.0.0.1" {
		return false
	}
	expectedPort := 3789
	if a.portGetter != nil {
		if p := a.portGetter(); p > 0 {
			expectedPort = p
		}
	}
	originPort := parsed.Port()
	if originPort == "" {
		if parsed.Scheme == "https" {
			originPort = "443"
		} else {
			originPort = "80"
		}
	}
	return originPort == fmt.Sprintf("%d", expectedPort)
}

func readJSONBody(r *http.Request, dst any) (int, error) {
	ct := strings.ToLower(r.Header.Get("Content-Type"))
	if !strings.Contains(ct, "application/json") {
		return http.StatusUnsupportedMediaType, errors.New("Yêu cầu Content-Type: application/json")
	}

	raw, err := io.ReadAll(io.LimitReader(r.Body, maxJSONBodyBytes+1))
	if err != nil {
		return http.StatusBadRequest, errors.New("Không đọc được dữ liệu yêu cầu")
	}
	if len(raw) > maxJSONBodyBytes {
		return http.StatusRequestEntityTooLarge, errors.New("Dữ liệu yêu cầu vượt quá giới hạn cho phép (2MB)")
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		return http.StatusOK, nil
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		return http.StatusBadRequest, errors.New("JSON không hợp lệ")
	}
	return http.StatusOK, nil
}

// ServeHTTP dispatches API routes and static files.
func (a *App) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	urlPath := r.URL.Path

	if strings.HasPrefix(urlPath, "/api/") && !a.isAllowedOrigin(r) {
		writeJSONError(w, http.StatusForbidden, "Origin không được phép truy cập API cục bộ")
		return
	}

	switch {
	case r.Method == http.MethodGet && urlPath == "/api/interfaces":
		writeJSON(w, http.StatusOK, map[string]any{"interfaces": netutil.GetLanInterfaces()})
		return

	case r.Method == http.MethodGet && urlPath == "/api/scan/progress":
		a.handleSSE(w, r)
		return

	case r.Method == http.MethodPost && urlPath == "/api/scan":
		a.handleScan(w, r)
		return

	case r.Method == http.MethodPost && urlPath == "/api/scan/stop":
		a.handleScanStop(w)
		return

	case r.Method == http.MethodPost && urlPath == "/api/batch/ip/preview":
		a.handleBatchIPPreview(w, r)
		return

	case r.Method == http.MethodPost && urlPath == "/api/batch/ip/apply":
		a.handleBatchIPApply(w, r)
		return

	case r.Method == http.MethodPost && urlPath == "/api/batch/gateway":
		a.handleBatchGateway(w, r)
		return

	case r.Method == http.MethodPost && urlPath == "/api/batch/tracking":
		a.handleBatchTracking(w, r)
		return

	case r.Method == http.MethodPost && urlPath == "/api/batch/tracking/status":
		a.handleBatchTrackingStatus(w, r)
		return

	case r.Method == http.MethodPost && urlPath == "/api/batch/motion":
		a.handleBatchMotion(w, r)
		return

	case r.Method == http.MethodPost && urlPath == "/api/batch/motion/status":
		a.handleBatchMotionStatus(w, r)
		return

	case r.Method == http.MethodPost && urlPath == "/api/batch/password":
		a.handleBatchPassword(w, r)
		return

	case r.Method == http.MethodPost && urlPath == "/api/batch/time":
		a.handleBatchTime(w, r)
		return

	case r.Method == http.MethodPost && urlPath == "/api/batch/video":
		a.handleBatchVideo(w, r)
		return

	case r.Method == http.MethodPost && urlPath == "/api/batch/osd":
		a.handleBatchOsd(w, r)
		return

	case r.Method == http.MethodPost && urlPath == "/api/batch/reboot":
		a.handleBatchReboot(w, r)
		return

	case r.Method == http.MethodPost && urlPath == "/api/batch/ping":
		a.handleBatchPing(w, r)
		return

	case r.Method == http.MethodPost && urlPath == "/api/batch/activate":
		a.handleBatchActivate(w, r)
		return

	case r.Method == http.MethodPost && urlPath == "/api/batch/onvif":
		a.handleBatchOnvif(w, r)
		return

	case r.Method == http.MethodPost && urlPath == "/api/batch/rtsp/test":
		a.handleBatchRTSPTest(w, r)
		return

	case r.Method == http.MethodPost && urlPath == "/api/batch/backup":
		a.handleBatchBackup(w, r)
		return

	case r.Method == http.MethodPost && urlPath == "/api/camera/snapshot":
		a.handleCameraSnapshot(w, r)
		return

	case r.Method == http.MethodPost && urlPath == "/api/export/xlsx":
		a.handleExportXLSX(w, r)
		return

	case r.Method == http.MethodGet && urlPath == "/api/storage/state":
		a.handleStorageState(w, r)
		return

	case r.Method == http.MethodPost && urlPath == "/api/storage/save":
		a.handleStorageSave(w, r)
		return

	case r.Method == http.MethodPost && urlPath == "/api/storage/sync":
		a.handleStorageSync(w, r)
		return

	case r.Method == http.MethodGet && urlPath == "/api/storage/config":
		writeJSON(w, http.StatusOK, map[string]any{"syncConfig": a.store.GetSyncConfig()})
		return

	case r.Method == http.MethodPost && urlPath == "/api/storage/config":
		a.handleStorageConfigUpdate(w, r)
		return
	}

	if strings.HasPrefix(urlPath, "/api/") {
		http.NotFound(w, r)
		return
	}

	a.serveStatic(w, r)
}

func (a *App) handleSSE(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "Streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)

	_, _ = io.WriteString(w, "data: {\"phase\":\"connected\",\"percent\":0}\n\n")
	flusher.Flush()

	ch := make(chan string, 32)
	a.sseMu.Lock()
	a.sseClients[ch] = struct{}{}
	a.sseMu.Unlock()

	defer func() {
		a.sseMu.Lock()
		delete(a.sseClients, ch)
		a.sseMu.Unlock()
	}()

	for {
		select {
		case <-r.Context().Done():
			return
		case msg := <-ch:
			if _, err := io.WriteString(w, msg); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}

func (a *App) handleScan(w http.ResponseWriter, r *http.Request) {
	var body struct {
		LocalIP          string      `json:"localIp"`
		SubnetIP         string      `json:"subnetIp"`
		PrefixLength     int         `json:"prefixLength"`
		StartHost        int         `json:"startHost"`
		EndHost          int         `json:"endHost"`
		EnablePortScan   *bool       `json:"enablePortScan"`
		HTTPPortOverride int         `json:"httpPortOverride"`
		Auth             *model.Auth `json:"auth"`
	}
	if status, err := readJSONBody(r, &body); err != nil {
		writeJSONError(w, status, err.Error())
		return
	}

	scanCtx, cancel := context.WithCancel(context.Background())
	a.scanMu.Lock()
	if a.scanCancel != nil {
		a.scanCancel()
	}
	a.activeScan++
	myID := a.activeScan
	a.scanCancel = cancel
	a.scanMu.Unlock()

	defer func() {
		cancel()
		a.scanMu.Lock()
		if a.activeScan == myID {
			a.scanCancel = nil
		}
		a.scanMu.Unlock()
	}()

	subnetIP := body.SubnetIP
	if subnetIP == "" {
		subnetIP = body.LocalIP
	}
	enablePortScan := true
	if body.EnablePortScan != nil {
		enablePortScan = *body.EnablePortScan
	}

	cameras := scanner.ScanLanCameras(scanCtx, scanner.ScanOptions{
		LocalIP:          body.LocalIP,
		SubnetIP:         subnetIP,
		PrefixLength:     body.PrefixLength,
		StartHost:        body.StartHost,
		EndHost:          body.EndHost,
		EnablePortScan:   enablePortScan,
		HTTPPortOverride: body.HTTPPortOverride,
		Auth:             body.Auth,
		OnProgress:       a.broadcastProgress,
	})
	writeJSON(w, http.StatusOK, map[string]any{"cameras": cameras})
}

func (a *App) handleScanStop(w http.ResponseWriter) {
	a.scanMu.Lock()
	if a.scanCancel != nil {
		a.scanCancel()
		a.scanCancel = nil
	}
	a.scanMu.Unlock()
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (a *App) handleBatchIPPreview(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Cameras []model.Camera      `json:"cameras"`
		Config  model.BatchIPConfig `json:"config"`
	}
	if status, err := readJSONBody(r, &body); err != nil {
		writeJSONError(w, status, err.Error())
		return
	}
	plan, err := batch.BuildBatchIPPlan(body.Cameras, body.Config)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"plan": plan})
}

func (a *App) handleBatchIPApply(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Cameras []model.Camera      `json:"cameras"`
		LocalIP string              `json:"localIp"`
		Config  model.BatchIPConfig `json:"config"`
		Auth    *model.Auth         `json:"auth"`
	}
	if status, err := readJSONBody(r, &body); err != nil {
		writeJSONError(w, status, err.Error())
		return
	}
	if body.LocalIP != "" && body.Config.LocalIP == "" {
		body.Config.LocalIP = body.LocalIP
	}
	results, err := batch.ApplyBatchIP(r.Context(), body.Cameras, body.Config, body.Auth)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"results": results})
}

func (a *App) handleBatchGateway(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Cameras []model.Camera `json:"cameras"`
		Gateway string         `json:"gateway"`
		Auth    *model.Auth    `json:"auth"`
	}
	if status, err := readJSONBody(r, &body); err != nil {
		writeJSONError(w, status, err.Error())
		return
	}
	results, err := batch.ApplyBatchGateway(r.Context(), body.Cameras, body.Gateway, body.Auth)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"results": results})
}

func (a *App) handleBatchTracking(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Cameras []model.Camera `json:"cameras"`
		Enabled bool           `json:"enabled"`
		Auth    *model.Auth    `json:"auth"`
	}
	if status, err := readJSONBody(r, &body); err != nil {
		writeJSONError(w, status, err.Error())
		return
	}
	results := batch.ApplyBatchTracking(r.Context(), body.Cameras, body.Enabled, body.Auth)
	writeJSON(w, http.StatusOK, map[string]any{"results": results})
}

func (a *App) handleBatchTrackingStatus(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Cameras []model.Camera `json:"cameras"`
		Auth    *model.Auth    `json:"auth"`
	}
	if status, err := readJSONBody(r, &body); err != nil {
		writeJSONError(w, status, err.Error())
		return
	}
	results := batch.ApplyBatchTrackingStatus(r.Context(), body.Cameras, body.Auth)
	writeJSON(w, http.StatusOK, map[string]any{"results": results})
}

func (a *App) handleBatchMotion(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Cameras []model.Camera     `json:"cameras"`
		Config  model.MotionConfig `json:"config"`
		Enabled *bool              `json:"enabled"`
		Auth    *model.Auth        `json:"auth"`
	}
	if status, err := readJSONBody(r, &body); err != nil {
		writeJSONError(w, status, err.Error())
		return
	}
	cfg := body.Config
	if body.Enabled != nil {
		cfg.Enabled = *body.Enabled
	}
	results := batch.ApplyBatchMotion(r.Context(), body.Cameras, cfg, body.Auth)
	writeJSON(w, http.StatusOK, map[string]any{"results": results})
}

func (a *App) handleBatchMotionStatus(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Cameras []model.Camera `json:"cameras"`
		Auth    *model.Auth    `json:"auth"`
	}
	if status, err := readJSONBody(r, &body); err != nil {
		writeJSONError(w, status, err.Error())
		return
	}
	results := batch.ApplyBatchMotionStatus(r.Context(), body.Cameras, body.Auth)
	writeJSON(w, http.StatusOK, map[string]any{"results": results})
}

func (a *App) handleBatchPassword(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Cameras []model.Camera       `json:"cameras"`
		Config  model.PasswordConfig `json:"config"`
		Auth    *model.Auth          `json:"auth"`
	}
	if status, err := readJSONBody(r, &body); err != nil {
		writeJSONError(w, status, err.Error())
		return
	}
	results, err := batch.ApplyBatchPassword(r.Context(), body.Cameras, body.Config, body.Auth)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"results": results})
}

func (a *App) handleBatchTime(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Cameras []model.Camera       `json:"cameras"`
		Config  model.TimeSyncConfig `json:"config"`
		Auth    *model.Auth          `json:"auth"`
	}
	if status, err := readJSONBody(r, &body); err != nil {
		writeJSONError(w, status, err.Error())
		return
	}
	results := batch.ApplyBatchTimeSync(r.Context(), body.Cameras, body.Config, body.Auth)
	writeJSON(w, http.StatusOK, map[string]any{"results": results})
}

func (a *App) handleBatchVideo(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Cameras []model.Camera    `json:"cameras"`
		Config  model.VideoConfig `json:"config"`
		Auth    *model.Auth       `json:"auth"`
	}
	if status, err := readJSONBody(r, &body); err != nil {
		writeJSONError(w, status, err.Error())
		return
	}
	results := batch.ApplyBatchVideo(r.Context(), body.Cameras, body.Config, body.Auth)
	writeJSON(w, http.StatusOK, map[string]any{"results": results})
}

func (a *App) handleBatchOsd(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Cameras []model.Camera  `json:"cameras"`
		Config  model.OsdConfig `json:"config"`
		Auth    *model.Auth     `json:"auth"`
	}
	if status, err := readJSONBody(r, &body); err != nil {
		writeJSONError(w, status, err.Error())
		return
	}
	results := batch.ApplyBatchOsd(r.Context(), body.Cameras, body.Config, body.Auth)
	writeJSON(w, http.StatusOK, map[string]any{"results": results})
}

func (a *App) handleBatchReboot(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Cameras []model.Camera `json:"cameras"`
		Auth    *model.Auth    `json:"auth"`
	}
	if status, err := readJSONBody(r, &body); err != nil {
		writeJSONError(w, status, err.Error())
		return
	}
	results := batch.ApplyBatchReboot(r.Context(), body.Cameras, body.Auth)
	writeJSON(w, http.StatusOK, map[string]any{"results": results})
}

func (a *App) handleBatchPing(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Cameras []model.Camera `json:"cameras"`
	}
	if status, err := readJSONBody(r, &body); err != nil {
		writeJSONError(w, status, err.Error())
		return
	}
	results := batch.ApplyBatchPing(r.Context(), body.Cameras)
	writeJSON(w, http.StatusOK, map[string]any{"results": results})
}

func (a *App) handleBatchActivate(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Cameras []model.Camera       `json:"cameras"`
		Config  model.ActivateConfig `json:"config"`
		LocalIP string               `json:"localIp"`
	}
	if status, err := readJSONBody(r, &body); err != nil {
		writeJSONError(w, status, err.Error())
		return
	}
	if body.LocalIP != "" && body.Config.LocalIP == "" {
		body.Config.LocalIP = body.LocalIP
	}
	results, err := batch.ApplyBatchActivate(r.Context(), body.Cameras, body.Config)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"results": results})
}

func (a *App) handleBatchOnvif(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Cameras []model.Camera    `json:"cameras"`
		Config  model.OnvifConfig `json:"config"`
		Auth    *model.Auth       `json:"auth"`
	}
	if status, err := readJSONBody(r, &body); err != nil {
		writeJSONError(w, status, err.Error())
		return
	}
	results := batch.ApplyBatchOnvif(r.Context(), body.Cameras, body.Config, body.Auth)
	writeJSON(w, http.StatusOK, map[string]any{"results": results})
}

func (a *App) handleBatchRTSPTest(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Cameras []model.Camera `json:"cameras"`
		Auth    *model.Auth    `json:"auth"`
	}
	if status, err := readJSONBody(r, &body); err != nil {
		writeJSONError(w, status, err.Error())
		return
	}
	results := batch.ApplyBatchRTSPTest(r.Context(), body.Cameras, body.Auth)
	writeJSON(w, http.StatusOK, map[string]any{"results": results})
}

func (a *App) handleBatchBackup(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Cameras []model.Camera `json:"cameras"`
		Auth    *model.Auth    `json:"auth"`
	}
	if status, err := readJSONBody(r, &body); err != nil {
		writeJSONError(w, status, err.Error())
		return
	}
	entries := batch.ApplyBatchBackup(r.Context(), body.Cameras, body.Auth)
	writeJSON(w, http.StatusOK, map[string]any{"entries": entries})
}

func (a *App) handleCameraSnapshot(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Camera model.Camera `json:"camera"`
		Auth   *model.Auth  `json:"auth"`
	}
	if status, err := readJSONBody(r, &body); err != nil {
		writeJSONError(w, status, err.Error())
		return
	}
	data, ct, err := batch.GetCameraSnapshot(r.Context(), body.Camera, body.Auth)
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, err.Error())
		return
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Length", fmt.Sprintf("%d", len(data)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

var filenameSafeRe = regexp.MustCompile(`[^a-zA-Z0-9_-]+`)

func (a *App) handleExportXLSX(w http.ResponseWriter, r *http.Request) {
	var body struct {
		SiteName string                   `json:"siteName"`
		Cameras  []export.CameraExportRow `json:"cameras"`
		Auth     *model.Auth              `json:"auth"`
	}
	if status, err := readJSONBody(r, &body); err != nil {
		writeJSONError(w, status, err.Error())
		return
	}
	if len(body.Cameras) == 0 {
		writeJSONError(w, http.StatusBadRequest, "Chưa có thiết bị nào để xuất Excel")
		return
	}

	now := time.Now()
	data, err := export.GenerateCameraXLSX(body.Cameras, export.ExportOptions{
		SiteName:   body.SiteName,
		ExportedAt: now,
		Auth:       body.Auth,
	})
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "Không thể tạo tệp Excel: "+err.Error())
		return
	}

	slug := filenameSafeRe.ReplaceAllString(strings.TrimSpace(body.SiteName), "-")
	slug = strings.Trim(slug, "-")
	if slug == "" {
		slug = "MyToolCamera"
	}
	filename := fmt.Sprintf("%s-%s.xlsx", slug, now.Format("20060102-150405"))

	w.Header().Set("Content-Type", "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Length", fmt.Sprintf("%d", len(data)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

func (a *App) handleStorageState(w http.ResponseWriter, r *http.Request) {
	syncCloud := r.URL.Query().Get("sync") == "1"
	data, status := a.store.Load(r.Context(), syncCloud)
	writeJSON(w, http.StatusOK, map[string]any{
		"data":       data,
		"syncConfig": a.store.GetSyncConfig(),
		"syncStatus": status,
	})
}

func (a *App) handleStorageSave(w http.ResponseWriter, r *http.Request) {
	var body storage.SharedData
	if status, err := readJSONBody(r, &body); err != nil {
		writeJSONError(w, status, err.Error())
		return
	}
	merged, syncStatus, err := a.store.Save(r.Context(), body)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"data":       merged,
		"syncConfig": a.store.GetSyncConfig(),
		"syncStatus": syncStatus,
	})
}

func (a *App) handleStorageSync(w http.ResponseWriter, r *http.Request) {
	data, syncStatus := a.store.SyncNow(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{
		"data":       data,
		"syncConfig": a.store.GetSyncConfig(),
		"syncStatus": syncStatus,
	})
}

func (a *App) handleStorageConfigUpdate(w http.ResponseWriter, r *http.Request) {
	var cfg storage.SyncConfig
	if status, err := readJSONBody(r, &cfg); err != nil {
		writeJSONError(w, status, err.Error())
		return
	}
	updated, err := a.store.UpdateSyncConfig(cfg)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	data, syncStatus := a.store.SyncNow(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{
		"syncConfig": updated,
		"data":       data,
		"syncStatus": syncStatus,
	})
}

func (a *App) serveStatic(w http.ResponseWriter, r *http.Request) {
	// Inspect both RawPath (if encoded) and Path to catch traversal attempts cleanly
	rawCandidate := r.URL.RawPath
	if rawCandidate == "" {
		rawCandidate = r.URL.Path
	}
	decoded, err := url.PathUnescape(rawCandidate)
	if err != nil {
		http.Error(w, "Bad Request", http.StatusBadRequest)
		return
	}
	if strings.Contains(decoded, "..") || strings.Contains(decoded, "\\") {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}

	rel := strings.TrimPrefix(path.Clean("/"+decoded), "/")
	if rel == "" || rel == "." {
		rel = "index.html"
	}
	if !fs.ValidPath(rel) {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}

	data, err := fs.ReadFile(a.publicFS, rel)
	if err != nil {
		http.NotFound(w, r)
		return
	}

	ext := strings.ToLower(filepath.Ext(rel))
	ct := mimeTypes[ext]
	if ct == "" {
		ct = "application/octet-stream"
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Content-Length", fmt.Sprintf("%d", len(data)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}
