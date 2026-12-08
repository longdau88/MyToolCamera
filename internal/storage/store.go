package storage

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"mytoolcamera/internal/model"
)

const (
	defaultDataFilename = "mytoolcamera-data.json"
	defaultSyncFilename = "mytoolcamera-sync.json"
	maxCloudBodyBytes   = 10 * 1024 * 1024
)

// SyncConfig defines local file path and optional remote cloud sync settings.
type SyncConfig struct {
	AuthorName       string `json:"authorName"`
	DataFilePath     string `json:"dataFilePath"`
	CloudMode        string `json:"cloudMode"` // "none" | "firebase" | "http"
	CloudURL         string `json:"cloudUrl"`
	CloudToken       string `json:"cloudToken"`
	IncludePasswords bool   `json:"includePasswords"`
	AutoSync         bool   `json:"autoSync"`
}

// ProjectProfile represents one shared site/project profile.
type ProjectProfile struct {
	ID        string         `json:"id"`
	Name      string         `json:"name"`
	Note      string         `json:"note,omitempty"`
	CreatedBy string         `json:"createdBy,omitempty"`
	UpdatedBy string         `json:"updatedBy,omitempty"`
	UpdatedAt string         `json:"updatedAt"`
	Settings  map[string]any `json:"settings,omitempty"`
	Cameras   []model.Camera `json:"cameras,omitempty"`
}

// PresetEntry represents a saved configuration preset.
type PresetEntry struct {
	Label     string         `json:"label"`
	Builtin   bool           `json:"builtin,omitempty"`
	UpdatedAt string         `json:"updatedAt,omitempty"`
	Data      map[string]any `json:"data,omitempty"`
}

// HistoryEntry records one completed site operation.
type HistoryEntry struct {
	Time   string `json:"time"`
	Site   string `json:"site"`
	Action string `json:"action"`
	OK     int    `json:"ok"`
	Fail   int    `json:"fail"`
	Detail string `json:"detail,omitempty"`
	Actor  string `json:"actor,omitempty"`
}

// SharedData is the root structure persisted in mytoolcamera-data.json and synced across teammates.
type SharedData struct {
	Version         int                    `json:"version"`
	UpdatedAt       string                 `json:"updatedAt"`
	Projects        []ProjectProfile       `json:"projects"`
	DeletedProjects map[string]string      `json:"deletedProjects,omitempty"`
	Presets         map[string]PresetEntry `json:"presets,omitempty"`
	History         []HistoryEntry         `json:"history,omitempty"`
}

// SyncStatus summarizes the latest local/cloud sync outcome.
type SyncStatus struct {
	DataFilePath string `json:"dataFilePath"`
	CloudMode    string `json:"cloudMode"`
	CloudSynced  bool   `json:"cloudSynced"`
	LastSyncAt   string `json:"lastSyncAt,omitempty"`
	Message      string `json:"message"`
	Error        string `json:"error,omitempty"`
}

// Manager coordinates atomic file persistence, smart merging, and optional cloud synchronization.
type Manager struct {
	mu             sync.Mutex
	baseDir        string
	syncConfigPath string
	cfg            SyncConfig
}

// DefaultBaseDir returns the directory next to the running executable (or CWD if running via `go run`).
func DefaultBaseDir() string {
	exe, err := os.Executable()
	if err == nil && exe != "" {
		dir := filepath.Dir(exe)
		// When running via `go run`, executable lives inside go-build temp dir -> prefer CWD
		lower := strings.ToLower(dir)
		if !strings.Contains(lower, "go-build") && !strings.Contains(lower, `\temp\`) && !strings.Contains(lower, "/tmp/") {
			return dir
		}
	}
	if cwd, err := os.Getwd(); err == nil && cwd != "" {
		return cwd
	}
	return "."
}

// NewManager initializes a storage Manager rooted at baseDir.
func NewManager(baseDir string) *Manager {
	if strings.TrimSpace(baseDir) == "" {
		baseDir = DefaultBaseDir()
	}
	m := &Manager{
		baseDir:        baseDir,
		syncConfigPath: filepath.Join(baseDir, defaultSyncFilename),
	}
	m.cfg = m.loadSyncConfigLocked()
	return m
}

func defaultAuthorName() string {
	if h, err := os.Hostname(); err == nil && strings.TrimSpace(h) != "" {
		return h
	}
	return "Kỹ thuật viên"
}

func (m *Manager) loadSyncConfigLocked() SyncConfig {
	cfg := SyncConfig{
		AuthorName:       defaultAuthorName(),
		DataFilePath:     filepath.Join(m.baseDir, defaultDataFilename),
		CloudMode:        "none",
		IncludePasswords: false,
		AutoSync:         true,
	}

	if raw, err := os.ReadFile(m.syncConfigPath); err == nil && len(raw) > 0 {
		var diskCfg SyncConfig
		if json.Unmarshal(raw, &diskCfg) == nil {
			if strings.TrimSpace(diskCfg.AuthorName) != "" {
				cfg.AuthorName = strings.TrimSpace(diskCfg.AuthorName)
			}
			if strings.TrimSpace(diskCfg.DataFilePath) != "" {
				cfg.DataFilePath = strings.TrimSpace(diskCfg.DataFilePath)
			}
			if diskCfg.CloudMode == "firebase" || diskCfg.CloudMode == "http" || diskCfg.CloudMode == "none" {
				cfg.CloudMode = diskCfg.CloudMode
			}
			cfg.CloudURL = strings.TrimSpace(diskCfg.CloudURL)
			cfg.CloudToken = strings.TrimSpace(diskCfg.CloudToken)
			cfg.IncludePasswords = diskCfg.IncludePasswords
			cfg.AutoSync = diskCfg.AutoSync
		}
	}

	// Environment variable overrides (useful for pre-packaged company deployments)
	if envPath := strings.TrimSpace(os.Getenv("MYTOOLCAMERA_DATA_PATH")); envPath != "" {
		cfg.DataFilePath = envPath
	}
	if envURL := strings.TrimSpace(os.Getenv("MYTOOLCAMERA_SYNC_URL")); envURL != "" {
		cfg.CloudURL = envURL
		if cfg.CloudMode == "none" {
			if strings.Contains(strings.ToLower(envURL), "firebaseio.com") || strings.Contains(strings.ToLower(envURL), "firebasedatabase.app") {
				cfg.CloudMode = "firebase"
			} else {
				cfg.CloudMode = "http"
			}
		}
	}
	if envTok := strings.TrimSpace(os.Getenv("MYTOOLCAMERA_SYNC_TOKEN")); envTok != "" {
		cfg.CloudToken = envTok
	}

	return cfg
}

// GetSyncConfig returns the active sync configuration.
func (m *Manager) GetSyncConfig() SyncConfig {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.cfg
}

// UpdateSyncConfig validates and saves SyncConfig to mytoolcamera-sync.json.
func (m *Manager) UpdateSyncConfig(next SyncConfig) (SyncConfig, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	mode := strings.ToLower(strings.TrimSpace(next.CloudMode))
	if mode == "" {
		mode = "none"
	}
	if mode != "none" && mode != "firebase" && mode != "http" {
		return m.cfg, errors.New("Chế độ đồng bộ Cloud không hợp lệ (chỉ hỗ trợ none, firebase, http)")
	}

	cloudURL := strings.TrimSpace(next.CloudURL)
	if mode != "none" {
		parsed, err := url.Parse(cloudURL)
		if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
			return m.cfg, errors.New("URL đồng bộ Cloud không hợp lệ (cần bắt đầu bằng http:// hoặc https://)")
		}
	}

	dataPath := strings.TrimSpace(next.DataFilePath)
	if dataPath == "" {
		dataPath = filepath.Join(m.baseDir, defaultDataFilename)
	} else {
		// If user entered a folder path instead of a .json file, append defaultDataFilename
		if info, err := os.Stat(dataPath); err == nil && info.IsDir() {
			dataPath = filepath.Join(dataPath, defaultDataFilename)
		} else if !strings.HasSuffix(strings.ToLower(dataPath), ".json") {
			dataPath = filepath.Join(dataPath, defaultDataFilename)
		}
	}

	author := strings.TrimSpace(next.AuthorName)
	if author == "" {
		author = defaultAuthorName()
	}

	updated := SyncConfig{
		AuthorName:       author,
		DataFilePath:     dataPath,
		CloudMode:        mode,
		CloudURL:         cloudURL,
		CloudToken:       strings.TrimSpace(next.CloudToken),
		IncludePasswords: next.IncludePasswords,
		AutoSync:         next.AutoSync,
	}

	b, err := json.MarshalIndent(updated, "", "  ")
	if err != nil {
		return m.cfg, err
	}
	if err := atomicWriteFile(m.syncConfigPath, b); err != nil {
		return m.cfg, fmt.Errorf("Không ghi được tệp cấu hình đồng bộ: %w", err)
	}
	m.cfg = updated
	return m.cfg, nil
}

func defaultSharedData() SharedData {
	now := time.Now().UTC().Format(time.RFC3339)
	return SharedData{
		Version:   1,
		UpdatedAt: now,
		Projects: []ProjectProfile{
			{
				ID:        "proj-default",
				Name:      "Công trình mặc định",
				Note:      "Hồ sơ mặc định",
				CreatedBy: "Hệ thống",
				UpdatedBy: "Hệ thống",
				UpdatedAt: now,
				Cameras:   []model.Camera{},
			},
		},
		DeletedProjects: map[string]string{},
		Presets:         map[string]PresetEntry{},
		History:         []HistoryEntry{},
	}
}

func normalizeSharedData(d SharedData) SharedData {
	if d.Version <= 0 {
		d.Version = 1
	}
	if d.Projects == nil {
		d.Projects = []ProjectProfile{}
	}
	if d.DeletedProjects == nil {
		d.DeletedProjects = map[string]string{}
	}
	if d.Presets == nil {
		d.Presets = map[string]PresetEntry{}
	}
	if d.History == nil {
		d.History = []HistoryEntry{}
	}
	return d
}

// MergeSharedData merges two SharedData snapshots without losing projects added by different teammates.
func MergeSharedData(base, incoming SharedData) SharedData {
	base = normalizeSharedData(base)
	incoming = normalizeSharedData(incoming)

	// 1. Merge deletion tombstones (keep latest timestamp)
	deleted := make(map[string]string, len(base.DeletedProjects)+len(incoming.DeletedProjects))
	for id, ts := range base.DeletedProjects {
		deleted[id] = ts
	}
	for id, ts := range incoming.DeletedProjects {
		if existing, ok := deleted[id]; !ok || ts > existing {
			deleted[id] = ts
		}
	}

	// 2. Merge projects by ID (keep newer UpdatedAt; respect newer deletion tombstone)
	projMap := make(map[string]ProjectProfile, len(base.Projects)+len(incoming.Projects))
	consider := func(p ProjectProfile) {
		if strings.TrimSpace(p.ID) == "" || strings.TrimSpace(p.Name) == "" {
			return
		}
		if delTs, isDel := deleted[p.ID]; isDel && delTs >= p.UpdatedAt {
			return
		}
		if cur, ok := projMap[p.ID]; !ok || p.UpdatedAt >= cur.UpdatedAt {
			if p.Cameras == nil {
				p.Cameras = []model.Camera{}
			}
			projMap[p.ID] = p
		}
	}
	for _, p := range base.Projects {
		consider(p)
	}
	for _, p := range incoming.Projects {
		consider(p)
	}

	projects := make([]ProjectProfile, 0, len(projMap))
	for _, p := range projMap {
		projects = append(projects, p)
	}
	sort.Slice(projects, func(i, j int) bool {
		if projects[i].UpdatedAt != projects[j].UpdatedAt {
			return projects[i].UpdatedAt > projects[j].UpdatedAt
		}
		return projects[i].Name < projects[j].Name
	})
	if len(projects) == 0 {
		projects = defaultSharedData().Projects
	}

	// 3. Merge presets
	presets := make(map[string]PresetEntry, len(base.Presets)+len(incoming.Presets))
	for k, v := range base.Presets {
		presets[k] = v
	}
	for k, v := range incoming.Presets {
		if cur, ok := presets[k]; !ok || v.UpdatedAt >= cur.UpdatedAt {
			presets[k] = v
		}
	}

	// 4. Merge history (dedup by time+site+action, newest first, max 100)
	histSeen := make(map[string]bool)
	var history []HistoryEntry
	for _, h := range append(append([]HistoryEntry{}, base.History...), incoming.History...) {
		key := h.Time + "|" + h.Site + "|" + h.Action + "|" + h.Detail
		if histSeen[key] {
			continue
		}
		histSeen[key] = true
		history = append(history, h)
	}
	sort.Slice(history, func(i, j int) bool {
		return history[i].Time > history[j].Time
	})
	if len(history) > 100 {
		history = history[:100]
	}

	return SharedData{
		Version:         1,
		UpdatedAt:       time.Now().UTC().Format(time.RFC3339),
		Projects:        projects,
		DeletedProjects: deleted,
		Presets:         presets,
		History:         history,
	}
}

func stripPasswordsForCloud(d SharedData) SharedData {
	cloned := SharedData{
		Version:         d.Version,
		UpdatedAt:       d.UpdatedAt,
		DeletedProjects: d.DeletedProjects,
		Presets:         d.Presets,
		History:         d.History,
		Projects:        make([]ProjectProfile, len(d.Projects)),
	}
	for i, p := range d.Projects {
		cp := p
		if len(p.Cameras) > 0 {
			cp.Cameras = make([]model.Camera, len(p.Cameras))
			for j, c := range p.Cameras {
				c.Password = ""
				cp.Cameras[j] = c
			}
		}
		cloned.Projects[i] = cp
	}
	return cloned
}

func atomicWriteFile(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmpPath := fmt.Sprintf("%s.%d.tmp", path, time.Now().UnixNano())
	if err := os.WriteFile(tmpPath, data, 0o644); err != nil {
		return os.WriteFile(path, data, 0o644)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
		return os.WriteFile(path, data, 0o644)
	}
	return nil
}

func (m *Manager) readDiskLocked() (SharedData, bool, error) {
	raw, err := os.ReadFile(m.cfg.DataFilePath)
	if err != nil {
		if os.IsNotExist(err) {
			return defaultSharedData(), false, nil
		}
		return defaultSharedData(), false, err
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return defaultSharedData(), false, nil
	}
	var data SharedData
	if err := json.Unmarshal(raw, &data); err != nil {
		return defaultSharedData(), false, fmt.Errorf("Tệp dữ liệu JSON bị lỗi định dạng: %w", err)
	}
	return normalizeSharedData(data), true, nil
}

func (m *Manager) writeDiskLocked(data SharedData) error {
	b, err := json.MarshalIndent(normalizeSharedData(data), "", "  ")
	if err != nil {
		return err
	}
	return atomicWriteFile(m.cfg.DataFilePath, b)
}

func buildCloudEndpoint(cfg SyncConfig) (string, map[string]string, error) {
	u, err := url.Parse(cfg.CloudURL)
	if err != nil || u.Host == "" {
		return "", nil, errors.New("URL đồng bộ Cloud không hợp lệ")
	}
	headers := map[string]string{
		"Accept":       "application/json",
		"Content-Type": "application/json",
	}
	if cfg.CloudMode == "firebase" {
		if !strings.HasSuffix(u.Path, ".json") {
			u.Path = strings.TrimRight(u.Path, "/") + "/mytoolcamera.json"
		}
		if cfg.CloudToken != "" {
			q := u.Query()
			q.Set("auth", cfg.CloudToken)
			u.RawQuery = q.Encode()
		}
	} else if cfg.CloudToken != "" {
		headers["Authorization"] = "Bearer " + cfg.CloudToken
		headers["X-API-Key"] = cfg.CloudToken
	}
	return u.String(), headers, nil
}

func pullFromCloud(ctx context.Context, cfg SyncConfig) (*SharedData, error) {
	if cfg.CloudMode == "none" || cfg.CloudURL == "" {
		return nil, nil
	}
	endpoint, headers, err := buildCloudEndpoint(cfg)
	if err != nil {
		return nil, err
	}
	reqCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("Không kết nối được máy chủ đồng bộ: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return nil, nil
	}
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("Máy chủ đồng bộ trả HTTP %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxCloudBodyBytes))
	if err != nil {
		return nil, err
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return nil, nil
	}
	var remote SharedData
	if err := json.Unmarshal(trimmed, &remote); err != nil {
		return nil, fmt.Errorf("Dữ liệu Cloud không đúng định dạng: %w", err)
	}
	norm := normalizeSharedData(remote)
	return &norm, nil
}

func pushToCloud(ctx context.Context, cfg SyncConfig, data SharedData) error {
	if cfg.CloudMode == "none" || cfg.CloudURL == "" {
		return nil
	}
	endpoint, headers, err := buildCloudEndpoint(cfg)
	if err != nil {
		return err
	}
	toSend := data
	if !cfg.IncludePasswords {
		toSend = stripPasswordsForCloud(data)
	}
	b, err := json.Marshal(toSend)
	if err != nil {
		return err
	}

	reqCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodPut, endpoint, bytes.NewReader(b))
	if err != nil {
		return err
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("Không đẩy được dữ liệu lên Cloud: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return fmt.Errorf("Máy chủ đồng bộ từ chối lưu (HTTP %d)", resp.StatusCode)
	}
	return nil
}

// Load reads from local/shared JSON file and optionally pulls & merges from Cloud.
func (m *Manager) Load(ctx context.Context, syncCloud bool) (SharedData, SyncStatus) {
	m.mu.Lock()
	cfg := m.cfg
	localData, existed, readErr := m.readDiskLocked()
	if !existed && readErr == nil {
		_ = m.writeDiskLocked(localData)
	}
	m.mu.Unlock()

	status := SyncStatus{
		DataFilePath: cfg.DataFilePath,
		CloudMode:    cfg.CloudMode,
		Message:      "Đang đọc từ tệp cục bộ / thư mục chung",
	}
	if readErr != nil {
		status.Error = readErr.Error()
		status.Message = "Lỗi đọc tệp dữ liệu"
	}

	if syncCloud && cfg.CloudMode != "none" && cfg.CloudURL != "" {
		remote, err := pullFromCloud(ctx, cfg)
		if err != nil {
			status.Error = err.Error()
			status.Message = "Chạy ngoại tuyến (không đồng bộ được Cloud)"
			return localData, status
		}
		if remote != nil {
			merged := MergeSharedData(localData, *remote)
			m.mu.Lock()
			_ = m.writeDiskLocked(merged)
			m.mu.Unlock()
			localData = merged
		}
		status.CloudSynced = true
		status.LastSyncAt = time.Now().UTC().Format(time.RFC3339)
		status.Message = "Đã đồng bộ dữ liệu nhóm từ Cloud"
	}

	return localData, status
}

// Save merges incoming changes with the latest on-disk shared file, writes atomically, and optionally syncs to Cloud.
func (m *Manager) Save(ctx context.Context, incoming SharedData) (SharedData, SyncStatus, error) {
	m.mu.Lock()
	cfg := m.cfg
	diskData, _, _ := m.readDiskLocked()
	merged := MergeSharedData(diskData, incoming)
	if err := m.writeDiskLocked(merged); err != nil {
		m.mu.Unlock()
		return merged, SyncStatus{DataFilePath: cfg.DataFilePath, CloudMode: cfg.CloudMode, Error: err.Error()}, err
	}
	m.mu.Unlock()

	status := SyncStatus{
		DataFilePath: cfg.DataFilePath,
		CloudMode:    cfg.CloudMode,
		LastSyncAt:   time.Now().UTC().Format(time.RFC3339),
		Message:      "Đã lưu vào tệp dữ liệu chung",
	}

	if cfg.CloudMode != "none" && cfg.CloudURL != "" && cfg.AutoSync {
		if remote, err := pullFromCloud(ctx, cfg); err == nil && remote != nil {
			merged = MergeSharedData(merged, *remote)
			m.mu.Lock()
			_ = m.writeDiskLocked(merged)
			m.mu.Unlock()
		}
		if err := pushToCloud(ctx, cfg, merged); err != nil {
			status.Error = err.Error()
			status.Message = "Đã lưu tệp cục bộ (chưa đẩy được lên Cloud)"
		} else {
			status.CloudSynced = true
			status.Message = "Đã lưu & đồng bộ với cả nhóm qua Cloud"
		}
	}

	return merged, status, nil
}

// SyncNow performs an explicit bidirectional merge across the local/shared file and Cloud.
func (m *Manager) SyncNow(ctx context.Context) (SharedData, SyncStatus) {
	m.mu.Lock()
	cfg := m.cfg
	localData, _, readErr := m.readDiskLocked()
	m.mu.Unlock()

	status := SyncStatus{
		DataFilePath: cfg.DataFilePath,
		CloudMode:    cfg.CloudMode,
	}
	if readErr != nil {
		status.Error = readErr.Error()
		status.Message = "Lỗi đọc tệp dữ liệu cục bộ/thư mục chung"
		return localData, status
	}

	if cfg.CloudMode == "none" || cfg.CloudURL == "" {
		status.LastSyncAt = time.Now().UTC().Format(time.RFC3339)
		status.Message = fmt.Sprintf("Đã nạp mới từ tệp dùng chung (%d hồ sơ)", len(localData.Projects))
		return localData, status
	}

	remote, err := pullFromCloud(ctx, cfg)
	if err != nil {
		status.Error = err.Error()
		status.Message = "Không kết nối được Cloud — giữ nguyên dữ liệu cục bộ"
		return localData, status
	}

	merged := localData
	if remote != nil {
		merged = MergeSharedData(localData, *remote)
	}

	m.mu.Lock()
	_ = m.writeDiskLocked(merged)
	m.mu.Unlock()

	if err := pushToCloud(ctx, cfg, merged); err != nil {
		status.Error = err.Error()
		status.Message = "Đã tải dữ liệu từ Cloud nhưng không đẩy lên được"
		return merged, status
	}

	status.CloudSynced = true
	status.LastSyncAt = time.Now().UTC().Format(time.RFC3339)
	status.Message = fmt.Sprintf("Đồng bộ nhóm thành công (%d hồ sơ)", len(merged.Projects))
	return merged, status
}
