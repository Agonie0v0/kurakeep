package storage

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protowire"
)

const (
	cd2MethodAddOfflineFiles        = "/clouddrive.CloudDriveFileSrv/AddOfflineFiles"
	cd2MethodListOfflineFilesByPath = "/clouddrive.CloudDriveFileSrv/ListOfflineFilesByPath"
	cd2MethodRemoveOfflineFiles     = "/clouddrive.CloudDriveFileSrv/RemoveOfflineFiles"
	cd2MethodClearOfflineFiles      = "/clouddrive.CloudDriveFileSrv/ClearOfflineFiles"
	cd2MethodGetAllCloudApis        = "/clouddrive.CloudDriveFileSrv/GetAllCloudApis"
)

var _ OfflineClient = (*Cd2Client)(nil)

// ListOfflineTasks lists offline download tasks from CloudDrive2 via ListOfflineFilesByPath.
func (c *Cd2Client) ListOfflineTasks(ctx context.Context) (OfflineListResult, error) {
	if err := checkContextCanceled(ctx); err != nil {
		return OfflineListResult{}, err
	}
	if c == nil || c.conn == nil {
		return OfflineListResult{}, &StopRunError{Message: "CloudDrive2 客户端未初始化"}
	}

	res := OfflineListResult{
		Tasks:   []OfflineTask{},
		Backend: c.BackendName(),
	}

	rootResp, rootErr := c.listOfflineByPath(ctx, "/")
	if rootErr != nil && isCD2FatalErr(rootErr) {
		return OfflineListResult{}, wrapCD2OfflineErr("ListOfflineFilesByPath", rootErr)
	}
	if rootErr == nil && (len(rootResp.OfflineFiles) > 0 || hasCD2QuotaInfo(rootResp.Status)) {
		res.Tasks = convertCD2OfflineFiles(rootResp.OfflineFiles)
		if rootResp.Status != nil {
			res.QuotaTotal = int(rootResp.Status.Total)
			res.QuotaRemain = int(rootResp.Status.Quota)
		}
		return res, nil
	}

	// Real CD2 servers often mount cloud drives under "/" (e.g. "/115"), so probe child cloud roots if "/" returned nothing.
	paths, probeErr := c.discoverCloudPaths(ctx)
	if probeErr != nil || len(paths) == 0 {
		if rootErr == nil {
			return res, nil
		}
		return OfflineListResult{}, wrapCD2OfflineErr("ListOfflineFilesByPath", rootErr)
	}

	seen := make(map[string]struct{})
	var anyOK bool
	var lastErr error
	for _, p := range paths {
		if err := checkContextCanceled(ctx); err != nil {
			return OfflineListResult{}, err
		}
		resp, err := c.listOfflineByPath(ctx, p)
		if err != nil {
			if isCD2FatalErr(err) {
				return OfflineListResult{}, wrapCD2OfflineErr("ListOfflineFilesByPath", err)
			}
			lastErr = err
			continue
		}
		anyOK = true
		for _, t := range convertCD2OfflineFiles(resp.OfflineFiles) {
			key := offlineTaskDedupKey(t)
			if _, ok := seen[key]; ok {
				continue
			}
			seen[key] = struct{}{}
			res.Tasks = append(res.Tasks, t)
		}
		if resp.Status != nil {
			res.QuotaTotal += int(resp.Status.Total)
			res.QuotaRemain += int(resp.Status.Quota)
		}
	}
	if !anyOK {
		if rootErr == nil {
			return res, nil
		}
		if lastErr != nil {
			return OfflineListResult{}, wrapCD2OfflineErr("ListOfflineFilesByPath", lastErr)
		}
		return OfflineListResult{}, wrapCD2OfflineErr("ListOfflineFilesByPath", rootErr)
	}
	return res, nil
}

// AddOfflineURLs submits download URLs (magnet/ed2k/http) to CloudDrive2 via AddOfflineFiles.
func (c *Cd2Client) AddOfflineURLs(ctx context.Context, urls []string, targetDirRef string) ([]string, error) {
	if err := checkContextCanceled(ctx); err != nil {
		return nil, err
	}
	if c == nil || c.conn == nil {
		return nil, &StopRunError{Message: "CloudDrive2 客户端未初始化"}
	}

	cleaned := cleanNonEmptyStrings(urls)
	if len(cleaned) == 0 {
		return []string{}, nil
	}

	toFolder, err := c.ResolveDir(ctx, targetDirRef)
	if err != nil {
		return nil, err
	}

	callCtx, cancel := c.callContext(ctx)
	defer cancel()

	req := cd2AddOfflineFileRequest{
		URLs:     strings.Join(cleaned, "\n"),
		ToFolder: toFolder,
	}
	var resp fileOperationResult
	if err := c.conn.Invoke(callCtx, cd2MethodAddOfflineFiles, &req, &resp); err != nil {
		return nil, wrapCD2OfflineErr("AddOfflineFiles", err)
	}
	if !resp.Success {
		return nil, &StopRunError{Message: fmt.Sprintf("CD2 添加离线任务失败: %s", resp.ErrorMessage)}
	}

	if len(resp.ResultFilePaths) > 0 {
		return cleanNonEmptyStrings(resp.ResultFilePaths), nil
	}
	hashes := make([]string, 0, len(cleaned))
	for _, u := range cleaned {
		if h := ExtractMagnetInfoHash(u); h != "" {
			hashes = append(hashes, h)
		}
	}
	return hashes, nil
}

// DeleteOfflineTasks removes offline download tasks by infoHash via RemoveOfflineFiles.
func (c *Cd2Client) DeleteOfflineTasks(ctx context.Context, hashes []string, deleteFiles bool) error {
	if err := checkContextCanceled(ctx); err != nil {
		return err
	}
	if c == nil || c.conn == nil {
		return &StopRunError{Message: "CloudDrive2 客户端未初始化"}
	}

	cleaned := cleanNonEmptyStrings(hashes)
	if len(cleaned) == 0 {
		return nil
	}

	targets := c.resolveCloudTargets(ctx)
	var anyOK bool
	var lastErr error
	for _, target := range targets {
		if err := checkContextCanceled(ctx); err != nil {
			return err
		}
		callCtx, cancel := c.callContext(ctx)
		req := cd2RemoveOfflineFilesRequest{
			CloudName:      target.CloudName,
			CloudAccountID: target.CloudAccountID,
			DeleteFiles:    deleteFiles,
			InfoHashes:     cleaned,
			Path:           target.Path,
		}
		var resp fileOperationResult
		err := c.conn.Invoke(callCtx, cd2MethodRemoveOfflineFiles, &req, &resp)
		cancel()
		if err != nil {
			if isCD2FatalErr(err) {
				return wrapCD2OfflineErr("RemoveOfflineFiles", err)
			}
			lastErr = err
			continue
		}
		if !resp.Success {
			lastErr = &StopRunError{Message: fmt.Sprintf("CD2 删除离线任务失败: %s", resp.ErrorMessage)}
			continue
		}
		anyOK = true
	}
	if anyOK {
		return nil
	}
	if lastErr != nil {
		return wrapCD2OfflineErr("RemoveOfflineFiles", lastErr)
	}
	return nil
}

// ClearOfflineTasks clears CloudDrive2 offline tasks matching scope (done|all|failed|running).
// When the remote CD2 server does not implement ClearOfflineFiles, it falls back to
// ListOfflineTasks + DeleteOfflineTasks.
func (c *Cd2Client) ClearOfflineTasks(ctx context.Context, scope string) error {
	if err := checkContextCanceled(ctx); err != nil {
		return err
	}
	if c == nil || c.conn == nil {
		return &StopRunError{Message: "CloudDrive2 客户端未初始化"}
	}

	normScope, err := NormalizeOfflineScope(scope)
	if err != nil {
		return &StopRunError{Message: err.Error()}
	}

	var filter int32
	switch normScope {
	case OfflineScopeAll:
		filter = 0
	case OfflineScopeDone:
		filter = 1
	case OfflineScopeFailed:
		filter = 2
	case OfflineScopeRunning:
		filter = 3
	}

	targets := c.resolveCloudTargets(ctx)
	var anyOK bool
	var needFallback bool
	var lastErr error
	for _, target := range targets {
		if err := checkContextCanceled(ctx); err != nil {
			return err
		}
		callCtx, cancel := c.callContext(ctx)
		req := cd2ClearOfflineFileRequest{
			CloudName:      target.CloudName,
			CloudAccountID: target.CloudAccountID,
			Filter:         filter,
			DeleteFiles:    false,
			Path:           target.Path,
		}
		var resp cd2Empty
		err := c.conn.Invoke(callCtx, cd2MethodClearOfflineFiles, &req, &resp)
		cancel()
		if err != nil {
			if isGRPCUnimplemented(err) {
				needFallback = true
				break
			}
			if isCD2AuthOrCancelErr(err) {
				return wrapCD2OfflineErr("ClearOfflineFiles", err)
			}
			lastErr = err
			continue
		}
		anyOK = true
	}
	if anyOK {
		return nil
	}
	if !needFallback && lastErr != nil {
		return wrapCD2OfflineErr("ClearOfflineFiles", lastErr)
	}

	listRes, err := c.ListOfflineTasks(ctx)
	if err != nil {
		return err
	}
	var matched int
	var hashes []string
	for _, t := range listRes.Tasks {
		if normScope == OfflineScopeAll || t.StatusText == normScope {
			matched++
			if h := strings.TrimSpace(t.InfoHash); h != "" {
				hashes = append(hashes, h)
			}
		}
	}
	if matched == 0 {
		return nil
	}
	if len(hashes) == 0 {
		return &StopRunError{Message: "匹配的离线任务缺少 info_hash，无法按状态批量清理"}
	}
	return c.DeleteOfflineTasks(ctx, hashes, false)
}

type cd2CloudTarget struct {
	CloudName      string
	CloudAccountID string
	Path           string
}

func (c *Cd2Client) listOfflineByPath(ctx context.Context, pathRef string) (cd2OfflineFileListResult, error) {
	callCtx, cancel := c.callContext(ctx)
	defer cancel()

	var resp cd2OfflineFileListResult
	req := cd2OfflineFileRequest{Path: cleanCD2Path(pathRef)}
	if err := c.conn.Invoke(callCtx, cd2MethodListOfflineFilesByPath, &req, &resp); err != nil {
		return cd2OfflineFileListResult{}, err
	}
	return resp, nil
}

func (c *Cd2Client) listCloudAPIs(ctx context.Context) ([]cd2CloudAPI, error) {
	callCtx, cancel := c.callContext(ctx)
	defer cancel()

	var resp cd2CloudAPIList
	if err := c.conn.Invoke(callCtx, cd2MethodGetAllCloudApis, cd2Empty{}, &resp); err != nil {
		return nil, err
	}
	return resp.APIs, nil
}

func (c *Cd2Client) discoverCloudPaths(ctx context.Context) ([]string, error) {
	if apis, err := c.listCloudAPIs(ctx); err == nil && len(apis) > 0 {
		var paths []string
		seen := make(map[string]struct{})
		for _, a := range apis {
			p := cleanCD2Path(a.Path)
			if p == "/" {
				continue
			}
			if _, ok := seen[p]; !ok {
				seen[p] = struct{}{}
				paths = append(paths, p)
			}
		}
		if len(paths) > 0 {
			return paths, nil
		}
	}

	entries, err := c.ListDir(ctx, "/")
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, e := range entries {
		if e.IsDir && e.ID != "" && e.ID != "/" {
			paths = append(paths, cleanCD2Path(e.ID))
		}
	}
	return paths, nil
}

func (c *Cd2Client) resolveCloudTargets(ctx context.Context) []cd2CloudTarget {
	if apis, err := c.listCloudAPIs(ctx); err == nil && len(apis) > 0 {
		targets := make([]cd2CloudTarget, 0, len(apis))
		for _, a := range apis {
			targets = append(targets, cd2CloudTarget{
				CloudName:      a.Name,
				CloudAccountID: a.UserName,
				Path:           cleanCD2Path(a.Path),
			})
		}
		return targets
	}
	return []cd2CloudTarget{{Path: "/"}}
}

func convertCD2OfflineFiles(files []cd2OfflineFile) []OfflineTask {
	tasks := make([]OfflineTask, 0, len(files))
	for _, f := range files {
		tasks = append(tasks, OfflineTask{
			InfoHash:   f.InfoHash,
			Name:       f.Name,
			Size:       int64(f.Size),
			Status:     int(f.Status),
			StatusText: mapCD2OfflineStatus(f.Status, f.PercentDone),
			Percent:    clampPercent(f.PercentDone),
			URL:        f.URL,
			FileID:     f.FileID,
			DirID:      f.ParentID,
			AddTime:    int64(f.AddTime),
		})
	}
	return tasks
}

func mapCD2OfflineStatus(status int32, percent float64) string {
	switch status {
	case 2: // OFFLINE_FINISHED
		return OfflineStatusDone
	case 3: // OFFLINE_ERROR
		return OfflineStatusFailed
	case 4: // OFFLINE_UNKNOWN
		if percent >= 100 {
			return OfflineStatusDone
		}
		return OfflineStatusRunning
	default: // 0 OFFLINE_INIT, 1 OFFLINE_DOWNLOADING
		return OfflineStatusRunning
	}
}

func hasCD2QuotaInfo(st *cd2OfflineStatus) bool {
	return st != nil && (st.Total > 0 || st.Quota > 0)
}

func offlineTaskDedupKey(t OfflineTask) string {
	if h := strings.ToLower(strings.TrimSpace(t.InfoHash)); h != "" {
		return "h:" + h
	}
	return "u:" + strings.TrimSpace(t.URL) + "|" + strings.TrimSpace(t.Name)
}

func isGRPCUnimplemented(err error) bool {
	if err == nil {
		return false
	}
	if st, ok := status.FromError(err); ok && st.Code() == codes.Unimplemented {
		return true
	}
	lower := strings.ToLower(err.Error())
	return strings.Contains(lower, "unimplemented") || strings.Contains(lower, "not implemented")
}

func isCD2AuthOrCancelErr(err error) bool {
	if err == nil {
		return false
	}
	if st, ok := status.FromError(err); ok {
		switch st.Code() {
		case codes.Unauthenticated, codes.PermissionDenied, codes.Canceled, codes.DeadlineExceeded:
			return true
		}
	}
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

func isCD2FatalErr(err error) bool {
	return isGRPCUnimplemented(err) || isCD2AuthOrCancelErr(err)
}

func wrapCD2OfflineErr(op string, err error) error {
	if err == nil {
		return nil
	}
	var stopErr *StopRunError
	if errors.As(err, &stopErr) {
		return err
	}
	if isGRPCUnimplemented(err) {
		return &StopRunError{
			Message: fmt.Sprintf("CloudDrive2 远端未实现 %s 接口，请确认 CD2 版本或当前网盘支持离线下载", op),
			Err:     err,
		}
	}
	if st, ok := status.FromError(err); ok {
		switch st.Code() {
		case codes.Unauthenticated, codes.PermissionDenied:
			return &StopRunError{Message: fmt.Sprintf("CloudDrive2 认证或权限不足 (%s)", op), Err: err}
		case codes.Canceled, codes.DeadlineExceeded:
			return &StopRunError{Message: fmt.Sprintf("CloudDrive2 %s 请求已取消或超时", op), Err: err}
		}
	}
	return wrapStopRun("CD2 "+op+"失败", err)
}

// --- CloudDrive2 Offline protowire helpers & messages ---

func consumeWireString(b []byte) (string, []byte, error) {
	v, n := protowire.ConsumeString(b)
	if n < 0 {
		return "", nil, protowire.ParseError(n)
	}
	return v, b[n:], nil
}

func consumeWireBytes(b []byte) ([]byte, []byte, error) {
	v, n := protowire.ConsumeBytes(b)
	if n < 0 {
		return nil, nil, protowire.ParseError(n)
	}
	return v, b[n:], nil
}

func consumeWireVarint(b []byte) (uint64, []byte, error) {
	v, n := protowire.ConsumeVarint(b)
	if n < 0 {
		return 0, nil, protowire.ParseError(n)
	}
	return v, b[n:], nil
}

func skipWireField(num protowire.Number, typ protowire.Type, b []byte) ([]byte, error) {
	n := protowire.ConsumeFieldValue(num, typ, b)
	if n < 0 {
		return nil, protowire.ParseError(n)
	}
	return b[n:], nil
}

func appendWireString(b []byte, num protowire.Number, v string) []byte {
	if v == "" {
		return b
	}
	b = protowire.AppendTag(b, num, protowire.BytesType)
	return protowire.AppendString(b, v)
}

func appendWireVarint(b []byte, num protowire.Number, v uint64) []byte {
	if v == 0 {
		return b
	}
	b = protowire.AppendTag(b, num, protowire.VarintType)
	return protowire.AppendVarint(b, v)
}

func appendWireBool(b []byte, num protowire.Number, v bool) []byte {
	if !v {
		return b
	}
	b = protowire.AppendTag(b, num, protowire.VarintType)
	return protowire.AppendVarint(b, 1)
}

type cd2Empty struct{}

func (cd2Empty) marshalWire() []byte        { return nil }
func (cd2Empty) unmarshalWire([]byte) error { return nil }

type cd2AddOfflineFileRequest struct {
	URLs                 string
	ToFolder             string
	CheckFolderAfterSecs uint64
}

func (r cd2AddOfflineFileRequest) marshalWire() []byte {
	var b []byte
	b = appendWireString(b, 1, r.URLs)
	b = appendWireString(b, 2, r.ToFolder)
	b = appendWireVarint(b, 3, r.CheckFolderAfterSecs)
	return b
}

func (r *cd2AddOfflineFileRequest) unmarshalWire(b []byte) error {
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return protowire.ParseError(n)
		}
		b = b[n:]
		var err error
		switch {
		case num == 1 && typ == protowire.BytesType:
			r.URLs, b, err = consumeWireString(b)
		case num == 2 && typ == protowire.BytesType:
			r.ToFolder, b, err = consumeWireString(b)
		case num == 3 && typ == protowire.VarintType:
			r.CheckFolderAfterSecs, b, err = consumeWireVarint(b)
		default:
			b, err = skipWireField(num, typ, b)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

type cd2OfflineFileRequest struct {
	Path         string
	ForceRefresh bool
}

func (r cd2OfflineFileRequest) marshalWire() []byte {
	var b []byte
	b = appendWireString(b, 1, r.Path)
	b = appendWireBool(b, 2, r.ForceRefresh)
	return b
}

func (r *cd2OfflineFileRequest) unmarshalWire(b []byte) error {
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return protowire.ParseError(n)
		}
		b = b[n:]
		var err error
		switch {
		case num == 1 && typ == protowire.BytesType:
			r.Path, b, err = consumeWireString(b)
		case num == 2 && typ == protowire.VarintType:
			var v uint64
			v, b, err = consumeWireVarint(b)
			r.ForceRefresh = v != 0
		default:
			b, err = skipWireField(num, typ, b)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

type cd2OfflineStatus struct {
	Quota uint32
	Total uint32
}

func (s cd2OfflineStatus) marshalWire() []byte {
	var b []byte
	b = appendWireVarint(b, 1, uint64(s.Quota))
	b = appendWireVarint(b, 2, uint64(s.Total))
	return b
}

func (s *cd2OfflineStatus) unmarshalWire(b []byte) error {
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return protowire.ParseError(n)
		}
		b = b[n:]
		var err error
		switch {
		case num == 1 && typ == protowire.VarintType:
			var v uint64
			v, b, err = consumeWireVarint(b)
			s.Quota = uint32(v)
		case num == 2 && typ == protowire.VarintType:
			var v uint64
			v, b, err = consumeWireVarint(b)
			s.Total = uint32(v)
		default:
			b, err = skipWireField(num, typ, b)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

type cd2OfflineFile struct {
	Name        string
	Size        uint64
	URL         string
	Status      int32
	InfoHash    string
	FileID      string
	AddTime     uint64
	ParentID    string
	PercentDone float64
}

func (f cd2OfflineFile) marshalWire() []byte {
	var b []byte
	b = appendWireString(b, 1, f.Name)
	b = appendWireVarint(b, 2, f.Size)
	b = appendWireString(b, 3, f.URL)
	b = appendWireVarint(b, 4, uint64(f.Status))
	b = appendWireString(b, 5, f.InfoHash)
	b = appendWireString(b, 6, f.FileID)
	b = appendWireVarint(b, 7, f.AddTime)
	b = appendWireString(b, 8, f.ParentID)
	if f.PercentDone != 0 {
		b = protowire.AppendTag(b, 9, protowire.Fixed64Type)
		b = protowire.AppendFixed64(b, math.Float64bits(f.PercentDone))
	}
	return b
}

func (f *cd2OfflineFile) unmarshalWire(b []byte) error {
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return protowire.ParseError(n)
		}
		b = b[n:]
		var err error
		switch {
		case num == 1 && typ == protowire.BytesType:
			f.Name, b, err = consumeWireString(b)
		case num == 2 && typ == protowire.VarintType:
			f.Size, b, err = consumeWireVarint(b)
		case num == 3 && typ == protowire.BytesType:
			f.URL, b, err = consumeWireString(b)
		case num == 4 && typ == protowire.VarintType:
			var v uint64
			v, b, err = consumeWireVarint(b)
			f.Status = int32(v)
		case num == 5 && typ == protowire.BytesType:
			f.InfoHash, b, err = consumeWireString(b)
		case num == 6 && typ == protowire.BytesType:
			f.FileID, b, err = consumeWireString(b)
		case num == 7 && typ == protowire.VarintType:
			f.AddTime, b, err = consumeWireVarint(b)
		case num == 8 && typ == protowire.BytesType:
			f.ParentID, b, err = consumeWireString(b)
		case num == 9 && typ == protowire.Fixed64Type:
			v, fn := protowire.ConsumeFixed64(b)
			if fn < 0 {
				return protowire.ParseError(fn)
			}
			b = b[fn:]
			f.PercentDone = math.Float64frombits(v)
		default:
			// Unknown fields (including field 10 peers) are safely skipped and never stored.
			b, err = skipWireField(num, typ, b)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

type cd2OfflineFileListResult struct {
	OfflineFiles []cd2OfflineFile
	Status       *cd2OfflineStatus
}

func (r cd2OfflineFileListResult) marshalWire() []byte {
	var b []byte
	for _, f := range r.OfflineFiles {
		b = protowire.AppendTag(b, 1, protowire.BytesType)
		b = protowire.AppendBytes(b, f.marshalWire())
	}
	if r.Status != nil {
		b = protowire.AppendTag(b, 2, protowire.BytesType)
		b = protowire.AppendBytes(b, r.Status.marshalWire())
	}
	return b
}

func (r *cd2OfflineFileListResult) unmarshalWire(b []byte) error {
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return protowire.ParseError(n)
		}
		b = b[n:]
		var err error
		switch {
		case num == 1 && typ == protowire.BytesType:
			var sub []byte
			sub, b, err = consumeWireBytes(b)
			if err == nil {
				var f cd2OfflineFile
				if err = f.unmarshalWire(sub); err == nil {
					r.OfflineFiles = append(r.OfflineFiles, f)
				}
			}
		case num == 2 && typ == protowire.BytesType:
			var sub []byte
			sub, b, err = consumeWireBytes(b)
			if err == nil {
				if r.Status == nil {
					r.Status = &cd2OfflineStatus{}
				}
				err = r.Status.unmarshalWire(sub)
			}
		default:
			b, err = skipWireField(num, typ, b)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

type cd2RemoveOfflineFilesRequest struct {
	CloudName      string
	CloudAccountID string
	DeleteFiles    bool
	InfoHashes     []string
	Path           string
}

func (r cd2RemoveOfflineFilesRequest) marshalWire() []byte {
	var b []byte
	b = appendWireString(b, 1, r.CloudName)
	b = appendWireString(b, 2, r.CloudAccountID)
	b = appendWireBool(b, 3, r.DeleteFiles)
	for _, h := range r.InfoHashes {
		b = protowire.AppendTag(b, 4, protowire.BytesType)
		b = protowire.AppendString(b, h)
	}
	b = appendWireString(b, 5, r.Path)
	return b
}

func (r *cd2RemoveOfflineFilesRequest) unmarshalWire(b []byte) error {
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return protowire.ParseError(n)
		}
		b = b[n:]
		var err error
		switch {
		case num == 1 && typ == protowire.BytesType:
			r.CloudName, b, err = consumeWireString(b)
		case num == 2 && typ == protowire.BytesType:
			r.CloudAccountID, b, err = consumeWireString(b)
		case num == 3 && typ == protowire.VarintType:
			var v uint64
			v, b, err = consumeWireVarint(b)
			r.DeleteFiles = v != 0
		case num == 4 && typ == protowire.BytesType:
			var v string
			v, b, err = consumeWireString(b)
			if err == nil {
				r.InfoHashes = append(r.InfoHashes, v)
			}
		case num == 5 && typ == protowire.BytesType:
			r.Path, b, err = consumeWireString(b)
		default:
			b, err = skipWireField(num, typ, b)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

type cd2ClearOfflineFileRequest struct {
	CloudName      string
	CloudAccountID string
	Filter         int32
	DeleteFiles    bool
	Path           string
}

func (r cd2ClearOfflineFileRequest) marshalWire() []byte {
	var b []byte
	b = appendWireString(b, 1, r.CloudName)
	b = appendWireString(b, 2, r.CloudAccountID)
	b = appendWireVarint(b, 3, uint64(r.Filter))
	b = appendWireBool(b, 4, r.DeleteFiles)
	b = appendWireString(b, 5, r.Path)
	return b
}

func (r *cd2ClearOfflineFileRequest) unmarshalWire(b []byte) error {
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return protowire.ParseError(n)
		}
		b = b[n:]
		var err error
		switch {
		case num == 1 && typ == protowire.BytesType:
			r.CloudName, b, err = consumeWireString(b)
		case num == 2 && typ == protowire.BytesType:
			r.CloudAccountID, b, err = consumeWireString(b)
		case num == 3 && typ == protowire.VarintType:
			var v uint64
			v, b, err = consumeWireVarint(b)
			r.Filter = int32(v)
		case num == 4 && typ == protowire.VarintType:
			var v uint64
			v, b, err = consumeWireVarint(b)
			r.DeleteFiles = v != 0
		case num == 5 && typ == protowire.BytesType:
			r.Path, b, err = consumeWireString(b)
		default:
			b, err = skipWireField(num, typ, b)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

type cd2CloudAPI struct {
	Name     string
	UserName string
	Path     string
}

func (a cd2CloudAPI) marshalWire() []byte {
	var b []byte
	b = appendWireString(b, 1, a.Name)
	b = appendWireString(b, 2, a.UserName)
	b = appendWireString(b, 10, a.Path)
	return b
}

func (a *cd2CloudAPI) unmarshalWire(b []byte) error {
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return protowire.ParseError(n)
		}
		b = b[n:]
		var err error
		switch {
		case num == 1 && typ == protowire.BytesType:
			a.Name, b, err = consumeWireString(b)
		case num == 2 && typ == protowire.BytesType:
			a.UserName, b, err = consumeWireString(b)
		case num == 10 && typ == protowire.BytesType:
			a.Path, b, err = consumeWireString(b)
		default:
			b, err = skipWireField(num, typ, b)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

type cd2CloudAPIList struct {
	APIs []cd2CloudAPI
}

func (l cd2CloudAPIList) marshalWire() []byte {
	var b []byte
	for _, a := range l.APIs {
		b = protowire.AppendTag(b, 1, protowire.BytesType)
		b = protowire.AppendBytes(b, a.marshalWire())
	}
	return b
}

func (l *cd2CloudAPIList) unmarshalWire(b []byte) error {
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return protowire.ParseError(n)
		}
		b = b[n:]
		if num == 1 && typ == protowire.BytesType {
			sub, rest, err := consumeWireBytes(b)
			if err != nil {
				return err
			}
			b = rest
			var a cd2CloudAPI
			if err := a.unmarshalWire(sub); err != nil {
				return err
			}
			l.APIs = append(l.APIs, a)
			continue
		}
		var err error
		b, err = skipWireField(num, typ, b)
		if err != nil {
			return err
		}
	}
	return nil
}
