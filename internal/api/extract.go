package api

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/archive"
	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/engine"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

type extractInspectRequest struct {
	ParentRef string `json:"parent_ref"`
	ItemID    string `json:"item_id"`
	ItemName  string `json:"item_name"`
	IsDir     bool   `json:"is_dir"`
}

type extractInspectVolume struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Size int64  `json:"size"`
}

type extractInspectResponse struct {
	EntryName          string                 `json:"entry_name"`
	Volumes            []extractInspectVolume `json:"volumes"`
	TotalBytes         int64                  `json:"total_bytes"`
	EstimatedTempBytes uint64                 `json:"estimated_temp_bytes"`
	FreeBytes          uint64                 `json:"free_bytes"`
	DefaultDestDir     string                 `json:"default_dest_dir"`
	IsKnownArchive     bool                   `json:"is_known_archive"`
	IsLocalDirect      bool                   `json:"is_local_direct"`
}

type extractStartRequest struct {
	ParentRef     string `json:"parent_ref"`
	ItemID        string `json:"item_id"`
	ItemName      string `json:"item_name"`
	IsDir         bool   `json:"is_dir"`
	DestDir       string `json:"dest_dir"`
	Password      string `json:"password"`
	OnlyMedia     *bool  `json:"only_media"`
	ExtractNested *bool  `json:"extract_nested"`
	DeleteSource  bool   `json:"delete_source"`
	ForceArchive  bool   `json:"force_archive"`
}

func (s *Server) resolveExtractTempDir(cfg config.AppConfig) string {
	if dir := strings.TrimSpace(cfg.Engine.ExtractTempDir); dir != "" {
		return dir
	}
	if dataDir := strings.TrimSpace(s.dbDataDir()); dataDir != "" {
		return filepath.Join(dataDir, "tmp", "extract")
	}
	return filepath.Join(os.TempDir(), "kurakeep-extract")
}

func validateExtractTempDirWritable(cfg config.AppConfig, tempDir string) error {
	cleanDir := filepath.Clean(strings.TrimSpace(tempDir))
	if cleanDir == "" || cleanDir == "." {
		return errors.New("本机临时解压目录无效")
	}
	if mountPrefix := strings.TrimSpace(cfg.Cover.LocalMountPrefix); mountPrefix != "" {
		if isWithinOSDir(filepath.Clean(mountPrefix), cleanDir) {
			return fmt.Errorf("本机临时解压目录 (%s) 不能设在 CloudDrive2 挂载目录 (%s) 下，请留空使用默认本地目录，或在 Docker 中挂载宿主机本地硬盘目录（如 /extract_tmp）", cleanDir, filepath.Clean(mountPrefix))
		}
	}
	if err := os.MkdirAll(cleanDir, 0o755); err != nil {
		return fmt.Errorf("本机临时解压目录不可写 (%s): %v；请确认该目录为可写本地硬盘（切勿设为只读的 /CloudNAS 挂载目录），或留空使用默认目录", cleanDir, err)
	}
	probe, err := os.CreateTemp(cleanDir, ".kurakeep-write-probe-*")
	if err != nil {
		return fmt.Errorf("本机临时解压目录不可写 (%s): %v；请确认该目录为可写本地硬盘（切勿设为只读的 /CloudNAS 挂载目录），或留空使用默认目录", cleanDir, err)
	}
	probeName := probe.Name()
	_ = probe.Close()
	_ = os.Remove(probeName)
	return nil
}

func closeIfCloser(v any) {
	if c, ok := v.(io.Closer); ok && c != nil {
		_ = c.Close()
	}
}

func listArchiveDirEntries(ctx context.Context, client storage.Client, dirID string) ([]storage.Entry, error) {
	if lister, ok := client.(storage.ExplorerSubFileLister); ok {
		files, err := lister.ListSubFiles(ctx, dirID, false)
		if err != nil {
			return nil, err
		}
		entries := make([]storage.Entry, 0, len(files))
		for _, f := range files {
			id := strings.TrimSpace(f.FullPath)
			if id == "" {
				id = f.ID
			}
			entries = append(entries, storage.Entry{
				ID:    id,
				Name:  f.Name,
				IsDir: f.IsDir,
				Size:  f.Size,
				Mtime: f.ModTime,
			})
		}
		return entries, nil
	}
	return client.ListDir(ctx, dirID)
}

func (s *Server) handleExtractCapabilities(w http.ResponseWriter, r *http.Request) {
	cfg, err := s.db.LoadConfig(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	tempDir := s.resolveExtractTempDir(cfg)
	caps := archive.InspectCapabilities(tempDir, cfg.Engine.ExtractPasswords, cfg.Engine.ExtractMaxNestedDepth)
	writeJSON(w, http.StatusOK, caps)
}

func (s *Server) handleExplorerExtractInspect(w http.ResponseWriter, r *http.Request) {
	var req extractInspectRequest
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "解压分析请求格式错误")
		return
	}
	itemID := strings.TrimSpace(req.ItemID)
	itemName := strings.TrimSpace(req.ItemName)
	if itemID == "" || itemName == "" {
		writeError(w, http.StatusBadRequest, "item_id 与 item_name 不能为空")
		return
	}

	cfg, client, closeFn, ok := s.openExplorerClient(w, r)
	if !ok {
		return
	}
	defer closeFn()

	ctx, cancel := context.WithTimeout(r.Context(), explorerListTimeout)
	defer cancel()

	var (
		entryName      string
		resolvedVols   []storage.Entry
		defaultDestDir string
		isKnownArchive bool
		probeID        string
	)

	if req.IsDir {
		dirID, err := client.ResolveDir(ctx, itemID)
		if err != nil {
			writeError(w, http.StatusBadGateway, "无法解析目标目录: "+err.Error())
			return
		}
		children, err := listArchiveDirEntries(ctx, client, dirID)
		if err != nil {
			writeError(w, http.StatusBadGateway, "列举目录内容失败: "+err.Error())
			return
		}
		groups := archive.GroupArchives(children)
		seen := make(map[string]struct{})
		for _, g := range groups {
			for _, v := range g.Volumes {
				key := strings.TrimSpace(v.ID)
				if key == "" {
					key = "name:" + strings.ToLower(strings.TrimSpace(v.Name))
				}
				if _, exists := seen[key]; exists {
					continue
				}
				seen[key] = struct{}{}
				resolvedVols = append(resolvedVols, v)
			}
		}
		entryName = itemName
		defaultDestDir = dirID
		if strings.TrimSpace(defaultDestDir) == "" {
			defaultDestDir = itemID
		}
		isKnownArchive = len(groups) > 0
		if len(resolvedVols) > 0 {
			probeID = resolvedVols[0].ID
		}
	} else {
		effectiveParent := strings.TrimSpace(req.ParentRef)
		if effectiveParent == "" && strings.HasPrefix(itemID, "/") {
			effectiveParent = parentRef(cleanSlashPath(itemID))
		}

		var siblings []storage.Entry
		if effectiveParent != "" {
			parentID, err := client.ResolveDir(ctx, effectiveParent)
			if err != nil {
				writeError(w, http.StatusBadGateway, "无法解析父目录: "+err.Error())
				return
			}
			listed, err := listArchiveDirEntries(ctx, client, parentID)
			if err != nil {
				writeError(w, http.StatusBadGateway, "列举同目录分卷失败: "+err.Error())
				return
			}
			siblings = listed
		}

		target := storage.Entry{
			ID:    itemID,
			Name:  itemName,
			IsDir: false,
		}
		var nameMatch *storage.Entry
		for i := range siblings {
			sib := siblings[i]
			if sib.IsDir {
				continue
			}
			if sib.ID == itemID {
				target = sib
				nameMatch = nil
				break
			}
			if nameMatch == nil && strings.EqualFold(strings.TrimSpace(sib.Name), itemName) {
				cp := sib
				nameMatch = &cp
			}
		}
		if nameMatch != nil {
			target = *nameMatch
		}
		if strings.TrimSpace(target.ID) == "" {
			target.ID = itemID
		}
		if strings.TrimSpace(target.Name) == "" {
			target.Name = itemName
		}
		if target.Size <= 0 {
			if resolver, isOS := client.(storage.OSPathResolver); isOS {
				if osPath, resolved := resolver.ResolveOSPath(target.ID); resolved {
					if st, serr := os.Stat(osPath); serr == nil && !st.IsDir() {
						target.Size = st.Size()
					}
				}
			}
		}

		primary, vols, baseName := archive.ResolveVolumeGroup(target, siblings)
		entryName = strings.TrimSpace(primary.Name)
		if entryName == "" {
			entryName = itemName
		}
		resolvedVols = vols
		defaultDestDir = archive.DefaultDestDir(effectiveParent, baseName)
		isKnownArchive = archive.IsArchiveName(itemName)
		probeID = primary.ID
		if probeID == "" && len(resolvedVols) > 0 {
			probeID = resolvedVols[0].ID
		}
	}

	isLocalDirect := false
	if _, ok := client.(storage.OSPathResolver); ok {
		isLocalDirect = true
	} else if strings.TrimSpace(cfg.Cover.LocalMountPrefix) != "" && strings.TrimSpace(probeID) != "" {
		if fa, ok := client.(storage.FileAccessClient); ok {
			dlOpts := storage.DownloadOptions{
				Cd2HttpBaseURL:   cfg.Cover.Cd2HttpBaseURL,
				LocalMountPrefix: cfg.Cover.LocalMountPrefix,
			}
			if src, serr := fa.GetDownloadSource(ctx, probeID, dlOpts); serr == nil && src != nil && strings.TrimSpace(src.LocalPath) != "" {
				isLocalDirect = true
			}
		}
	}

	volumes := make([]extractInspectVolume, 0, len(resolvedVols))
	var totalBytes int64
	for _, v := range resolvedVols {
		sz := v.Size
		if sz < 0 {
			sz = 0
		}
		totalBytes += sz
		volumes = append(volumes, extractInspectVolume{
			ID:   v.ID,
			Name: v.Name,
			Size: sz,
		})
	}

	var estimatedTempBytes uint64
	if totalBytes > 0 {
		if isLocalDirect {
			estimatedTempBytes = uint64(totalBytes) * 11 / 10
		} else {
			estimatedTempBytes = uint64(totalBytes) * 21 / 10
		}
	}

	tempDir := s.resolveExtractTempDir(cfg)
	freeBytes, _ := archive.FreeSpaceBytes(tempDir)

	writeJSON(w, http.StatusOK, extractInspectResponse{
		EntryName:          entryName,
		Volumes:            volumes,
		TotalBytes:         totalBytes,
		EstimatedTempBytes: estimatedTempBytes,
		FreeBytes:          freeBytes,
		DefaultDestDir:     defaultDestDir,
		IsKnownArchive:     isKnownArchive,
		IsLocalDirect:      isLocalDirect,
	})
}

func (s *Server) handleExplorerExtractStart(w http.ResponseWriter, r *http.Request) {
	var req extractStartRequest
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "启动解压请求格式错误")
		return
	}
	itemID := strings.TrimSpace(req.ItemID)
	itemName := strings.TrimSpace(req.ItemName)
	if itemID == "" || itemName == "" {
		writeError(w, http.StatusBadRequest, "item_id 与 item_name 不能为空")
		return
	}
	if !req.IsDir && !req.ForceArchive && !archive.IsArchiveName(itemName) {
		writeError(w, http.StatusBadRequest, "该文件不是受支持的压缩包格式，如需强制解压请开启强制模式")
		return
	}

	cfg, err := s.db.LoadConfig(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !hasStorageCreds(cfg) {
		writeError(w, http.StatusBadRequest, errStorageNotConfigured)
		return
	}
	if _, _, err := archive.FindBinary(); err != nil {
		writeError(w, http.StatusBadRequest, "未检测到可用的 7-Zip (7zz/7z) 解压程序，请先安装后再试: "+err.Error())
		return
	}
	if err := validateExtractTempDirWritable(cfg, s.resolveExtractTempDir(cfg)); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if s.engine == nil || s.engine.BgTasks() == nil {
		writeError(w, http.StatusInternalServerError, "后台任务管理器未就绪")
		return
	}

	onlyMedia := true
	if req.OnlyMedia != nil {
		onlyMedia = *req.OnlyMedia
	}
	extractNested := true
	if req.ExtractNested != nil {
		extractNested = *req.ExtractNested
	}

	effectiveParent := strings.TrimSpace(req.ParentRef)
	if !req.IsDir && effectiveParent == "" && strings.HasPrefix(itemID, "/") {
		effectiveParent = parentRef(cleanSlashPath(itemID))
	}
	destDir := strings.TrimSpace(req.DestDir)
	if req.IsDir && destDir == "" {
		destDir = itemID
	}

	parentCtx := s.shutdownCtx
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	runCtx, cancel := context.WithCancel(parentCtx)

	meta := map[string]any{
		"item_id":       itemID,
		"item_name":     itemName,
		"is_dir":        req.IsDir,
		"dest_dir":      destDir,
		"phase":         "preparing",
		"phase_percent": 0,
		"bytes_done":    int64(0),
		"bytes_total":   int64(0),
		"speed_bps":     int64(0),
		"eta_sec":       int64(-1),
		"direct_local":  false,
	}

	bgTasks := s.engine.BgTasks()
	snap, ok := bgTasks.Begin(engine.BgKindArchiveExtract, "解压 "+itemName, 100, 0, true, cancel, meta)
	if !ok {
		cancel()
		writeJSON(w, http.StatusConflict, map[string]any{
			"error": "已有压缩包解压任务正在运行，请等待当前任务完成或手动停止",
			"task":  snap,
		})
		return
	}

	dataDir := s.dbDataDir()
	password := req.Password
	deleteSource := req.DeleteSource
	forceArchive := req.ForceArchive
	isDir := req.IsDir

	s.engine.RunBgTracked(func(bgCtx context.Context) {
		stop := context.AfterFunc(bgCtx, cancel)
		defer stop()
		defer cancel()

		client, err := s.engine.NewStorageClient(cfg)
		if err != nil {
			bgTasks.Finish(engine.BgKindArchiveExtract, engine.BgTaskFailed, "云盘存储连接失败: "+err.Error(), []string{err.Error()}, func(st *engine.BgTaskSnapshot) {
				st.Failed = 1
				st.Current = ""
			})
			return
		}
		defer closeIfCloser(client)

		var (
			lastUpdate  time.Time
			lastPhase   string
			lastDone    int
			lastPercent int
			lastMessage string
		)
		tracker := newExtractProgressTracker()

		runReq := archive.RunRequest{
			Client:    client,
			Cfg:       cfg,
			DataDir:   dataDir,
			ParentRef: effectiveParent,
			Target: storage.Entry{
				ID:    itemID,
				Name:  itemName,
				IsDir: isDir,
			},
			DestDir:       destDir,
			Password:      password,
			OnlyMedia:     onlyMedia,
			ExtractNested: extractNested,
			DeleteSource:  deleteSource,
			ForceArchive:  forceArchive,
			Pacer:         explorerPacer(cfg),
			OnProgress: func(p archive.Progress) {
				now := time.Now()
				metrics := tracker.Observe(now, p)
				changed := p.Phase != lastPhase || p.FilesDone != lastDone || p.Message != lastMessage || metrics.PhasePercent != lastPercent
				if !changed && !lastUpdate.IsZero() && now.Sub(lastUpdate) < 200*time.Millisecond {
					return
				}
				lastUpdate = now
				lastPhase = p.Phase
				lastDone = p.FilesDone
				lastPercent = metrics.PhasePercent
				lastMessage = p.Message

				bgTasks.Update(engine.BgKindArchiveExtract, func(st *engine.BgTaskSnapshot) {
					st.Total = 100
					if metrics.PhasePercent >= 0 {
						st.Done = metrics.PhasePercent
					}
					st.Current = p.Current
					if strings.TrimSpace(p.Message) != "" {
						st.Message = p.Message
					}
					if p.FilesTotal > 0 {
						st.SubTotal = p.FilesTotal
						st.SubDone = p.FilesDone
					}
					if st.Meta == nil {
						st.Meta = make(map[string]any)
					}
					if p.Phase != "" {
						st.Meta["phase"] = p.Phase
					}
					st.Meta["phase_percent"] = metrics.PhasePercent
					st.Meta["bytes_done"] = p.BytesDone
					st.Meta["bytes_total"] = p.BytesTotal
					st.Meta["speed_bps"] = metrics.SpeedBps
					st.Meta["eta_sec"] = metrics.EtaSec
					st.Meta["direct_local"] = p.DirectLocal
				})
			},
		}

		res, err := archive.Run(runCtx, runReq)
		if err != nil {
			if res != nil && res.UploadedFiles > 0 {
				s.invalidateInboxCache()
			}
			status := engine.BgTaskFailed
			msg := "解压失败：" + err.Error()
			if runCtx.Err() != nil || errors.Is(err, context.Canceled) {
				status = engine.BgTaskCancelled
				msg = "已取消解压 " + itemName
			}
			bgTasks.Finish(engine.BgKindArchiveExtract, status, msg, []string{err.Error()}, func(st *engine.BgTaskSnapshot) {
				st.Failed = 1
				st.Current = ""
				if st.Meta == nil {
					st.Meta = make(map[string]any)
				}
				if status == engine.BgTaskCancelled {
					st.Meta["phase"] = "cancelled"
				} else {
					st.Meta["phase"] = "failed"
				}
				if res != nil && res.DestDir != "" {
					st.Meta["dest_dir"] = res.DestDir
				}
			})
			return
		}

		s.invalidateInboxCache()

		auditCtx, auditCancel := context.WithTimeout(context.Background(), 5*time.Second)
		s.auditExplorer(
			auditCtx,
			fmt.Sprintf(
				"解压压缩包 %s -> %s（分卷 %d，解压 %d，上传 %d，过滤 %d，删除源包 %v）",
				itemName,
				res.DestDir,
				res.VolumesCount,
				res.ExtractedFiles,
				res.UploadedFiles,
				res.FilteredFiles,
				res.DeletedSource,
			),
		)
		auditCancel()

		summary := formatExtractSummary(res)
		bgTasks.Finish(engine.BgKindArchiveExtract, engine.BgTaskDone, summary, nil, func(st *engine.BgTaskSnapshot) {
			st.Total = 100
			st.Done = 100
			st.Succeeded = 1
			st.Failed = 0
			if res.UploadedFiles > 0 {
				st.SubTotal = res.UploadedFiles
				st.SubDone = res.UploadedFiles
			}
			st.Current = ""
			if st.Meta == nil {
				st.Meta = make(map[string]any)
			}
			st.Meta["phase"] = "done"
			st.Meta["phase_percent"] = 100
			st.Meta["speed_bps"] = int64(0)
			st.Meta["eta_sec"] = int64(0)
			st.Meta["dest_dir"] = res.DestDir
			st.Meta["volumes_count"] = res.VolumesCount
			st.Meta["extracted_files"] = res.ExtractedFiles
			st.Meta["uploaded_files"] = res.UploadedFiles
			st.Meta["filtered_files"] = res.FilteredFiles
			st.Meta["uploaded_bytes"] = res.UploadedBytes
			st.Meta["deleted_source"] = res.DeletedSource
			st.Meta["used_password"] = res.UsedPassword
		})
	})

	writeJSON(w, http.StatusAccepted, snap)
}

type extractProgressSample struct {
	at    time.Time
	bytes int64
}

type extractProgressMetrics struct {
	PhasePercent int
	SpeedBps     int64
	EtaSec       int64
}

type extractProgressTracker struct {
	phase        string
	phaseStarted time.Time
	samples      []extractProgressSample
}

func newExtractProgressTracker() *extractProgressTracker {
	return &extractProgressTracker{}
}

func (t *extractProgressTracker) Observe(now time.Time, p archive.Progress) extractProgressMetrics {
	if p.Phase != t.phase {
		t.phase = p.Phase
		t.phaseStarted = now
		t.samples = t.samples[:0]
	}

	pct := -1
	if p.HasPercent {
		pct = p.Percent
	} else if p.BytesTotal > 0 {
		pct = int((p.BytesDone * 100) / p.BytesTotal)
	} else if p.Phase == "preparing" {
		pct = 0
	} else if p.Phase == "cleaning" {
		pct = 99
	}
	if pct > 100 {
		pct = 100
	} else if pct < -1 {
		pct = -1
	}

	var speedBps int64
	etaSec := int64(-1)

	switch p.Phase {
	case "downloading", "uploading":
		if p.BytesDone >= 0 {
			if len(t.samples) > 0 && p.BytesDone < t.samples[len(t.samples)-1].bytes {
				t.samples = t.samples[:0]
				t.phaseStarted = now
			}
			t.samples = append(t.samples, extractProgressSample{at: now, bytes: p.BytesDone})
			cutoff := now.Add(-5 * time.Second)
			trim := 0
			for trim < len(t.samples)-1 && t.samples[trim].at.Before(cutoff) {
				trim++
			}
			if trim > 0 {
				t.samples = append(t.samples[:0], t.samples[trim:]...)
			}
			if len(t.samples) >= 2 {
				oldest := t.samples[0]
				dt := now.Sub(oldest.at).Seconds()
				db := p.BytesDone - oldest.bytes
				if dt >= 0.2 && db > 0 {
					speedBps = int64(float64(db) / dt)
				}
			}
			if speedBps == 0 && p.BytesDone > 0 {
				dt := now.Sub(t.phaseStarted).Seconds()
				if dt >= 0.25 {
					speedBps = int64(float64(p.BytesDone) / dt)
				}
			}
			if p.BytesTotal > 0 {
				if p.BytesDone >= p.BytesTotal {
					etaSec = 0
				} else if speedBps > 0 {
					rem := float64(p.BytesTotal - p.BytesDone)
					etaSec = int64(math.Ceil(rem / float64(speedBps)))
				}
			}
		}
	case "extracting":
		if pct >= 100 {
			etaSec = 0
		} else if pct > 0 {
			elapsed := now.Sub(t.phaseStarted).Seconds()
			if elapsed >= 1.0 {
				etaSec = int64(math.Ceil(elapsed * float64(100-pct) / float64(pct)))
			}
		}
	}

	return extractProgressMetrics{
		PhasePercent: pct,
		SpeedBps:     speedBps,
		EtaSec:       etaSec,
	}
}

func formatExtractSummary(res *archive.RunResult) string {
	if res == nil {
		return "解压完成"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "解压完成：上传 %d 个文件", res.UploadedFiles)
	if res.FilteredFiles > 0 {
		fmt.Fprintf(&b, "（已过滤 %d 个附件）", res.FilteredFiles)
	}
	if res.DeletedSource {
		b.WriteString("，已删除原压缩包")
	}
	if strings.TrimSpace(res.DestDir) != "" {
		fmt.Fprintf(&b, "，输出至 %s", res.DestDir)
	}
	return b.String()
}
