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

const cd2OfflineRPCTimeout = 15 * time.Second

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
	_ OfflineClient          = (*Cd2Client)(nil)
	_ OfflinePathLister      = (*Cd2Client)(nil)
	_ OfflineForcePathLister = (*Cd2Client)(nil)
	_ OfflineRetryClient     = (*Cd2Client)(nil)
)

// ListOfflineTasks lists offline download tasks from CloudDrive2 via ListOfflineFilesByPath.
func (c *Cd2Client) ListOfflineTasks(ctx context.Context) (OfflineListResult, error) {
	if c == nil {
		return OfflineListResult{}, &StopRunError{Message: "CloudDrive2 客户端未初始化"}
	}
	return c.ListOfflineTasksInPathsWithForce(ctx, nil, c.forceOfflineRefresh.Load())
}

// ListOfflineTasksInPaths lists offline download tasks from CloudDrive2, probing discovered
// cloud mounts as well as caller-supplied candidate paths (e.g. configured inbox directories).
func (c *Cd2Client) ListOfflineTasksInPaths(ctx context.Context, candidatePaths []string) (OfflineListResult, error) {
	if c == nil {
		return OfflineListResult{}, &StopRunError{Message: "CloudDrive2 客户端未初始化"}
	}
	return c.ListOfflineTasksInPathsWithForce(ctx, candidatePaths, c.forceOfflineRefresh.Load())
}

// ListOfflineTasksInPathsWithForce lists offline download tasks from CloudDrive2 with explicit forceRefresh control.
func (c *Cd2Client) ListOfflineTasksInPathsWithForce(ctx context.Context, candidatePaths []string, forceRefresh bool) (OfflineListResult, error) {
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

	targets, isScopedRoot, probeErr := c.collectOfflineTargetsWithScope(ctx, candidatePaths)
	if probeErr != nil {
		return OfflineListResult{}, probeErr
	}
	if len(targets) == 0 {
		rootResp, rootErr := c.listOfflineByPath(ctx, "/", forceRefresh)
		if rootErr != nil {
			return OfflineListResult{}, wrapCD2OfflineErr("ListOfflineFilesByPath", rootErr)
		}
		res.Tasks = convertCD2OfflineFilesWithTarget(rootResp.OfflineFiles, cd2CloudTarget{Path: "/"})
		if hasCD2QuotaInfo(rootResp.Status) {
			total := int(rootResp.Status.Total)
			left := int(rootResp.Status.Quota)
			used := total - left
			if used < 0 {
				used = 0
			}
			res.QuotaTotal = total
			res.QuotaRemain = left
			res.Quota = &OfflineQuota{Total: total, Used: used, Left: left}
		}
		return res, nil
	}

	seenIdx := make(map[string]int)
	queriedAccounts := make(map[string]struct{}, len(targets))
	quotaQueried := make(map[string]struct{}, len(targets))
	quotaByAccount := make(map[string]OfflineQuota)
	var quotaOrder []string
	var anyOK bool
	var probedRoot bool
	var underRoot string
	allNotFound := true
	var lastErr error
	var failedDetails []string

	recordTasks := func(files []cd2OfflineFile, target cd2CloudTarget) {
		for _, t := range convertCD2OfflineFilesWithTarget(files, target) {
			key := offlineTaskDedupKey(t)
			if _, ok := seenIdx[key]; ok {
				continue
			}
			seenIdx[key] = len(res.Tasks)
			res.Tasks = append(res.Tasks, t)
		}
	}

	for _, target := range targets {
		if err := checkContextCanceled(ctx); err != nil {
			return OfflineListResult{}, err
		}

		acctKey := cd2QuotaAccountKey(target)
		if _, dup := queriedAccounts[acctKey]; dup {
			continue
		}
		if target.Path != "" {
			rootKey := cd2RootMountKey(target.Path)
			if _, dup := queriedAccounts[rootKey]; dup {
				continue
			}
			queriedAccounts[rootKey] = struct{}{}
		}
		queriedAccounts[acctKey] = struct{}{}

		if target.Path == "/" || (strings.TrimSpace(target.Path) == "" && strings.TrimSpace(target.CandidatePath) == "") {
			probedRoot = true
		}

		pathOK, files, st, pathErr := c.probeOfflineTarget(ctx, target, forceRefresh)
		if pathErr != nil && isCD2GlobalFatalErr(pathErr) {
			return OfflineListResult{}, wrapCD2OfflineErr("ListOfflineFiles", pathErr)
		}
		if !pathOK {
			lastErr = pathErr
			if pathErr != nil {
				if underRoot == "" {
					underRoot = extractCD2NotFoundUnderRoot(pathErr.Error())
				}
				if !isCloudNotFoundError(pathErr) {
					allNotFound = false
				}
			} else {
				allNotFound = false
			}
			label := target.Path
			if label == "" {
				label = firstNonEmptyCD2TargetLabel(target)
			}
			failedDetails = append(failedDetails, fmt.Sprintf("%s: %s", label, compactCD2ErrText(pathErr)))
			continue
		}

		anyOK = true
		recordTasks(files, target)

		// Record quota once per cloud account/mount without extra RPCs when status already carries quota.
		if _, recorded := quotaByAccount[acctKey]; !recorded {
			if q, ok, err := c.resolveTargetQuota(ctx, target, st, quotaQueried); err != nil {
				return OfflineListResult{}, err
			} else if ok {
				quotaByAccount[acctKey] = q
				quotaOrder = append(quotaOrder, acctKey)
			}
		}
	}

	if !anyOK && isScopedRoot && lastErr != nil && isCD2BaseFsRootErr(lastErr) {
		regTargets, regErr := c.collectRegularOfflineTargets(ctx, candidatePaths)
		if regErr != nil {
			return OfflineListResult{}, regErr
		}
		if len(regTargets) > 0 {
			targets = regTargets
			failedDetails = nil
			lastErr = nil
			for _, target := range regTargets {
				if err := checkContextCanceled(ctx); err != nil {
					return OfflineListResult{}, err
				}
				acctKey := cd2QuotaAccountKey(target)
				if _, dup := queriedAccounts[acctKey]; dup {
					continue
				}
				if target.Path != "" {
					rootKey := cd2RootMountKey(target.Path)
					if _, dup := queriedAccounts[rootKey]; dup {
						continue
					}
					queriedAccounts[rootKey] = struct{}{}
				}
				queriedAccounts[acctKey] = struct{}{}
				pathOK, files, st, pathErr := c.probeOfflineTarget(ctx, target, forceRefresh)
				if pathErr != nil && isCD2GlobalFatalErr(pathErr) {
					return OfflineListResult{}, wrapCD2OfflineErr("ListOfflineFiles", pathErr)
				}
				if !pathOK {
					lastErr = pathErr
					label := target.Path
					if label == "" {
						label = firstNonEmptyCD2TargetLabel(target)
					}
					failedDetails = append(failedDetails, fmt.Sprintf("%s: %s", label, compactCD2ErrText(pathErr)))
					continue
				}
				anyOK = true
				recordTasks(files, target)
				if _, recorded := quotaByAccount[acctKey]; !recorded {
					if q, ok, err := c.resolveTargetQuota(ctx, target, st, quotaQueried); err != nil {
						return OfflineListResult{}, err
					} else if ok {
						quotaByAccount[acctKey] = q
						quotaOrder = append(quotaOrder, acctKey)
					}
				}
			}
		}
	}

	if !anyOK && !probedRoot && (underRoot != "" || (len(failedDetails) > 0 && allNotFound)) {
		fbTarget := matchCD2ScopedFallbackTarget(underRoot, targets)
		fbOK, fbFiles, fbStatus, fbErr := c.probeOfflineTarget(ctx, fbTarget, forceRefresh)
		if fbErr != nil && isCD2GlobalFatalErr(fbErr) {
			return OfflineListResult{}, wrapCD2OfflineErr("ListOfflineFiles", fbErr)
		}
		if fbOK {
			anyOK = true
			recordTasks(fbFiles, fbTarget)
			fbAcctKey := cd2QuotaAccountKey(fbTarget)
			if _, recorded := quotaByAccount[fbAcctKey]; !recorded {
				if q, ok, err := c.resolveTargetQuota(ctx, fbTarget, fbStatus, quotaQueried); err != nil {
					return OfflineListResult{}, err
				} else if ok {
					quotaByAccount[fbAcctKey] = q
					quotaOrder = append(quotaOrder, fbAcctKey)
				}
			}
		} else if underRoot != "" {
			for _, raw := range candidatePaths {
				if strings.TrimSpace(raw) == "" {
					continue
				}
				candPath := cleanCD2Path(raw)
				if candPath == "/" {
					continue
				}
				candResp, candErr := c.listOfflineByPath(ctx, candPath, forceRefresh)
				if candErr != nil && isCD2GlobalFatalErr(candErr) {
					return OfflineListResult{}, wrapCD2OfflineErr("ListOfflineFilesByPath", candErr)
				}
				if candErr == nil {
					anyOK = true
					candTarget := fbTarget
					candTarget.CandidatePath = candPath
					recordTasks(candResp.OfflineFiles, candTarget)
					candAcctKey := cd2QuotaAccountKey(candTarget)
					if _, recorded := quotaByAccount[candAcctKey]; !recorded {
						if q, ok, err := c.resolveTargetQuota(ctx, candTarget, candResp.Status, quotaQueried); err != nil {
							return OfflineListResult{}, err
						} else if ok {
							quotaByAccount[candAcctKey] = q
							quotaOrder = append(quotaOrder, candAcctKey)
						}
					}
				}
				break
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
		if len(failedDetails) > 0 {
			return OfflineListResult{}, &StopRunError{
				Message: fmt.Sprintf("CD2 离线任务查询失败（全部 %d 个路径均不可用）: %s", len(targets), strings.Join(failedDetails, "; ")),
				Err:     lastErr,
			}
		}
		if lastErr != nil {
			return OfflineListResult{}, wrapCD2OfflineErr("ListOfflineFilesByPath", lastErr)
		}
		return OfflineListResult{}, &StopRunError{Message: "CD2 离线任务查询失败：未发现可用网盘路径"}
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
	if (cloudName == "" || cloudAccountID == "") && p != "" {
		cn, ca, err := c.resolveCloudAccountForPath(ctx, p)
		if err != nil {
			return nil, err
		}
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
		if lookupPath != "" {
			cn, ca, err := c.resolveCloudAccountForPath(ctx, lookupPath)
			if err != nil {
				return err
			}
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

	targets, err := c.resolveCloudTargets(ctx)
	if err != nil {
		return err
	}
	existedBefore := make(map[string]struct{})
	if len(targets) > 1 {
		if preList, preErr := c.ListOfflineTasks(ctx); isCD2GlobalFatalErr(preErr) {
			return preErr
		} else if preErr == nil {
			for _, t := range preList.Tasks {
				if h := strings.ToLower(strings.TrimSpace(t.InfoHash)); h != "" {
					existedBefore[h] = struct{}{}
				}
			}
		}
	}

	var anyOK bool
	var explicitErr error
	var unimplementedErr error
	var underRoot string
	var probedRoot bool
	explicitAllNotFound := true

	for _, target := range targets {
		if err := checkContextCanceled(ctx); err != nil {
			return err
		}
		if cleanCD2Path(target.Path) == "/" {
			probedRoot = true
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
			if underRoot == "" {
				underRoot = extractCD2NotFoundUnderRoot(err.Error())
			}
			if isGRPCUnimplemented(err) {
				unimplementedErr = err
				continue
			}
			explicitErr = err
			if !isCloudNotFoundError(err) {
				explicitAllNotFound = false
			}
			continue
		}
		if !resp.Success {
			if underRoot == "" {
				underRoot = extractCD2NotFoundUnderRoot(resp.ErrorMessage)
			}
			explicitErr = &StopRunError{Message: fmt.Sprintf("CD2 删除离线任务失败: %s", resp.ErrorMessage)}
			if cloudRiskMessage(resp.ErrorMessage) {
				return explicitErr
			}
			if !isCloudNotFoundMessage(resp.ErrorMessage) {
				explicitAllNotFound = false
			}
			continue
		}
		anyOK = true
	}

	if !anyOK && !probedRoot && underRoot != "" {
		fbTarget := matchCD2ScopedFallbackTarget(underRoot, targets)
		callCtx, cancel := c.callContext(ctx)
		req := cd2RemoveOfflineFilesRequest{
			CloudName:      fbTarget.CloudName,
			CloudAccountID: fbTarget.CloudAccountID,
			DeleteFiles:    deleteFiles,
			InfoHashes:     cleaned,
			Path:           fbTarget.Path,
		}
		var resp fileOperationResult
		err := c.conn.Invoke(callCtx, cd2MethodRemoveOfflineFiles, &req, &resp)
		cancel()
		if err == nil && resp.Success {
			return nil
		}
		if err != nil {
			if isCD2GlobalFatalErr(err) {
				return wrapCD2OfflineErr("RemoveOfflineFiles", err)
			}
			explicitErr = err
		} else {
			explicitErr = &StopRunError{Message: fmt.Sprintf("CD2 删除离线任务失败: %s", resp.ErrorMessage)}
		}
	}

	if !anyOK {
		if explicitErr != nil {
			return wrapCD2OfflineErr("RemoveOfflineFiles", explicitErr)
		}
		if unimplementedErr != nil {
			return wrapCD2OfflineErr("RemoveOfflineFiles", unimplementedErr)
		}
		return nil
	}
	if explicitErr == nil {
		return nil
	}

	// At least one mount returned Success: true while another mount reported an explicit error.
	// Only suppress explicitErr if we can verify the target hashes are genuinely absent/deleted.
	postList, postErr := c.ListOfflineTasks(ctx)
	if postErr != nil {
		return wrapCD2OfflineErr("RemoveOfflineFiles", explicitErr)
	}
	presentAfter := make(map[string]struct{}, len(postList.Tasks))
	for _, t := range postList.Tasks {
		if h := strings.ToLower(strings.TrimSpace(t.InfoHash)); h != "" {
			presentAfter[h] = struct{}{}
		}
	}
	anyTargetHadPreRecord := false
	for _, h := range cleaned {
		lh := strings.ToLower(strings.TrimSpace(h))
		if _, stillThere := presentAfter[lh]; stillThere {
			return wrapCD2OfflineErr("RemoveOfflineFiles", explicitErr)
		}
		if _, had := existedBefore[lh]; had {
			anyTargetHadPreRecord = true
		}
	}
	if anyTargetHadPreRecord || explicitAllNotFound {
		return nil
	}
	return wrapCD2OfflineErr("RemoveOfflineFiles", explicitErr)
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

	targets, err := c.resolveCloudTargets(ctx)
	if err != nil {
		return err
	}
	var anyOK bool
	var needFallback bool
	var lastErr error
	var underRoot string
	var probedRoot bool
	clearedAccounts := make(map[string]struct{})
	clearedPaths := make(map[string]struct{})

	for _, target := range targets {
		if err := checkContextCanceled(ctx); err != nil {
			return err
		}
		if cleanCD2Path(target.Path) == "/" {
			probedRoot = true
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
				continue
			}
			if isCD2GlobalFatalErr(err) {
				return wrapCD2OfflineErr("ClearOfflineFiles", err)
			}
			if underRoot == "" {
				underRoot = extractCD2NotFoundUnderRoot(err.Error())
			}
			lastErr = err
			continue
		}
		anyOK = true
		clearedAccounts[cd2QuotaAccountKey(target)] = struct{}{}
		clearedPaths[cleanCD2Path(target.Path)] = struct{}{}
	}

	if !anyOK && !probedRoot && underRoot != "" {
		fbTarget := matchCD2ScopedFallbackTarget(underRoot, targets)
		callCtx, cancel := c.callContext(ctx)
		req := cd2ClearOfflineFileRequest{
			CloudName:      fbTarget.CloudName,
			CloudAccountID: fbTarget.CloudAccountID,
			Filter:         filter,
			DeleteFiles:    false,
			Path:           fbTarget.Path,
		}
		var resp cd2Empty
		err := c.conn.Invoke(callCtx, cd2MethodClearOfflineFiles, &req, &resp)
		cancel()
		if err == nil {
			return nil
		}
		if isGRPCUnimplemented(err) {
			needFallback = true
			lastErr = nil
		} else if isCD2GlobalFatalErr(err) {
			return wrapCD2OfflineErr("ClearOfflineFiles", err)
		} else {
			lastErr = err
		}
	}

	if !needFallback {
		if lastErr != nil {
			return wrapCD2OfflineErr("ClearOfflineFiles", lastErr)
		}
		return nil
	}

	listRes, err := c.ListOfflineTasks(ctx)
	if err != nil {
		if anyOK && lastErr == nil {
			return nil
		}
		return err
	}
	var matched int
	var hashes []string
	for _, t := range listRes.Tasks {
		if anyOK && isTaskOnClearedCD2Mount(t, clearedAccounts, clearedPaths) {
			continue
		}
		if normScope == OfflineScopeAll || t.StatusText == normScope {
			matched++
			if h := strings.TrimSpace(t.InfoHash); h != "" {
				hashes = append(hashes, h)
			}
		}
	}
	if matched == 0 {
		if lastErr != nil {
			return wrapCD2OfflineErr("ClearOfflineFiles", lastErr)
		}
		return nil
	}
	if len(hashes) == 0 {
		return &StopRunError{Message: "匹配的离线任务缺少 info_hash，无法按状态批量清理"}
	}
	if err := c.DeleteOfflineTasks(ctx, hashes, false); err != nil {
		return err
	}
	if lastErr != nil {
		return wrapCD2OfflineErr("ClearOfflineFiles", lastErr)
	}
	return nil
}

func isTaskOnClearedCD2Mount(t OfflineTask, clearedAccounts, clearedPaths map[string]struct{}) bool {
	if t.CloudName != "" {
		if _, ok := clearedAccounts["cloud:"+t.CloudName+"|"+t.CloudAccountID]; ok {
			return true
		}
	}
	if t.SavePath != "" {
		sp := cleanCD2Path(t.SavePath)
		if _, ok := clearedAccounts[cd2RootMountKey(sp)]; ok {
			return true
		}
		for cp := range clearedPaths {
			if cp != "/" && (sp == cp || strings.HasPrefix(sp, cp+"/")) {
				return true
			}
		}
	}
	return false
}

type cd2CloudTarget struct {
	CloudName      string
	CloudAccountID string
	Path           string
	CandidatePath  string
	ScopedRoot     string
}

func isCD2BaseFsRootErr(err error) bool {
	if err == nil {
		return false
	}
	if isGRPCUnimplemented(err) {
		return true
	}
	lower := strings.ToLower(err.Error())
	return strings.Contains(lower, "basefsapi") || strings.Contains(lower, "not supported")
}

func (c *Cd2Client) detectScopedRootTarget(ctx context.Context) (cd2CloudTarget, bool, error) {
	findCtx, cancel := withTimeoutCap(ctx, cd2OfflineRPCTimeout)
	info, err := c.FindFileInfo(findCtx, "/")
	cancel()
	if err != nil {
		if isCD2GlobalFatalErr(err) {
			return cd2CloudTarget{}, false, wrapCD2OfflineErr("FindFileByPath", err)
		}
		return cd2CloudTarget{}, false, nil
	}
	if info == nil {
		return cd2CloudTarget{}, false, nil
	}

	target := cd2CloudTarget{
		CloudName:      strings.TrimSpace(info.CloudName),
		CloudAccountID: strings.TrimSpace(info.CloudAccountID),
		Path:           "/",
	}
	if strings.TrimSpace(info.CloudPath) != "" {
		if cp := cleanCD2Path(info.CloudPath); cp != "/" {
			target.ScopedRoot = cp
		}
	}
	if target.ScopedRoot == "" && strings.TrimSpace(info.FullPath) != "" {
		if fp := cleanCD2Path(info.FullPath); fp != "/" {
			target.ScopedRoot = fp
		}
	}

	// Global CD2 BaseFsApi root "/" may report IsCloudRoot/IsCloudDirectory=true without
	// binding "/" to any cloud backend (CloudName=="" and ScopedRoot==""). Require explicit
	// cloud binding before treating "/" as a scoped root; scoped tokens that omit these
	// fields still fall back via extractCD2NotFoundUnderRoot / allNotFound.
	if target.CloudName == "" && target.ScopedRoot == "" {
		return cd2CloudTarget{}, false, nil
	}

	if target.CloudName == "" {
		apis, apiErr := c.listCloudAPIs(ctx)
		if apiErr != nil && isCD2GlobalFatalErr(apiErr) {
			return cd2CloudTarget{}, false, wrapCD2OfflineErr("GetAllCloudApis", apiErr)
		}
		if apiErr == nil && len(apis) > 0 {
			if target.ScopedRoot != "" {
				bestLen := -1
				for _, a := range apis {
					ap := cleanCD2Path(a.Path)
					if ap == "/" {
						continue
					}
					if target.ScopedRoot == ap || strings.HasPrefix(target.ScopedRoot, ap+"/") {
						if len(ap) > bestLen {
							bestLen = len(ap)
							target.CloudName = strings.TrimSpace(a.Name)
							target.CloudAccountID = strings.TrimSpace(a.UserName)
						}
					}
				}
			}
			if target.CloudName == "" && len(apis) == 1 {
				target.CloudName = strings.TrimSpace(apis[0].Name)
				target.CloudAccountID = strings.TrimSpace(apis[0].UserName)
				if target.ScopedRoot == "" && strings.TrimSpace(apis[0].Path) != "" {
					if ap := cleanCD2Path(apis[0].Path); ap != "/" {
						target.ScopedRoot = ap
					}
				}
			}
		}
	}
	target.Path = "/"
	return target, true, nil
}

func extractCD2NotFoundUnderRoot(errText string) string {
	const marker = `not found under "`
	idx := -1
	for i := 0; i+len(marker) <= len(errText); i++ {
		if strings.EqualFold(errText[i:i+len(marker)], marker) {
			idx = i
			break
		}
	}
	if idx < 0 {
		return ""
	}
	rest := errText[idx+len(marker):]
	end := strings.IndexByte(rest, '"')
	if end <= 0 {
		return ""
	}
	raw := strings.TrimSpace(rest[:end])
	if raw == "" {
		return ""
	}
	p := cleanCD2Path(raw)
	if p == "/" {
		return ""
	}
	return p
}

func matchCD2ScopedFallbackTarget(underRoot string, targets []cd2CloudTarget) cd2CloudTarget {
	fb := cd2CloudTarget{
		Path:       "/",
		ScopedRoot: underRoot,
	}
	if underRoot == "" {
		return fb
	}
	bestLen := -1
	for _, t := range targets {
		if strings.TrimSpace(t.Path) == "" {
			continue
		}
		tp := cleanCD2Path(t.Path)
		if tp == "/" {
			continue
		}
		if underRoot == tp || strings.HasPrefix(underRoot, tp+"/") {
			if len(tp) > bestLen {
				bestLen = len(tp)
				fb.CloudName = strings.TrimSpace(t.CloudName)
				fb.CloudAccountID = strings.TrimSpace(t.CloudAccountID)
			}
		}
	}
	return fb
}

func firstNonEmptyCD2TargetLabel(t cd2CloudTarget) string {
	for _, s := range []string{t.Path, t.CandidatePath, t.CloudName, "/"} {
		if trimmed := strings.TrimSpace(s); trimmed != "" {
			return trimmed
		}
	}
	return "/"
}

func (c *Cd2Client) collectOfflineTargets(ctx context.Context, candidatePaths []string) ([]cd2CloudTarget, error) {
	targets, _, err := c.collectOfflineTargetsWithScope(ctx, candidatePaths)
	return targets, err
}

func (c *Cd2Client) collectOfflineTargetsWithScope(ctx context.Context, candidatePaths []string) ([]cd2CloudTarget, bool, error) {
	if scopedTarget, scoped, err := c.detectScopedRootTarget(ctx); err != nil {
		return nil, false, err
	} else if scoped {
		return []cd2CloudTarget{scopedTarget}, true, nil
	}
	targets, err := c.collectRegularOfflineTargets(ctx, candidatePaths)
	return targets, false, err
}

func (c *Cd2Client) collectRegularOfflineTargets(ctx context.Context, candidatePaths []string) ([]cd2CloudTarget, error) {

	cleanCandidates := make([]string, 0, len(candidatePaths))
	for _, raw := range candidatePaths {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		p := cleanCD2Path(raw)
		if p != "/" {
			cleanCandidates = append(cleanCandidates, p)
		}
	}
	matchCandidate := func(mountPath string) string {
		for _, cand := range cleanCandidates {
			if mountPath == "" {
				return cand
			}
			if cand == mountPath || strings.HasPrefix(cand, mountPath+"/") {
				return cand
			}
		}
		return ""
	}

	apis, apiErr := c.listCloudAPIs(ctx)
	if apiErr != nil && isCD2GlobalFatalErr(apiErr) {
		return nil, wrapCD2OfflineErr("GetAllCloudApis", apiErr)
	}
	if apiErr == nil && len(apis) > 0 {
		var targets []cd2CloudTarget
		seenAccounts := make(map[string]struct{}, len(apis))
		seenRoots := make(map[string]struct{}, len(apis))
		for _, a := range apis {
			p := cleanCD2Path(a.Path)
			cn := strings.TrimSpace(a.Name)
			ca := strings.TrimSpace(a.UserName)
			if p == "/" && cn == "" {
				continue
			}
			targetPath := p
			if targetPath == "/" {
				targetPath = ""
			}
			t := cd2CloudTarget{
				CloudName:      cn,
				CloudAccountID: ca,
				Path:           targetPath,
				CandidatePath:  matchCandidate(targetPath),
			}
			acctKey := cd2QuotaAccountKey(t)
			if _, ok := seenAccounts[acctKey]; ok {
				continue
			}
			if targetPath != "" {
				rootKey := cd2RootMountKey(targetPath)
				if _, ok := seenRoots[rootKey]; ok {
					continue
				}
				seenRoots[rootKey] = struct{}{}
			}
			seenAccounts[acctKey] = struct{}{}
			targets = append(targets, t)
		}
		if len(targets) > 0 {
			return targets, nil
		}
	}

	dirCtx, dirCancel := withTimeoutCap(ctx, cd2OfflineRPCTimeout)
	entries, dirErr := c.ListDir(dirCtx, "/")
	dirCancel()
	if dirErr != nil && isCD2GlobalFatalErr(dirErr) {
		return nil, wrapCD2OfflineErr("ListDir", dirErr)
	}
	if dirErr == nil && len(entries) > 0 {
		var targets []cd2CloudTarget
		seenRoots := make(map[string]struct{}, len(entries))
		for _, e := range entries {
			if !e.IsDir || e.ID == "" {
				continue
			}
			p := cleanCD2Path(e.ID)
			if p == "/" {
				continue
			}
			rootKey := cd2RootMountKey(p)
			if _, ok := seenRoots[rootKey]; ok {
				continue
			}
			seenRoots[rootKey] = struct{}{}
			targets = append(targets, cd2CloudTarget{
				Path:          p,
				CandidatePath: matchCandidate(p),
			})
		}
		if len(targets) > 0 {
			return targets, nil
		}
	}

	var targets []cd2CloudTarget
	seenRoots := make(map[string]struct{}, len(cleanCandidates))
	for _, cand := range cleanCandidates {
		rootKey := cd2RootMountKey(cand)
		if _, ok := seenRoots[rootKey]; ok {
			continue
		}
		seenRoots[rootKey] = struct{}{}
		rootPath := "/" + strings.TrimPrefix(rootKey, "root:/")
		if rootPath == "/" {
			continue
		}
		targets = append(targets, cd2CloudTarget{
			Path:          rootPath,
			CandidatePath: cand,
		})
	}
	return targets, nil
}

func (c *Cd2Client) probeOfflineTarget(ctx context.Context, target cd2CloudTarget, forceRefresh bool) (bool, []cd2OfflineFile, *cd2OfflineStatus, error) {
	queryPath := strings.TrimSpace(target.Path)
	if queryPath == "" {
		queryPath = strings.TrimSpace(target.CandidatePath)
	}
	if queryPath == "" {
		queryPath = "/"
	}

	var lastErr error
	if target.CloudName != "" {
		allFiles, allStatus, allErr := c.listAllOfflineFiles(ctx, target.CloudName, target.CloudAccountID, queryPath)
		if allErr != nil && isCD2GlobalFatalErr(allErr) {
			return false, nil, nil, allErr
		}
		if allErr == nil {
			return true, allFiles, allStatus, nil
		}
		lastErr = allErr
	}

	resp, err := c.listOfflineByPath(ctx, queryPath, forceRefresh)
	if err != nil && isCD2GlobalFatalErr(err) {
		return false, nil, nil, err
	}
	if err == nil {
		return true, resp.OfflineFiles, resp.Status, nil
	}
	lastErr = err
	return false, nil, nil, lastErr
}

func (c *Cd2Client) offlinePage(ctx context.Context, req cd2OfflineFileListAllRequest) (cd2OfflineFileListAllResult, error) {
	callCtx, cancel := c.offlineCallContext(ctx)
	defer cancel()
	var resp cd2OfflineFileListAllResult
	err := c.conn.Invoke(callCtx, cd2MethodListAllOfflineFiles, &req, &resp)
	return resp, err
}

func (c *Cd2Client) listAllOfflineFiles(ctx context.Context, cloudName, cloudAccountID, pathRef string) ([]cd2OfflineFile, *cd2OfflineStatus, error) {
	if err := checkContextCanceled(ctx); err != nil {
		return nil, nil, err
	}
	resp, err := c.offlinePage(ctx, cd2OfflineFileListAllRequest{
		CloudName: cloudName, CloudAccountID: cloudAccountID, Page: 1, Path: cleanCD2Path(pathRef),
	})
	return resp.OfflineFiles, resp.Status, err
}

// Match before account/root deduplication: one account may be mounted more
// than once, and nested mounts can represent entirely different accounts.
func cd2SnapshotTarget(apis []cd2CloudAPI, inbox string) cd2CloudTarget {
	path := cleanCD2Path(inbox)
	var target cd2CloudTarget
	for _, api := range apis {
		mount := cleanCD2Path(api.Path)
		if mount == "/" || len(mount) <= len(target.Path) || (path != mount && !strings.HasPrefix(path, mount+"/")) {
			continue
		}
		target = cd2CloudTarget{CloudName: strings.TrimSpace(api.Name), CloudAccountID: strings.TrimSpace(api.UserName), Path: mount}
	}
	if target.Path == "" {
		target.Path = strings.TrimPrefix(cd2RootMountKey(path), "root:")
	}
	return target
}

func (c *Cd2Client) ListOfflineSnapshot(ctx context.Context, requiredPath string, otherPaths []string) (OfflineListResult, error) {
	if c == nil || c.conn == nil || cleanCD2Path(requiredPath) == "/" {
		return OfflineListResult{}, &StopRunError{Message: "CloudDrive2 离线任务查询需要有效的 Article 目录"}
	}
	readTarget := func(target cd2CloudTarget) (OfflineListResult, error) {
		return readOfflineSnapshot(ctx, c.BackendName(), func(page int) (offlinePage, error) {
			if target.CloudName != "" {
				resp, err := c.offlinePage(ctx, cd2OfflineFileListAllRequest{
					CloudName: target.CloudName, CloudAccountID: target.CloudAccountID, Path: target.Path, Page: uint32(page),
				})
				if err == nil {
					return offlinePage{index: int(resp.PageNo), pages: int(resp.PageCount), total: int(resp.TotalCount),
						tasks: convertCD2OfflineFilesWithTarget(resp.OfflineFiles, target)}, nil
				}
				// Legacy servers only have an unpaged per-path RPC. Never use it
				// to mask a failed second page or a failed account query.
				if page != 1 || !isGRPCUnimplemented(err) {
					return offlinePage{}, wrapCD2OfflineErr("ListAllOfflineFiles", err)
				}
			}
			resp, err := c.listOfflineByPath(ctx, target.Path, true)
			if err != nil {
				return offlinePage{}, wrapCD2OfflineErr("ListOfflineFilesByPath", err)
			}
			return offlinePage{tasks: convertCD2OfflineFilesWithTarget(resp.OfflineFiles, target)}, nil
		})
	}

	if scopedTarget, scoped, err := c.detectScopedRootTarget(ctx); err != nil {
		return OfflineListResult{}, err
	} else if scoped {
		res, err := readTarget(scopedTarget)
		if err == nil {
			return res, nil
		}
		if isCD2GlobalFatalErr(err) || !isCD2BaseFsRootErr(err) {
			return OfflineListResult{}, fmt.Errorf("%s: %w", scopedTarget.Path, err)
		}
		// BaseFsApi/Unimplemented on "/" means this is a global CD2 root; fall through to regular mount lookup.
	}

	apis, err := c.listCloudAPIs(ctx)
	if err != nil && !isGRPCUnimplemented(err) {
		return OfflineListResult{}, wrapCD2OfflineErr("GetAllCloudApis", err)
	}
	required := cd2SnapshotTarget(apis, requiredPath)
	res, err := readTarget(required)
	if err != nil {
		if underRoot := extractCD2NotFoundUnderRoot(err.Error()); underRoot != "" && required.Path != "/" {
			apiTargets := make([]cd2CloudTarget, 0, len(apis))
			for _, a := range apis {
				apiTargets = append(apiTargets, cd2CloudTarget{
					CloudName:      strings.TrimSpace(a.Name),
					CloudAccountID: strings.TrimSpace(a.UserName),
					Path:           cleanCD2Path(a.Path),
				})
			}
			fbTarget := matchCD2ScopedFallbackTarget(underRoot, apiTargets)
			fbRes, fbErr := readTarget(fbTarget)
			if fbErr == nil {
				return fbRes, nil
			}
			if isCD2GlobalFatalErr(fbErr) {
				return OfflineListResult{}, fbErr
			}
		}
		return OfflineListResult{}, fmt.Errorf("%s: %w", required.Path, err)
	}
	// Other inboxes can be in this same batch. Keep their usual first page.
	seen := map[string]bool{cd2QuotaAccountKey(required): true}
	for _, path := range otherPaths {
		target := cd2SnapshotTarget(apis, path)
		key := cd2QuotaAccountKey(target)
		if seen[key] {
			continue
		}
		seen[key] = true
		ok, files, _, err := c.probeOfflineTarget(ctx, target, c.forceOfflineRefresh.Load())
		if isCD2GlobalFatalErr(err) {
			return OfflineListResult{}, wrapCD2OfflineErr("ListOfflineFiles", err)
		}
		if ok {
			res.Tasks = append(res.Tasks, convertCD2OfflineFilesWithTarget(files, target)...)
		}
	}
	return res, nil
}

func (c *Cd2Client) resolveCloudAccountForPath(ctx context.Context, targetPath string) (string, string, error) {
	p := cleanCD2Path(targetPath)
	if p != "" {
		findCtx, cancel := withTimeoutCap(ctx, cd2OfflineRPCTimeout)
		info, err := c.FindFileInfo(findCtx, p)
		cancel()
		if isCD2GlobalFatalErr(err) {
			return "", "", err
		}
		if err == nil && info != nil && info.CloudName != "" {
			return info.CloudName, info.CloudAccountID, nil
		}
	}
	if apis, err := c.listCloudAPIs(ctx); isCD2GlobalFatalErr(err) {
		return "", "", wrapCD2OfflineErr("GetAllCloudApis", err)
	} else if err == nil {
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
		if name != "" {
			return name, accountID, nil
		}
	}
	if p != "/" {
		if scopedTarget, scoped, err := c.detectScopedRootTarget(ctx); err != nil {
			return "", "", err
		} else if scoped && scopedTarget.CloudName != "" {
			return scopedTarget.CloudName, scopedTarget.CloudAccountID, nil
		}
	}
	return "", "", nil
}

func (c *Cd2Client) resolveTargetQuota(ctx context.Context, target cd2CloudTarget, st *cd2OfflineStatus, quotaQueried map[string]struct{}) (OfflineQuota, bool, error) {
	if hasCD2QuotaInfo(st) {
		total := int(st.Total)
		left := int(st.Quota)
		used := total - left
		if used < 0 {
			used = 0
		}
		return OfflineQuota{Total: total, Used: used, Left: left}, true, nil
	}
	if target.CloudName != "" {
		acctKey := cd2QuotaAccountKey(target)
		if _, queried := quotaQueried[acctKey]; !queried {
			quotaQueried[acctKey] = struct{}{}
			qPath := target.Path
			if qPath == "" {
				qPath = target.CandidatePath
			}
			if q, err := c.GetOfflineQuotaInfo(ctx, target.CloudName, target.CloudAccountID, qPath); isCD2GlobalFatalErr(err) {
				return OfflineQuota{}, false, err
			} else if err == nil && q != nil {
				if q.Total != 0 || q.Used != 0 || q.Left != 0 {
					return *q, true, nil
				}
			}
		}
	}
	return OfflineQuota{}, false, nil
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

func (c *Cd2Client) listOfflineByPath(ctx context.Context, pathRef string, forceRefresh bool) (cd2OfflineFileListResult, error) {
	callCtx, cancel := c.offlineCallContext(ctx)
	defer cancel()

	var resp cd2OfflineFileListResult
	req := cd2OfflineFileRequest{
		Path:         cleanCD2Path(pathRef),
		ForceRefresh: forceRefresh,
	}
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

func (c *Cd2Client) resolveCloudTargets(ctx context.Context) ([]cd2CloudTarget, error) {
	if scopedTarget, scoped, err := c.detectScopedRootTarget(ctx); err != nil {
		return nil, err
	} else if scoped {
		return []cd2CloudTarget{scopedTarget}, nil
	}
	if apis, err := c.listCloudAPIs(ctx); isCD2GlobalFatalErr(err) {
		return nil, wrapCD2OfflineErr("GetAllCloudApis", err)
	} else if err == nil && len(apis) > 0 {
		targets := make([]cd2CloudTarget, 0, len(apis))
		for _, a := range apis {
			targets = append(targets, cd2CloudTarget{
				CloudName:      a.Name,
				CloudAccountID: a.UserName,
				Path:           cleanCD2Path(a.Path),
			})
		}
		return targets, nil
	}
	return []cd2CloudTarget{{Path: "/"}}, nil
}

func convertCD2OfflineFiles(files []cd2OfflineFile) []OfflineTask {
	return convertCD2OfflineFilesWithTarget(files, cd2CloudTarget{})
}

func convertCD2OfflineFilesWithTarget(files []cd2OfflineFile, target cd2CloudTarget) []OfflineTask {
	tasks := make([]OfflineTask, 0, len(files))
	for _, f := range files {
		savePath := ""
		if strings.HasPrefix(strings.TrimSpace(f.ParentID), "/") {
			sp := cleanCD2Path(f.ParentID)
			if target.ScopedRoot != "" && target.ScopedRoot != "/" {
				if strings.EqualFold(sp, target.ScopedRoot) {
					sp = "/"
				} else if strings.HasPrefix(strings.ToLower(sp), strings.ToLower(target.ScopedRoot)+"/") {
					if len(sp) > len(target.ScopedRoot) && sp[len(target.ScopedRoot)] == '/' {
						sp = cleanCD2Path(sp[len(target.ScopedRoot):])
					} else {
						sp = cleanCD2Path(strings.ToLower(sp)[len(strings.ToLower(target.ScopedRoot)):])
					}
				}
			}
			savePath = sp
		} else if target.Path != "" && target.Path != "/" {
			savePath = cleanCD2Path(target.Path)
		} else if target.Path == "/" && (target.ScopedRoot != "" || target.CloudName != "") {
			savePath = "/"
		} else if target.CandidatePath != "" && target.CandidatePath != "/" {
			savePath = cleanCD2Path(target.CandidatePath)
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
		case codes.Unauthenticated, codes.PermissionDenied, codes.Unavailable, codes.Canceled, codes.DeadlineExceeded, codes.ResourceExhausted:
			return true
		}
	}
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

// isCD2GlobalFatalErr matches global auth, permission, network reachability, and cancellation errors
// that must abort offline probing across all paths, while treating per-path/BaseFsApi errors
// (such as Unimplemented, InvalidArgument, FailedPrecondition, NotFound) as non-fatal.
func isCD2GlobalFatalErr(err error) bool {
	return err != nil && (isCD2AuthOrCancelErr(err) || cloudRiskMessage(compactCD2ErrText(err)))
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
