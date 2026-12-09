package sist2

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"

	"filesearch/internal/cache"
	"filesearch/internal/config"
	"filesearch/internal/pathmap"
	"filesearch/internal/plugin"
	"filesearch/internal/providers/common"
)

// SharePolicy defines how one mounted share is indexed by sist2.
type SharePolicy struct {
	Share       string   `json:"share"`
	Mode        string   `json:"mode"`         // "off" | "fast" | "full" | "ocr"
	ExcludeDirs []string `json:"exclude_dirs"` // relative subpaths/names excluded within this share
}

// Settings holds all persisted sist2 plugin configuration (policy, schedule, resource limits).
type Settings struct {
	Schedule      ScheduleConfig `json:"schedule"`
	JobTimeoutSec int            `json:"job_timeout_sec"`
	ContentSizeKB int            `json:"content_size_kb"`
	NiceLevel     int            `json:"nice_level"`
	Shares        []SharePolicy  `json:"shares"`
}

// IndexFileInfo summarizes one .sist2 file on disk.
type IndexFileInfo struct {
	Share     string `json:"share"`
	FileName  string `json:"file_name"`
	Exists    bool   `json:"exists"`
	SizeBytes int64  `json:"size_bytes"`
	UpdatedAt int64  `json:"updated_at"`
}

// ActiveJobStatus reports live progress of an in-flight scan/merge job.
type ActiveJobStatus struct {
	Running         bool     `json:"running"`
	RunID           int64    `json:"run_id,omitempty"`
	Trigger         string   `json:"trigger,omitempty"`
	Phase           string   `json:"phase,omitempty"` // "scanning" | "merging" | "reloading"
	CurrentShare    string   `json:"current_share,omitempty"`
	CompletedShares int      `json:"completed_shares"`
	TotalShares     int      `json:"total_shares"`
	StartedAt       int64    `json:"started_at,omitempty"`
	LogLines        []string `json:"log_lines,omitempty"`
}

// StatusSnapshot is returned by GET /api/plugins/sist2/status.
type StatusSnapshot struct {
	Managed        bool            `json:"managed"`
	WebRunning     bool            `json:"web_running"`
	WebError       string          `json:"web_error,omitempty"`
	NextRunAt      int64           `json:"next_run_at,omitempty"`
	SearchDBBytes  int64           `json:"search_db_bytes"`
	SearchDBUpdate int64           `json:"search_db_updated_at"`
	IndexFiles     []IndexFileInfo `json:"index_files"`
	ActiveJob      ActiveJobStatus `json:"active_job"`
	History        []cache.TaskRun `json:"history"`
}

// Manager supervises the embedded sist2 web subprocess, periodic incremental scheduler,
// and on-demand index jobs without requiring docker.sock.
type Manager struct {
	provider   *Provider
	store      *cache.Store
	mapper     *pathmap.Mapper
	binPath    string
	indexDir   string
	nasRootDir string
	bindAddr   string
	niceBin    string

	cfgMu    sync.RWMutex
	settings Settings

	webMu      sync.Mutex
	webCmd     *exec.Cmd
	webRunning bool
	webErr     string
	webStopCh  chan struct{}
	stopping   bool

	jobMu     sync.Mutex
	activeJob ActiveJobStatus
	jobCancel context.CancelFunc
	logBuf    []string

	schedStop chan struct{}
	wg        sync.WaitGroup
}

func newManager(p *Provider, cfg *config.Config, store *cache.Store, mapper *pathmap.Mapper) *Manager {
	niceBin, _ := exec.LookPath("nice")
	m := &Manager{
		provider:   p,
		store:      store,
		mapper:     mapper,
		binPath:    cfg.Sist2Bin,
		indexDir:   cfg.Sist2IndexDir,
		nasRootDir: cfg.NASRootDir,
		bindAddr:   "127.0.0.1:4090",
		niceBin:    niceBin,
	}
	m.settings = m.defaultSettings()
	if store != nil {
		var saved Settings
		if ok, err := store.GetSetting(context.Background(), "plugin:sist2", &saved); err == nil && ok {
			m.settings = m.normalizeSettings(saved)
		}
	}
	return m
}

func (m *Manager) managed() bool {
	if m == nil || m.binPath == "" || m.indexDir == "" {
		return false
	}
	fi, err := os.Stat(m.binPath)
	return err == nil && !fi.IsDir()
}

func (m *Manager) defaultSettings() Settings {
	available := config.DiscoverAvailableRoots(m.nasRootDir)
	shares := make([]SharePolicy, 0, len(available))
	for _, r := range available {
		mode := "off"
		var excl []string
		switch r.Name {
		case "Documents", "Library", "homes", "Family", "PC":
			mode = "full"
		case "Public":
			mode = "full"
			excl = []string{"container"}
		case "Photos", "Media", "Download", "Multimedia":
			mode = "fast"
		default:
			// Keep newly mounted shares off until explicitly opted in.
			if _, err := os.Stat(m.indexFilePath(r.Name)); err == nil {
				mode = "fast"
			}
		}
		shares = append(shares, SharePolicy{
			Share:       r.Name,
			Mode:        mode,
			ExcludeDirs: excl,
		})
	}
	return Settings{
		Schedule:      DefaultSchedule(),
		JobTimeoutSec: 30,
		ContentSizeKB: 512,
		NiceLevel:     15,
		Shares:        shares,
	}
}

func (m *Manager) normalizeSettings(in Settings) Settings {
	if in.JobTimeoutSec < 5 || in.JobTimeoutSec > 300 {
		in.JobTimeoutSec = 30
	}
	if in.ContentSizeKB < 32 || in.ContentSizeKB > 4096 {
		in.ContentSizeKB = 512
	}
	if in.NiceLevel < 0 || in.NiceLevel > 19 {
		in.NiceLevel = 15
	}
	if in.Schedule.Mode == "" {
		in.Schedule = DefaultSchedule()
	}
	if in.Schedule.Time == "" {
		in.Schedule.Time = "03:30"
	}
	if in.Schedule.Cron == "" {
		in.Schedule.Cron = "30 3 * * 0"
	}

	// Merge with all currently mounted shares so newly mounted shares show up cleanly.
	byShare := make(map[string]SharePolicy, len(in.Shares))
	order := make([]string, 0, len(in.Shares))
	for _, sp := range in.Shares {
		name := strings.Trim(strings.TrimSpace(sp.Share), "/")
		if name == "" {
			continue
		}
		mode := strings.ToLower(strings.TrimSpace(sp.Mode))
		switch mode {
		case "off", "fast", "full", "ocr":
		default:
			mode = "off"
		}
		cleanExcl := make([]string, 0, len(sp.ExcludeDirs))
		for _, e := range sp.ExcludeDirs {
			if s := strings.Trim(strings.TrimSpace(strings.ReplaceAll(e, "\\", "/")), "/"); s != "" {
				cleanExcl = append(cleanExcl, s)
			}
		}
		sp.Share = name
		sp.Mode = mode
		sp.ExcludeDirs = cleanExcl
		if _, exists := byShare[name]; !exists {
			order = append(order, name)
		}
		byShare[name] = sp
	}

	available := config.DiscoverAvailableRoots(m.nasRootDir)
	availSet := make(map[string]bool, len(available))
	for _, r := range available {
		availSet[r.Name] = true
		if _, exists := byShare[r.Name]; !exists {
			byShare[r.Name] = SharePolicy{Share: r.Name, Mode: "off"}
			order = append(order, r.Name)
		}
	}

	merged := make([]SharePolicy, 0, len(order))
	for _, name := range order {
		if len(availSet) == 0 || availSet[name] {
			merged = append(merged, byShare[name])
		}
	}
	in.Shares = merged
	return in
}

func (m *Manager) getSettings() Settings {
	m.cfgMu.RLock()
	cur := m.settings
	m.cfgMu.RUnlock()
	return m.normalizeSettings(cur)
}

func (m *Manager) indexFilePath(share string) string {
	return filepath.Join(m.indexDir, strings.ToLower(share)+".sist2")
}

func (m *Manager) searchDBPath() string {
	return filepath.Join(m.indexDir, "search.sist2")
}

func (m *Manager) enabledIndexFiles() []string {
	st := m.getSettings()
	var files []string
	for _, sp := range st.Shares {
		if sp.Mode == "off" {
			continue
		}
		p := m.indexFilePath(sp.Share)
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
			files = append(files, p)
		}
	}
	return files
}

// Start launches the managed sist2 web subprocess (when configured) and periodic scheduler.
func (m *Manager) Start(ctx context.Context) {
	if m == nil {
		return
	}
	if m.store != nil {
		m.store.MarkStaleRunsFailed(ctx, "sist2")
	}
	if !m.managed() {
		return
	}
	if m.provider.endpoint == "" {
		m.provider.endpoint = "http://" + m.bindAddr
	}
	_ = os.MkdirAll(m.indexDir, 0o755)
	m.ReloadWeb()

	m.schedStop = make(chan struct{})
	m.wg.Add(1)
	go m.schedulerLoop()
}

// Close gracefully stops the scheduler, cancels any running scan, and terminates sist2 web.
func (m *Manager) Close() {
	if m == nil {
		return
	}
	m.webMu.Lock()
	m.stopping = true
	m.webMu.Unlock()

	if m.schedStop != nil {
		close(m.schedStop)
	}
	m.StopJob()
	m.stopWebLocked()
	m.wg.Wait()
}

// ReloadWeb restarts the embedded sist2 web subprocess with all enabled existing .sist2 files.
func (m *Manager) ReloadWeb() {
	if !m.managed() {
		return
	}
	m.stopWebLocked()
	m.provider.InvalidateCache()

	files := m.enabledIndexFiles()
	searchDB := m.searchDBPath()
	if _, err := os.Stat(searchDB); err != nil || len(files) == 0 {
		m.webMu.Lock()
		m.webRunning = false
		m.webErr = "尚未生成有效索引文件，请在设置 -> 插件设置 -> sist2 中点击「立即增量更新」"
		m.webMu.Unlock()
		return
	}

	stopCh := make(chan struct{})
	m.webMu.Lock()
	if m.stopping {
		m.webMu.Unlock()
		return
	}
	m.webStopCh = stopCh
	m.webErr = ""
	m.webMu.Unlock()

	m.wg.Add(1)
	go m.superviseWeb(stopCh, searchDB, files)
}

func (m *Manager) stopWebLocked() {
	m.webMu.Lock()
	stopCh := m.webStopCh
	m.webStopCh = nil
	cmd := m.webCmd
	m.webMu.Unlock()

	if stopCh != nil {
		close(stopCh)
	}
	if cmd != nil && cmd.Process != nil {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			m.webMu.Lock()
			stillSame := m.webCmd == cmd
			m.webMu.Unlock()
			if !stillSame {
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		m.webMu.Lock()
		if m.webCmd == cmd && cmd.Process != nil {
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		}
		m.webMu.Unlock()
	}
}

func (m *Manager) superviseWeb(stopCh <-chan struct{}, searchDB string, indexFiles []string) {
	defer m.wg.Done()
	backoff := 2 * time.Second
	for {
		select {
		case <-stopCh:
			return
		default:
		}

		args := append([]string{"web", "--bind", m.bindAddr, "--search-index", searchDB}, indexFiles...)
		cmd := exec.Command(m.binPath, args...)
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		cmd.Stdout = io.Discard
		cmd.Stderr = io.Discard

		if err := cmd.Start(); err != nil {
			m.webMu.Lock()
			m.webRunning = false
			m.webErr = "启动 sist2 web 失败: " + err.Error()
			m.webMu.Unlock()
			log.Printf("sist2 web start failed: %v", err)
		} else {
			m.webMu.Lock()
			m.webCmd = cmd
			m.webRunning = true
			m.webErr = ""
			m.webMu.Unlock()
			log.Printf("sist2 web started (pid=%d, indexes=%d)", cmd.Process.Pid, len(indexFiles))

			err := cmd.Wait()
			m.webMu.Lock()
			if m.webCmd == cmd {
				m.webCmd = nil
				m.webRunning = false
			}
			m.webMu.Unlock()

			select {
			case <-stopCh:
				return
			default:
				if err != nil {
					log.Printf("sist2 web exited unexpectedly: %v (restarting in %s)", err, backoff)
				}
			}
		}

		select {
		case <-stopCh:
			return
		case <-time.After(backoff):
			if backoff < 10*time.Second {
				backoff += 3 * time.Second
			}
		}
	}
}

func (m *Manager) schedulerLoop() {
	defer m.wg.Done()
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	lastMinute := ""
	for {
		select {
		case <-m.schedStop:
			return
		case now := <-ticker.C:
			st := m.getSettings()
			if !st.Schedule.Enabled {
				continue
			}
			minuteKey := now.In(time.Local).Format("2006-01-02 15:04")
			if minuteKey == lastMinute {
				continue
			}
			next, err := st.Schedule.NextRun(now.Truncate(time.Minute).Add(-time.Minute))
			if err != nil {
				continue
			}
			if next.Format("2006-01-02 15:04") == minuteKey {
				lastMinute = minuteKey
				if err := m.TriggerJob("schedule", nil); err != nil {
					log.Printf("sist2 scheduled scan skipped: %v", err)
				}
			}
		}
	}
}

// TriggerJob starts an asynchronous incremental scan & merge job.
func (m *Manager) TriggerJob(trigger string, onlyShares []string) error {
	if !m.managed() {
		return fmt.Errorf("当前未启用 sist2 内置托管模式（缺少 FILESEARCH_SIST2_BIN）")
	}
	st := m.getSettings()
	filterSet := make(map[string]bool, len(onlyShares))
	for _, s := range onlyShares {
		if t := strings.Trim(strings.TrimSpace(s), "/"); t != "" {
			filterSet[t] = true
		}
	}

	var targets []SharePolicy
	for _, sp := range st.Shares {
		if sp.Mode == "off" {
			continue
		}
		if len(filterSet) > 0 && !filterSet[sp.Share] {
			continue
		}
		sharePath := filepath.Join(m.nasRootDir, sp.Share)
		if fi, err := os.Stat(sharePath); err == nil && fi.IsDir() {
			targets = append(targets, sp)
		}
	}
	if len(targets) == 0 {
		return fmt.Errorf("没有可扫描的已启用目录，请先在下方设置至少一个目录的索引模式")
	}

	m.jobMu.Lock()
	if m.activeJob.Running {
		m.jobMu.Unlock()
		return fmt.Errorf("已有索引任务正在运行，请等待完成或先停止当前任务")
	}
	jobCtx, cancel := context.WithCancel(context.Background())
	now := time.Now().Unix()
	runID := int64(0)
	if m.store != nil {
		id, _ := m.store.InsertTaskRun(context.Background(), cache.TaskRun{
			PluginID:  "sist2",
			Trigger:   trigger,
			Status:    "running",
			Summary:   fmt.Sprintf("准备扫描 %d 个目录", len(targets)),
			StartedAt: now,
		})
		runID = id
	}
	m.jobCancel = cancel
	m.logBuf = nil
	m.activeJob = ActiveJobStatus{
		Running:     true,
		RunID:       runID,
		Trigger:     trigger,
		Phase:       "scanning",
		TotalShares: len(targets),
		StartedAt:   now,
	}
	m.jobMu.Unlock()

	m.wg.Add(1)
	go m.executeJob(jobCtx, runID, trigger, now, st, targets)
	return nil
}

// StopJob cancels the currently running scan job, if any.
func (m *Manager) StopJob() bool {
	m.jobMu.Lock()
	cancel := m.jobCancel
	running := m.activeJob.Running
	m.jobMu.Unlock()
	if running && cancel != nil {
		cancel()
		return true
	}
	return false
}

func (m *Manager) appendLog(line string) {
	line = strings.TrimSpace(line)
	if line == "" {
		return
	}
	ts := time.Now().Format("15:04:05")
	entry := "[" + ts + "] " + line
	m.jobMu.Lock()
	m.logBuf = append(m.logBuf, entry)
	if len(m.logBuf) > 120 {
		m.logBuf = append([]string(nil), m.logBuf[len(m.logBuf)-120:]...)
	}
	m.activeJob.LogLines = append([]string(nil), m.logBuf...)
	m.jobMu.Unlock()
}

func (m *Manager) buildExcludeRegex(share string, shareExcludes []string) string {
	var parts []string
	var globalNames []string
	for _, n := range m.mapper.IgnoreNames() {
		globalNames = append(globalNames, regexp.QuoteMeta(n))
	}
	if len(globalNames) > 0 {
		parts = append(parts, `/(?:`+strings.Join(globalNames, "|")+`)(?:/|$)`)
	}
	// Always protect sist2's own index directory from self-recursion.
	parts = append(parts, `^/nas/Public/container/filesearch/sist2(?:/|$)`)
	for _, ex := range shareExcludes {
		clean := strings.Trim(strings.TrimSpace(strings.ReplaceAll(ex, "\\", "/")), "/")
		if clean == "" {
			continue
		}
		prefix := filepath.ToSlash(filepath.Join(m.nasRootDir, share, clean))
		parts = append(parts, `^`+regexp.QuoteMeta(prefix)+`(?:/|$)`)
	}
	return strings.Join(parts, "|")
}

func (m *Manager) displayNameFor(sp SharePolicy) string {
	switch sp.Mode {
	case "fast":
		return sp.Share + "（文件名）"
	case "ocr":
		return sp.Share + "（全文+OCR）"
	default:
		if len(sp.ExcludeDirs) > 0 {
			return fmt.Sprintf("%s（全文，不含 %s）", sp.Share, strings.Join(sp.ExcludeDirs, "/"))
		}
		return sp.Share + "（全文）"
	}
}

func (m *Manager) runSist2Cmd(ctx context.Context, niceLevel int, extraEnv []string, args ...string) error {
	var cmd *exec.Cmd
	if m.niceBin != "" && niceLevel > 0 {
		allArgs := append([]string{"-n", fmt.Sprintf("%d", niceLevel), m.binPath}, args...)
		cmd = exec.Command(m.niceBin, allArgs...)
	} else {
		cmd = exec.Command(m.binPath, args...)
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if len(extraEnv) > 0 {
		cmd.Env = append(os.Environ(), extraEnv...)
	}

	pr, pw, err := os.Pipe()
	if err != nil {
		return err
	}
	cmd.Stdout = pw
	cmd.Stderr = pw

	if err := cmd.Start(); err != nil {
		_ = pr.Close()
		_ = pw.Close()
		return err
	}
	_ = pw.Close()

	// Kill the entire process group if ctx is cancelled.
	doneKill := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		case <-doneKill:
		}
	}()

	// Stream meaningful log lines (skip carriage-return progress bar spam).
	scanner := bufio.NewScanner(pr)
	scanner.Buffer(make([]byte, 0, 64*1024), 512*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.Contains(line, "%[") {
			continue
		}
		if idx := strings.LastIndexByte(line, '\r'); idx >= 0 {
			line = strings.TrimSpace(line[idx+1:])
		}
		if line != "" && !strings.Contains(line, "%[") {
			m.appendLog(line)
		}
	}
	_ = pr.Close()

	waitErr := cmd.Wait()
	close(doneKill)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return waitErr
}

func (m *Manager) executeJob(ctx context.Context, runID int64, trigger string, startedAt int64, st Settings, targets []SharePolicy) {
	defer m.wg.Done()
	var (
		finalStatus  = "success"
		finalSummary string
		completed    = 0
	)
	defer func() {
		m.jobMu.Lock()
		logTail := strings.Join(m.logBuf, "\n")
		m.activeJob = ActiveJobStatus{Running: false}
		m.jobCancel = nil
		m.jobMu.Unlock()
		if m.store != nil && runID > 0 {
			_ = m.store.UpdateTaskRun(context.Background(), cache.TaskRun{
				ID:         runID,
				Status:     finalStatus,
				Summary:    finalSummary,
				LogTail:    logTail,
				FinishedAt: time.Now().Unix(),
			})
		}
	}()

	_ = os.MkdirAll(m.indexDir, 0o755)
	for _, sp := range targets {
		if ctx.Err() != nil {
			finalStatus = "cancelled"
			finalSummary = fmt.Sprintf("已手动停止（已完成 %d/%d 个目录）", completed, len(targets))
			m.appendLog(finalSummary)
			return
		}
		m.jobMu.Lock()
		m.activeJob.Phase = "scanning"
		m.activeJob.CurrentShare = sp.Share
		m.activeJob.CompletedShares = completed
		m.jobMu.Unlock()

		outPath := m.indexFilePath(sp.Share)
		targetDir := filepath.Join(m.nasRootDir, sp.Share)
		excl := m.buildExcludeRegex(sp.Share, sp.ExcludeDirs)
		label := m.displayNameFor(sp)
		m.appendLog(fmt.Sprintf("开始增量扫描 /%s（模式：%s）", sp.Share, sp.Mode))

		var args []string
		var env []string
		switch sp.Mode {
		case "fast":
			args = []string{
				"scan", "--threads", "1", "--fast", "--no-stats", "--incremental",
				"--exclude", excl, "--name", label, "--output", outPath, targetDir,
			}
		case "ocr":
			env = []string{"TESSDATA_PREFIX=/usr/share/tesseract-ocr/5/tessdata", "OMP_THREAD_LIMIT=1"}
			args = []string{
				"scan", "--threads", "1", "--thumbnail-count", "1", "--thumbnail-size", "256", "--thumbnail-quality", "30",
				"--content-size", fmt.Sprintf("%d", st.ContentSizeKB*1024), "--archive", "skip", "--no-stats",
				"--job-timeout", fmt.Sprintf("%d", st.JobTimeoutSec), "--ocr-lang", "chi_sim+eng", "--ocr-images", "--incremental",
				"--exclude", excl, "--name", label, "--output", outPath, targetDir,
			}
		default: // full
			env = []string{"OMP_THREAD_LIMIT=1"}
			args = []string{
				"scan", "--threads", "1", "--thumbnail-count", "0",
				"--content-size", fmt.Sprintf("%d", st.ContentSizeKB*1024), "--archive", "skip", "--no-stats",
				"--job-timeout", fmt.Sprintf("%d", st.JobTimeoutSec), "--incremental",
				"--exclude", excl, "--name", label, "--output", outPath, targetDir,
			}
		}

		if err := m.runSist2Cmd(ctx, st.NiceLevel, env, args...); err != nil {
			if ctx.Err() != nil {
				finalStatus = "cancelled"
				finalSummary = fmt.Sprintf("扫描 /%s 时已手动停止", sp.Share)
			} else {
				finalStatus = "failed"
				finalSummary = fmt.Sprintf("扫描 /%s 失败：%v", sp.Share, err)
			}
			m.appendLog(finalSummary)
			return
		}
		completed++
		m.jobMu.Lock()
		m.activeJob.CompletedShares = completed
		m.jobMu.Unlock()
		m.appendLog(fmt.Sprintf("完成 /%s 扫描（%d/%d）", sp.Share, completed, len(targets)))
	}

	// Merge all enabled existing .sist2 files into search.sist2.tmp sequentially.
	enabledFiles := m.enabledIndexFiles()
	if len(enabledFiles) == 0 {
		finalStatus = "failed"
		finalSummary = "未生成任何可用索引文件"
		m.appendLog(finalSummary)
		return
	}

	m.jobMu.Lock()
	m.activeJob.Phase = "merging"
	m.activeJob.CurrentShare = ""
	m.jobMu.Unlock()
	m.appendLog(fmt.Sprintf("开始合并 %d 个索引至 search.sist2", len(enabledFiles)))

	tmpDB := m.searchDBPath() + ".tmp"
	_ = os.Remove(tmpDB)
	_ = os.Remove(tmpDB + "-wal")
	_ = os.Remove(tmpDB + "-shm")

	for _, f := range enabledFiles {
		if ctx.Err() != nil {
			_ = os.Remove(tmpDB)
			finalStatus = "cancelled"
			finalSummary = "合并索引阶段已手动停止"
			m.appendLog(finalSummary)
			return
		}
		m.appendLog("写入检索库：" + filepath.Base(f))
		if err := m.runSist2Cmd(ctx, st.NiceLevel, nil, "sqlite-index", "--search-index", tmpDB, f); err != nil {
			_ = os.Remove(tmpDB)
			if ctx.Err() != nil {
				finalStatus = "cancelled"
				finalSummary = "合并索引阶段已手动停止"
			} else {
				finalStatus = "failed"
				finalSummary = fmt.Sprintf("合并 %s 失败：%v", filepath.Base(f), err)
			}
			m.appendLog(finalSummary)
			return
		}
	}

	if err := os.Rename(tmpDB, m.searchDBPath()); err != nil {
		finalStatus = "failed"
		finalSummary = fmt.Sprintf("替换 search.sist2 失败：%v", err)
		m.appendLog(finalSummary)
		return
	}

	m.jobMu.Lock()
	m.activeJob.Phase = "reloading"
	m.jobMu.Unlock()
	m.appendLog("重载内置 sist2 web 服务...")
	m.ReloadWeb()

	elapsed := time.Since(time.Unix(startedAt, 0)).Round(time.Second)
	finalStatus = "success"
	finalSummary = fmt.Sprintf("完成 %d 个目录增量索引并合并 %d 个库（耗时 %s）", len(targets), len(enabledFiles), elapsed)
	m.appendLog(finalSummary)
}

// Status returns live manager status, index files, next scheduled run, and run history.
func (m *Manager) Status(ctx context.Context) StatusSnapshot {
	st := m.getSettings()
	snap := StatusSnapshot{
		Managed:    m.managed(),
		IndexFiles: make([]IndexFileInfo, 0, len(st.Shares)),
		History:    make([]cache.TaskRun, 0),
	}
	if st.Schedule.Enabled {
		if next, err := st.Schedule.NextRun(time.Now()); err == nil {
			snap.NextRunAt = next.Unix()
		}
	}
	if m.managed() {
		m.webMu.Lock()
		snap.WebRunning = m.webRunning
		snap.WebError = m.webErr
		m.webMu.Unlock()

		if fi, err := os.Stat(m.searchDBPath()); err == nil {
			snap.SearchDBBytes = fi.Size()
			snap.SearchDBUpdate = fi.ModTime().Unix()
		}
		for _, sp := range st.Shares {
			p := m.indexFilePath(sp.Share)
			info := IndexFileInfo{Share: sp.Share, FileName: filepath.Base(p)}
			if fi, err := os.Stat(p); err == nil {
				info.Exists = true
				info.SizeBytes = fi.Size()
				info.UpdatedAt = fi.ModTime().Unix()
			}
			snap.IndexFiles = append(snap.IndexFiles, info)
		}
	}
	m.jobMu.Lock()
	snap.ActiveJob = m.activeJob
	if len(m.logBuf) > 0 && snap.ActiveJob.Running {
		snap.ActiveJob.LogLines = append([]string(nil), m.logBuf...)
	}
	m.jobMu.Unlock()

	if m.store != nil {
		if runs, err := m.store.ListTaskRuns(ctx, "sist2", 10); err == nil {
			snap.History = runs
		}
	}
	return snap
}

// SettingsSchema implements plugin.ConfigurablePlugin for generic resource/schedule parameters.
func (p *Provider) SettingsSchema() []plugin.FieldSchema {
	minT, maxT := 5.0, 300.0
	minKB, maxKB := 32.0, 4096.0
	minNice, maxNice := 0.0, 19.0
	return []plugin.FieldSchema{
		{
			Key:          "job_timeout_sec",
			Label:        "单文件解析超时（秒）",
			Description:  "防止损坏的超大 PDF/文档卡死扫描进程",
			Widget:       "number",
			DefaultValue: 30,
			Min:          &minT,
			Max:          &maxT,
		},
		{
			Key:          "content_size_kb",
			Label:        "单文档最大正文提取（KB）",
			Description:  "单篇文档最多提取的正文体积，控制 SQLite 索引大小",
			Widget:       "number",
			DefaultValue: 512,
			Min:          &minKB,
			Max:          &maxKB,
		},
		{
			Key:          "nice_level",
			Label:        "扫描进程优先级（nice）",
			Description:  "0～19，值越大对正常服务影响越小（N5105 推荐 15）",
			Widget:       "number",
			DefaultValue: 15,
			Min:          &minNice,
			Max:          &maxNice,
		},
	}
}

func (p *Provider) GetSettings() map[string]any {
	if p.mgr == nil {
		return map[string]any{}
	}
	st := p.mgr.getSettings()
	return map[string]any{
		"schedule":        st.Schedule,
		"job_timeout_sec": st.JobTimeoutSec,
		"content_size_kb": st.ContentSizeKB,
		"nice_level":      st.NiceLevel,
		"shares":          st.Shares,
	}
}

func (p *Provider) UpdateSettings(ctx context.Context, values map[string]any) error {
	if p.mgr == nil {
		return fmt.Errorf("sist2 管理器未初始化")
	}
	cur := p.mgr.getSettings()
	next := cur

	if v := common.OptionInt(values, "job_timeout_sec", cur.JobTimeoutSec); v >= 5 && v <= 300 {
		next.JobTimeoutSec = v
	}
	if v := common.OptionInt(values, "content_size_kb", cur.ContentSizeKB); v >= 32 && v <= 4096 {
		next.ContentSizeKB = v
	}
	if v := common.OptionInt(values, "nice_level", cur.NiceLevel); v >= 0 && v <= 19 {
		next.NiceLevel = v
	}

	if rawSched, ok := values["schedule"]; ok && rawSched != nil {
		if m, ok := rawSched.(map[string]any); ok {
			sched := cur.Schedule
			if b, ok := m["enabled"].(bool); ok {
				sched.Enabled = b
			}
			if s, ok := m["mode"].(string); ok && strings.TrimSpace(s) != "" {
				sched.Mode = strings.TrimSpace(s)
			}
			if w := common.OptionInt(m, "weekday", sched.Weekday); w >= 0 && w <= 6 {
				sched.Weekday = w
			}
			if s, ok := m["time"].(string); ok && strings.TrimSpace(s) != "" {
				sched.Time = strings.TrimSpace(s)
			}
			if s, ok := m["cron"].(string); ok {
				sched.Cron = strings.TrimSpace(s)
			}
			if err := sched.Validate(); err != nil {
				return fmt.Errorf("定时计划配置无效: %w", err)
			}
			next.Schedule = sched
		}
	}

	if rawShares, ok := values["shares"]; ok && rawShares != nil {
		if arr, ok := rawShares.([]any); ok {
			parsed := make([]SharePolicy, 0, len(arr))
			for _, item := range arr {
				obj, ok := item.(map[string]any)
				if !ok {
					continue
				}
				share, _ := obj["share"].(string)
				mode, _ := obj["mode"].(string)
				var excl []string
				switch ex := obj["exclude_dirs"].(type) {
				case []any:
					for _, e := range ex {
						if s, ok := e.(string); ok {
							excl = append(excl, s)
						}
					}
				case []string:
					excl = append(excl, ex...)
				case string:
					for _, part := range strings.Split(ex, ",") {
						if s := strings.TrimSpace(part); s != "" {
							excl = append(excl, s)
						}
					}
				}
				parsed = append(parsed, SharePolicy{
					Share:       share,
					Mode:        mode,
					ExcludeDirs: excl,
				})
			}
			next.Shares = parsed
		}
	}

	next = p.mgr.normalizeSettings(next)
	if err := next.Schedule.Validate(); err != nil {
		return err
	}

	prevEnabled := strings.Join(p.mgr.enabledIndexFiles(), "\x00")
	p.mgr.cfgMu.Lock()
	p.mgr.settings = next
	p.mgr.cfgMu.Unlock()

	if p.mgr.store != nil {
		if err := p.mgr.store.SetSetting(ctx, "plugin:sist2", next); err != nil {
			return err
		}
	}
	if p.mgr.managed() {
		nextEnabled := strings.Join(p.mgr.enabledIndexFiles(), "\x00")
		if nextEnabled != prevEnabled {
			p.mgr.ReloadWeb()
		}
	}
	return nil
}
