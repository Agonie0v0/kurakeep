package storage

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protowire"
)

const cd2OfflineRPCTimeout = 8 * time.Second

const (
	cd2MethodAddOfflineFiles        = "/clouddrive.CloudDriveFileSrv/AddOfflineFiles"
	cd2MethodListOfflineFilesByPath = "/clouddrive.CloudDriveFileSrv/ListOfflineFilesByPath"
	cd2MethodListAllOfflineFiles    = "/clouddrive.CloudDriveFileSrv/ListAllOfflineFiles"
	cd2MethodGetOfflineQuotaInfo    = "/clouddrive.CloudDriveFileSrv/GetOfflineQuotaInfo"
	cd2MethodRestartOfflineTask     = "/clouddrive.CloudDriveFileSrv/RestartOfflineTask"
	cd2MethodRemoveOfflineFiles     = "/clouddrive.CloudDriveFileSrv/RemoveOfflineFiles"
	cd2MethodClearOfflineFiles      = "/clouddrive.CloudDriveFileSrv/ClearOfflineFiles"
	cd2MethodGetAllCloudApis        = "/clouddrive.CloudDriveFileSrv/GetAllCloudApis"
)

var (
	_ OfflineClient      = (*Cd2Client)(nil)
	_ OfflinePathLister  = (*Cd2Client)(nil)
	_ OfflineRetryClient = (*Cd2Client)(nil)
)

// ListOfflineTasks lists offline download tasks from CloudDrive2 via ListOfflineFilesByPath.
func (c *Cd2Client) ListOfflineTasks(ctx context.Context) (OfflineListResult, error) {
	return c.ListOfflineTasksInPaths(ctx, nil)
}

// ListOfflineTasksInPaths lists offline download tasks from CloudDrive2, probing discovered
// cloud mounts as well as caller-supplied candidate paths (e.g. configured inbox directories).
func (c *Cd2Client) ListOfflineTasksInPaths(ctx context.Context, candidatePaths []string) (OfflineListResult, error) {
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
	if rootErr != nil && isCD2GlobalFatalErr(rootErr) {
		return OfflineListResult{}, wrapCD2OfflineErr("ListOfflineFilesByPath", rootErr)
	}
	if rootErr == nil && (len(rootResp.OfflineFiles) > 0 || hasCD2QuotaInfo(rootResp.Status)) {
		res.Tasks = convertCD2OfflineFilesWithTarget(rootResp.OfflineFiles, cd2CloudTarget{Path: "/"})
		if rootResp.Status != nil {
			res.QuotaTotal = int(rootResp.Status.Total)
			res.QuotaRemain = int(rootResp.Status.Quota)
			used := res.QuotaTotal - res.QuotaRemain
			if used < 0 {
				used = 0
			}
			res.Quota = &OfflineQuota{Total: res.QuotaTotal, Used: used, Left: res.QuotaRemain}
		}
		return res, nil
	}

	// Real CD2 returns Unimplemented (BaseFsApi) or InvalidArgument for "/".
	// Discover child cloud roots and combine with configured candidate inbox paths.
	targets, probeErr := c.collectOfflineTargets(ctx, candidatePaths)
	if probeErr != nil {
		return OfflineListResult{}, probeErr
	}
	if len(targets) == 0 {
		if rootErr == nil {
			return res, nil
		}
		return OfflineListResult{}, wrapCD2OfflineErr("ListOfflineFilesByPath", rootErr)
	}

	seen := make(map[string]struct{})
	succeededAccounts := make(map[string]struct{})
	listAllQueried := make(map[string]struct{})
	quotaQueried := make(map[string]struct{})
	quotaByAccount := make(map[string]OfflineQuota)
	var quotaOrder []string
	var anyOK bool
	var lastErr error
	var failedDetails []string

	for _, target := range targets {
		if err := checkContextCanceled(ctx); err != nil {
			return OfflineListResult{}, err
		}

		preAcctKey := cd2QuotaAccountKey(target)
		preRootKey := cd2RootMountKey(target.Path)
		if _, ok := succeededAccounts[preAcctKey]; ok {
			continue
		}
		if _, ok := succeededAccounts[preRootKey]; ok {
			continue
		}

		pathOK, files, st, pathErr := c.probeOfflineTarget(ctx, &target, listAllQueried)
		if pathErr != nil && isCD2GlobalFatalErr(pathErr) {
			return OfflineListResult{}, wrapCD2OfflineErr("ListOfflineFilesByPath", pathErr)
		}
		if !pathOK {
			lastErr = pathErr
			failedDetails = append(failedDetails, fmt.Sprintf("%s: %s", target.Path, compactCD2ErrText(pathErr)))
			continue
		}

		anyOK = true
		acctKey := cd2QuotaAccountKey(target)
		succeededAccounts[preAcctKey] = struct{}{}
		succeededAccounts[preRootKey] = struct{}{}
		succeededAccounts[acctKey] = struct{}{}

		for _, t := range convertCD2OfflineFilesWithTarget(files, target) {
			key := offlineTaskDedupKey(t)
			if _, ok := seen[key]; ok {
				continue
			}
			seen[key] = struct{}{}
			res.Tasks = append(res.Tasks, t)
		}

		// Record quota once per cloud account/mount so multiple inbox subpaths don't double-count.
		if _, recorded := quotaByAccount[acctKey]; !recorded {
			if q, ok := c.resolveTargetQuota(ctx, target, st, quotaQueried); ok {
				quotaByAccount[acctKey] = q
				quotaOrder = append(quotaOrder, acctKey)
			}
		}
	}

	if len(quotaOrder) > 0 {
		var totalSum, usedSum, leftSum int
		for _, k := range quotaOrder {
			q := quotaByAccount[k]
			totalSum += q.Total
			usedSum += q.Used
			leftSum += q.Left
		}
		res.QuotaTotal = totalSum
		res.QuotaRemain = leftSum
		res.Quota = &OfflineQuota{Total: totalSum, Used: usedSum, Left: leftSum}
	}

	if !anyOK {
		if rootErr == nil {
			return res, nil
		}
		if len(failedDetails) > 0 {
			return OfflineListResult{}, &StopRunError{
				Message: fmt.Sprintf("CD2 离线任务查询失败（全部 %d 个路径均不可用）: %s", len(targets), strings.Join(failedDetails, "; ")),
				Err:     lastErr,
			}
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
	if strings.TrimSpace(targetDirRef) == "" || cleanCD2Path(toFolder) == "/" {
		return nil, &StopRunError{Message: "离线下载不能保存到根目录 /，请选择具体网盘目录或先配置收件箱"}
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

// GetOfflineQuotaInfo queries CloudDrive2 GetOfflineQuotaInfo for a cloud account or path.
func (c *Cd2Client) GetOfflineQuotaInfo(ctx context.Context, cloudName, cloudAccountID, pathRef string) (*OfflineQuota, error) {
	if err := checkContextCanceled(ctx); err != nil {
		return nil, err
	}
	if c == nil || c.conn == nil {
		return nil, &StopRunError{Message: "CloudDrive2 客户端未初始化"}
	}
	p := ""
	if strings.TrimSpace(pathRef) != "" {
		p = cleanCD2Path(pathRef)
	}
	cloudName = strings.TrimSpace(cloudName)
	cloudAccountID = strings.TrimSpace(cloudAccountID)
	if (cloudName == "" || cloudAccountID == "") && p != "" && p != "/" {
		cn, ca := c.resolveCloudAccountForPath(ctx, p)
		if cloudName == "" {
			cloudName = cn
		}
		if cloudAccountID == "" {
			cloudAccountID = ca
		}
	}
	callCtx, cancel := c.offlineCallContext(ctx)
	defer cancel()

	req := cd2OfflineQuotaRequest{
		CloudName:      cloudName,
		CloudAccountID: cloudAccountID,
		Path:           p,
	}
	var resp cd2OfflineQuotaInfo
	if err := c.conn.Invoke(callCtx, cd2MethodGetOfflineQuotaInfo, &req, &resp); err != nil {
		return nil, wrapCD2OfflineErr("GetOfflineQuotaInfo", err)
	}
	return &OfflineQuota{
		Total: int(resp.Total),
		Used:  int(resp.Used),
		Left:  int(resp.Left),
	}, nil
}

// RestartOfflineTask retries a failed offline task on CloudDrive2 via RestartOfflineTask.
func (c *Cd2Client) RestartOfflineTask(ctx context.Context, params OfflineRetryParams) error {
	if err := checkContextCanceled(ctx); err != nil {
		return err
	}
	if c == nil || c.conn == nil {
		return &StopRunError{Message: "CloudDrive2 客户端未初始化"}
	}

	infoHash := strings.TrimSpace(params.InfoHash)
	rawURL := strings.TrimSpace(params.URL)
	if infoHash == "" && rawURL == "" {
		return &StopRunError{Message: "重试离线任务缺少 info_hash 或下载链接"}
	}

	cloudName := strings.TrimSpace(params.CloudName)
	cloudAccountID := strings.TrimSpace(params.CloudAccountID)
	parentID := strings.TrimSpace(params.ParentID)
	savePath := strings.TrimSpace(params.SavePath)
	if savePath != "" {
		savePath = cleanCD2Path(savePath)
	} else if strings.HasPrefix(parentID, "/") {
		savePath = cleanCD2Path(parentID)
	}

	if cloudName == "" || cloudAccountID == "" {
		lookupPath := savePath
		if lookupPath == "" && strings.HasPrefix(parentID, "/") {
			lookupPath = cleanCD2Path(parentID)
		}
		if lookupPath != "" && lookupPath != "/" {
			cn, ca := c.resolveCloudAccountForPath(ctx, lookupPath)
			if cloudName == "" {
				cloudName = cn
			}
			if cloudAccountID == "" {
				cloudAccountID = ca
			}
		}
	}

	callCtx, cancel := c.callContext(ctx)
	defer cancel()

	req := cd2RestartOfflineFileRequest{
		CloudName:      cloudName,
		CloudAccountID: cloudAccountID,
		InfoHash:       infoHash,
		URL:            rawURL,
		ParentID:       parentID,
		Path:           savePath,
	}
	var resp cd2RestartOfflineResult
	if err := c.conn.Invoke(callCtx, cd2MethodRestartOfflineTask, &req, &resp); err != nil {
		return wrapCD2OfflineErr("RestartOfflineTask", err)
	}
	if (resp.HasSuccess && !resp.Success) || strings.TrimSpace(resp.ErrorMessage) != "" {
		msg := strings.TrimSpace(resp.ErrorMessage)
		if msg == "" {
			msg = "未知错误"
		}
		return &StopRunError{Message: fmt.Sprintf("CD2 重试离线任务失败: %s", msg)}
	}
	return nil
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
			if isCD2GlobalFatalErr(err) {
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
			if isCD2GlobalFatalErr(err) {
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

func (c *Cd2Client) collectOfflineTargets(ctx context.Context, candidatePaths []string) ([]cd2CloudTarget, error) {
	var targets []cd2CloudTarget
	seenPaths := make(map[string]struct{})
	var apiTargets []cd2CloudTarget

	apis, apiErr := c.listCloudAPIs(ctx)
	if apiErr != nil && isCD2AuthUnavailableOrCancelErr(apiErr) {
		return nil, wrapCD2OfflineErr("GetAllCloudApis", apiErr)
	}
	for _, a := range apis {
		p := cleanCD2Path(a.Path)
		if p == "/" {
			continue
		}
		t := cd2CloudTarget{
			CloudName:      strings.TrimSpace(a.Name),
			CloudAccountID: strings.TrimSpace(a.UserName),
			Path:           p,
		}
		apiTargets = append(apiTargets, t)
		if _, ok := seenPaths[p]; !ok {
			seenPaths[p] = struct{}{}
			targets = append(targets, t)
		}
	}

	if len(targets) == 0 {
		dirCtx, dirCancel := withTimeoutCap(ctx, cd2OfflineRPCTimeout)
		entries, dirErr := c.ListDir(dirCtx, "/")
		dirCancel()
		if dirErr != nil && isCD2AuthUnavailableOrCancelErr(dirErr) {
			return nil, wrapCD2OfflineErr("ListDir", dirErr)
		}
		if dirErr == nil {
			for _, e := range entries {
				if !e.IsDir || e.ID == "" {
					continue
				}
				p := cleanCD2Path(e.ID)
				if p == "/" {
					continue
				}
				if _, ok := seenPaths[p]; !ok {
					seenPaths[p] = struct{}{}
					targets = append(targets, cd2CloudTarget{Path: p})
				}
			}
		}
	}

	for _, raw := range candidatePaths {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		p := cleanCD2Path(raw)
		if p == "/" {
			continue
		}
		if _, ok := seenPaths[p]; ok {
			continue
		}
		seenPaths[p] = struct{}{}
		t := cd2CloudTarget{Path: p}
		// Match longest discovered cloud mount prefix so candidate inbox paths inherit cloudName/cloudAccountId.
		bestLen := -1
		for _, api := range apiTargets {
			if p == api.Path || strings.HasPrefix(p, api.Path+"/") {
				if len(api.Path) > bestLen {
					bestLen = len(api.Path)
					t.CloudName = api.CloudName
					t.CloudAccountID = api.CloudAccountID
				}
			}
		}
		targets = append(targets, t)
	}
	return targets, nil
}

func (c *Cd2Client) probeOfflineTarget(ctx context.Context, target *cd2CloudTarget, listAllQueried map[string]struct{}) (bool, []cd2OfflineFile, *cd2OfflineStatus, error) {
	resp, err := c.listOfflineByPath(ctx, target.Path)
	if err != nil && isCD2GlobalFatalErr(err) {
		return false, nil, nil, err
	}
	if err == nil && len(resp.OfflineFiles) > 0 {
		return true, resp.OfflineFiles, resp.Status, nil
	}

	pathOK := err == nil
	files := resp.OfflineFiles
	st := resp.Status
	pathErr := err

	// If ListOfflineFilesByPath returned empty or path-level unsupported error, try FindFileByPath + ListAllOfflineFiles.
	if target.CloudName == "" || target.CloudAccountID == "" {
		cn, ca := c.resolveCloudAccountForPath(ctx, target.Path)
		if target.CloudName == "" {
			target.CloudName = cn
		}
		if target.CloudAccountID == "" {
			target.CloudAccountID = ca
		}
	}
	if target.CloudName != "" {
		listAllKey := target.CloudName + "|" + target.CloudAccountID
		if _, queried := listAllQueried[listAllKey]; !queried {
			listAllQueried[listAllKey] = struct{}{}
			allFiles, allStatus, allErr := c.listAllOfflineFiles(ctx, target.CloudName, target.CloudAccountID, target.Path)
			if allErr != nil && isCD2GlobalFatalErr(allErr) {
				return false, nil, nil, allErr
			}
			if allErr == nil {
				pathOK = true
				if len(allFiles) > 0 {
					files = allFiles
				}
				if st == nil && allStatus != nil {
					st = allStatus
				}
			} else if !pathOK && pathErr == nil {
				pathErr = allErr
			}
		}
	}
	return pathOK, files, st, pathErr
}

func (c *Cd2Client) listAllOfflineFiles(ctx context.Context, cloudName, cloudAccountID, pathRef string) ([]cd2OfflineFile, *cd2OfflineStatus, error) {
	const maxPages = 3
	var allFiles []cd2OfflineFile
	var statusOut *cd2OfflineStatus
	seen := make(map[string]struct{})

	for page := uint32(1); page <= maxPages; page++ {
		if err := checkContextCanceled(ctx); err != nil {
			return nil, nil, err
		}
		callCtx, cancel := c.offlineCallContext(ctx)
		req := cd2OfflineFileListAllRequest{
			CloudName:      cloudName,
			CloudAccountID: cloudAccountID,
			Page:           page,
			Path:           cleanCD2Path(pathRef),
		}
		var resp cd2OfflineFileListAllResult
		err := c.conn.Invoke(callCtx, cd2MethodListAllOfflineFiles, &req, &resp)
		cancel()
		if err != nil {
			return nil, nil, err
		}
		if statusOut == nil && resp.Status != nil {
			statusOut = resp.Status
		}
		if resp.PageNo > 0 && resp.PageNo < page {
			break
		}
		newCount := 0
		for _, f := range resp.OfflineFiles {
			k := offlineFileWireDedupKey(f)
			if _, ok := seen[k]; ok {
				continue
			}
			seen[k] = struct{}{}
			allFiles = append(allFiles, f)
			newCount++
		}
		if newCount == 0 || resp.PageCount == 0 || page >= resp.PageCount {
			break
		}
	}
	return allFiles, statusOut, nil
}

func offlineFileWireDedupKey(f cd2OfflineFile) string {
	if h := strings.ToLower(strings.TrimSpace(f.InfoHash)); h != "" {
		return "h:" + h
	}
	return "u:" + strings.TrimSpace(f.URL) + "|" + strings.TrimSpace(f.Name)
}

func (c *Cd2Client) resolveCloudAccountForPath(ctx context.Context, targetPath string) (string, string) {
	p := cleanCD2Path(targetPath)
	if p != "/" {
		findCtx, cancel := withTimeoutCap(ctx, cd2OfflineRPCTimeout)
		info, err := c.FindFileInfo(findCtx, p)
		cancel()
		if err == nil && info != nil && info.CloudName != "" {
			return info.CloudName, info.CloudAccountID
		}
	}
	if apis, err := c.listCloudAPIs(ctx); err == nil {
		bestLen := -1
		var name, accountID string
		for _, a := range apis {
			ap := cleanCD2Path(a.Path)
			if ap == "/" {
				continue
			}
			if p == ap || strings.HasPrefix(p, ap+"/") {
				if len(ap) > bestLen {
					bestLen = len(ap)
					name = strings.TrimSpace(a.Name)
					accountID = strings.TrimSpace(a.UserName)
				}
			}
		}
		return name, accountID
	}
	return "", ""
}

func (c *Cd2Client) resolveTargetQuota(ctx context.Context, target cd2CloudTarget, st *cd2OfflineStatus, quotaQueried map[string]struct{}) (OfflineQuota, bool) {
	if hasCD2QuotaInfo(st) {
		total := int(st.Total)
		left := int(st.Quota)
		used := total - left
		if used < 0 {
			used = 0
		}
		return OfflineQuota{Total: total, Used: used, Left: left}, true
	}
	if target.CloudName != "" {
		acctKey := cd2QuotaAccountKey(target)
		if _, queried := quotaQueried[acctKey]; !queried {
			quotaQueried[acctKey] = struct{}{}
			if q, err := c.GetOfflineQuotaInfo(ctx, target.CloudName, target.CloudAccountID, target.Path); err == nil && q != nil {
				if q.Total != 0 || q.Used != 0 || q.Left != 0 {
					return *q, true
				}
			}
		}
	}
	return OfflineQuota{}, false
}

func cd2RootMountKey(targetPath string) string {
	p := cleanCD2Path(targetPath)
	trimmed := strings.TrimPrefix(p, "/")
	if idx := strings.IndexByte(trimmed, '/'); idx >= 0 {
		trimmed = trimmed[:idx]
	}
	return "root:/" + trimmed
}

func cd2QuotaAccountKey(target cd2CloudTarget) string {
	if target.CloudName != "" {
		return "cloud:" + target.CloudName + "|" + target.CloudAccountID
	}
	return cd2RootMountKey(target.Path)
}

func withTimeoutCap(ctx context.Context, capDur time.Duration) (context.Context, context.CancelFunc) {
	if ctx == nil {
		ctx = context.Background()
	}
	if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) <= capDur {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, capDur)
}

func (c *Cd2Client) offlineCallContext(ctx context.Context) (context.Context, context.CancelFunc) {
	if ctx == nil {
		ctx = context.Background()
	}
	if c.token != "" {
		ctx = metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+c.token)
	}
	return withTimeoutCap(ctx, cd2OfflineRPCTimeout)
}

func (c *Cd2Client) listOfflineByPath(ctx context.Context, pathRef string) (cd2OfflineFileListResult, error) {
	callCtx, cancel := c.offlineCallContext(ctx)
	defer cancel()

	var resp cd2OfflineFileListResult
	req := cd2OfflineFileRequest{Path: cleanCD2Path(pathRef)}
	if err := c.conn.Invoke(callCtx, cd2MethodListOfflineFilesByPath, &req, &resp); err != nil {
		return cd2OfflineFileListResult{}, err
	}
	return resp, nil
}

func (c *Cd2Client) listCloudAPIs(ctx context.Context) ([]cd2CloudAPI, error) {
	callCtx, cancel := c.offlineCallContext(ctx)
	defer cancel()

	var resp cd2CloudAPIList
	if err := c.conn.Invoke(callCtx, cd2MethodGetAllCloudApis, cd2Empty{}, &resp); err != nil {
		return nil, err
	}
	return resp.APIs, nil
}

func (c *Cd2Client) discoverCloudPaths(ctx context.Context) ([]string, error) {
	targets, err := c.collectOfflineTargets(ctx, nil)
	if err != nil {
		return nil, err
	}
	paths := make([]string, 0, len(targets))
	for _, t := range targets {
		paths = append(paths, t.Path)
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
	return convertCD2OfflineFilesWithTarget(files, cd2CloudTarget{})
}

func convertCD2OfflineFilesWithTarget(files []cd2OfflineFile, target cd2CloudTarget) []OfflineTask {
	tasks := make([]OfflineTask, 0, len(files))
	for _, f := range files {
		savePath := ""
		if strings.HasPrefix(strings.TrimSpace(f.ParentID), "/") {
			savePath = cleanCD2Path(f.ParentID)
		} else if target.Path != "" && target.Path != "/" {
			savePath = cleanCD2Path(target.Path)
		}
		tasks = append(tasks, OfflineTask{
			InfoHash:       f.InfoHash,
			Name:           f.Name,
			Size:           int64(f.Size),
			Status:         int(f.Status),
			StatusText:     mapCD2OfflineStatus(f.Status, f.PercentDone),
			Percent:        clampPercent(f.PercentDone),
			URL:            f.URL,
			FileID:         f.FileID,
			DirID:          f.ParentID,
			AddTime:        int64(f.AddTime),
			CloudName:      target.CloudName,
			CloudAccountID: target.CloudAccountID,
			ParentID:       f.ParentID,
			SavePath:       savePath,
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

func isCD2AuthUnavailableOrCancelErr(err error) bool {
	if err == nil {
		return false
	}
	if st, ok := status.FromError(err); ok {
		switch st.Code() {
		case codes.Unauthenticated, codes.Unavailable, codes.Canceled, codes.DeadlineExceeded:
			return true
		}
	}
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

func isCD2AuthOrCancelErr(err error) bool {
	if err == nil {
		return false
	}
	if st, ok := status.FromError(err); ok {
		switch st.Code() {
		case codes.Unauthenticated, codes.PermissionDenied, codes.Unavailable, codes.Canceled, codes.DeadlineExceeded:
			return true
		}
	}
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

// isCD2GlobalFatalErr matches global auth, permission, network reachability, and cancellation errors
// that must abort offline probing across all paths, while treating per-path/BaseFsApi errors
// (such as Unimplemented, InvalidArgument, FailedPrecondition, NotFound) as non-fatal.
func isCD2GlobalFatalErr(err error) bool {
	return isCD2AuthOrCancelErr(err)
}

func compactCD2ErrText(err error) string {
	if err == nil {
		return ""
	}
	if st, ok := status.FromError(err); ok && st.Message() != "" {
		return st.Message()
	}
	return err.Error()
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
		case codes.Unavailable:
			return &StopRunError{Message: fmt.Sprintf("CloudDrive2 服务不可达 (%s): %s", op, st.Message()), Err: err}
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
	NickName string
	IsLocked bool
	Path     string
	ReadOnly bool
}

func (a cd2CloudAPI) marshalWire() []byte {
	var b []byte
	b = appendWireString(b, 1, a.Name)
	b = appendWireString(b, 2, a.UserName)
	b = appendWireString(b, 3, a.NickName)
	b = appendWireBool(b, 4, a.IsLocked)
	b = appendWireString(b, 10, a.Path)
	b = appendWireBool(b, 12, a.ReadOnly)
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
		case num == 3 && typ == protowire.BytesType:
			a.NickName, b, err = consumeWireString(b)
		case num == 4 && typ == protowire.VarintType:
			var v uint64
			v, b, err = consumeWireVarint(b)
			a.IsLocked = v != 0
		case num == 10 && typ == protowire.BytesType:
			a.Path, b, err = consumeWireString(b)
		case num == 12 && typ == protowire.VarintType:
			var v uint64
			v, b, err = consumeWireVarint(b)
			a.ReadOnly = v != 0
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

type cd2OfflineFileListAllRequest struct {
	CloudName      string
	CloudAccountID string
	Page           uint32
	Path           string
}

func (r cd2OfflineFileListAllRequest) marshalWire() []byte {
	var b []byte
	b = appendWireString(b, 1, r.CloudName)
	b = appendWireString(b, 2, r.CloudAccountID)
	b = appendWireVarint(b, 3, uint64(r.Page))
	b = appendWireString(b, 4, r.Path)
	return b
}

func (r *cd2OfflineFileListAllRequest) unmarshalWire(b []byte) error {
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
			r.Page = uint32(v)
		case num == 4 && typ == protowire.BytesType:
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

type cd2OfflineFileListAllResult struct {
	PageNo       uint32
	PageRowCount uint32
	PageCount    uint32
	TotalCount   uint32
	Status       *cd2OfflineStatus
	OfflineFiles []cd2OfflineFile
}

func (r cd2OfflineFileListAllResult) marshalWire() []byte {
	var b []byte
	b = appendWireVarint(b, 1, uint64(r.PageNo))
	b = appendWireVarint(b, 2, uint64(r.PageRowCount))
	b = appendWireVarint(b, 3, uint64(r.PageCount))
	b = appendWireVarint(b, 4, uint64(r.TotalCount))
	if r.Status != nil {
		b = protowire.AppendTag(b, 5, protowire.BytesType)
		b = protowire.AppendBytes(b, r.Status.marshalWire())
	}
	for _, f := range r.OfflineFiles {
		b = protowire.AppendTag(b, 6, protowire.BytesType)
		b = protowire.AppendBytes(b, f.marshalWire())
	}
	return b
}

func (r *cd2OfflineFileListAllResult) unmarshalWire(b []byte) error {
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
			r.PageNo = uint32(v)
		case num == 2 && typ == protowire.VarintType:
			var v uint64
			v, b, err = consumeWireVarint(b)
			r.PageRowCount = uint32(v)
		case num == 3 && typ == protowire.VarintType:
			var v uint64
			v, b, err = consumeWireVarint(b)
			r.PageCount = uint32(v)
		case num == 4 && typ == protowire.VarintType:
			var v uint64
			v, b, err = consumeWireVarint(b)
			r.TotalCount = uint32(v)
		case num == 5 && typ == protowire.BytesType:
			var sub []byte
			sub, b, err = consumeWireBytes(b)
			if err == nil {
				if r.Status == nil {
					r.Status = &cd2OfflineStatus{}
				}
				err = r.Status.unmarshalWire(sub)
			}
		case num == 6 && typ == protowire.BytesType:
			var sub []byte
			sub, b, err = consumeWireBytes(b)
			if err == nil {
				var f cd2OfflineFile
				if err = f.unmarshalWire(sub); err == nil {
					r.OfflineFiles = append(r.OfflineFiles, f)
				}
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

type cd2OfflineQuotaRequest struct {
	CloudName      string
	CloudAccountID string
	Path           string
}

func (r cd2OfflineQuotaRequest) marshalWire() []byte {
	var b []byte
	b = appendWireString(b, 1, r.CloudName)
	b = appendWireString(b, 2, r.CloudAccountID)
	b = appendWireString(b, 3, r.Path)
	return b
}

func (r *cd2OfflineQuotaRequest) unmarshalWire(b []byte) error {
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
		case num == 3 && typ == protowire.BytesType:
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

type cd2OfflineQuotaInfo struct {
	Total int32
	Used  int32
	Left  int32
}

func (q cd2OfflineQuotaInfo) marshalWire() []byte {
	var b []byte
	if q.Total != 0 {
		b = appendWireVarint(b, 1, uint64(int64(q.Total)))
	}
	if q.Used != 0 {
		b = appendWireVarint(b, 2, uint64(int64(q.Used)))
	}
	if q.Left != 0 {
		b = appendWireVarint(b, 3, uint64(int64(q.Left)))
	}
	return b
}

func (q *cd2OfflineQuotaInfo) unmarshalWire(b []byte) error {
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
			q.Total = int32(v)
		case num == 2 && typ == protowire.VarintType:
			var v uint64
			v, b, err = consumeWireVarint(b)
			q.Used = int32(v)
		case num == 3 && typ == protowire.VarintType:
			var v uint64
			v, b, err = consumeWireVarint(b)
			q.Left = int32(v)
		default:
			b, err = skipWireField(num, typ, b)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

type cd2RestartOfflineFileRequest struct {
	CloudName      string
	CloudAccountID string
	InfoHash       string
	URL            string
	ParentID       string
	Path           string
}

func (r cd2RestartOfflineFileRequest) marshalWire() []byte {
	var b []byte
	b = appendWireString(b, 1, r.CloudName)
	b = appendWireString(b, 2, r.CloudAccountID)
	b = appendWireString(b, 3, r.InfoHash)
	b = appendWireString(b, 4, r.URL)
	b = appendWireString(b, 5, r.ParentID)
	b = appendWireString(b, 6, r.Path)
	return b
}

func (r *cd2RestartOfflineFileRequest) unmarshalWire(b []byte) error {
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
		case num == 3 && typ == protowire.BytesType:
			r.InfoHash, b, err = consumeWireString(b)
		case num == 4 && typ == protowire.BytesType:
			r.URL, b, err = consumeWireString(b)
		case num == 5 && typ == protowire.BytesType:
			r.ParentID, b, err = consumeWireString(b)
		case num == 6 && typ == protowire.BytesType:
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

// cd2RestartOfflineResult decodes either google.protobuf.Empty (empty bytes -> success)
// or FileOperationResult (fields 1..3) seamlessly.
type cd2RestartOfflineResult struct {
	HasSuccess   bool
	Success      bool
	ErrorMessage string
}

func (r cd2RestartOfflineResult) marshalWire() []byte {
	var b []byte
	if r.HasSuccess || r.Success {
		b = protowire.AppendTag(b, 1, protowire.VarintType)
		if r.Success {
			b = protowire.AppendVarint(b, 1)
		} else {
			b = protowire.AppendVarint(b, 0)
		}
	}
	b = appendWireString(b, 2, r.ErrorMessage)
	return b
}

func (r *cd2RestartOfflineResult) unmarshalWire(b []byte) error {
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
			r.HasSuccess = true
			r.Success = v != 0
		case num == 2 && typ == protowire.BytesType:
			r.ErrorMessage, b, err = consumeWireString(b)
		default:
			b, err = skipWireField(num, typ, b)
		}
		if err != nil {
			return err
		}
	}
	return nil
}
