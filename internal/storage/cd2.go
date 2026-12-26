package storage

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/keepalive"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

const (
	cd2MethodGetSubFiles        = "/clouddrive.CloudDriveFileSrv/GetSubFiles"
	cd2MethodCreateFolder       = "/clouddrive.CloudDriveFileSrv/CreateFolder"
	cd2MethodRenameFile         = "/clouddrive.CloudDriveFileSrv/RenameFile"
	cd2MethodMoveFile           = "/clouddrive.CloudDriveFileSrv/MoveFile"
	cd2MethodDeleteFiles        = "/clouddrive.CloudDriveFileSrv/DeleteFiles"
	cd2MethodGetDownloadUrlPath = "/clouddrive.CloudDriveFileSrv/GetDownloadUrlPath"
	cd2MethodCreateFile         = "/clouddrive.CloudDriveFileSrv/CreateFile"
	cd2MethodWriteToFile        = "/clouddrive.CloudDriveFileSrv/WriteToFile"
	cd2MethodCloseFile          = "/clouddrive.CloudDriveFileSrv/CloseFile"

	cd2ConflictPolicyRename = 1
	cd2DefaultRPCTimeout    = 30 * time.Second
	cd2WriteChunkSize       = 512 * 1024

	cd2KeepaliveTime    = 60 * time.Second
	cd2KeepaliveTimeout = 15 * time.Second

	cd2UnixTimestampMinSec  uint64 = 1_000_000_000
	cd2UnixTimestampMaxSec  uint64 = 10_000_000_000
	cd2UnixTimestampMinMS   uint64 = 1_000_000_000_000
	cd2UnixTimestampMaxMS   uint64 = 10_000_000_000_000
	cd2MaxRelativeExpirySec uint64 = 24 * 60 * 60
)

// Cd2Client implements Client against CloudDrive2's gRPC API without generated pb code.
type Cd2Client struct {
	conn                *grpc.ClientConn
	target              string
	token               string
	useTLS              bool
	forceOfflineRefresh atomic.Bool
	cacheOnce           sync.Once
	directURLCache      *DirectURLCache
}

// SetForceRefresh toggles whether subsequent CD2 offline task queries request remote cache refresh.
func (c *Cd2Client) SetForceRefresh(force bool) {
	if c == nil {
		return
	}
	c.forceOfflineRefresh.Store(force)
}

// NormalizeCd2Address strips http:// or https:// scheme prefixes and trailing slashes.
func NormalizeCd2Address(raw string) (target string, useTLS bool) {
	s := strings.TrimSpace(raw)
	lower := strings.ToLower(s)
	switch {
	case strings.HasPrefix(lower, "https://"):
		useTLS = true
		s = s[len("https://"):]
	case strings.HasPrefix(lower, "http://"):
		s = s[len("http://"):]
	}
	s = strings.TrimRight(s, "/")
	if idx := strings.IndexByte(s, '/'); idx >= 0 {
		s = s[:idx]
	}
	if useTLS && s != "" {
		if _, _, err := net.SplitHostPort(s); err != nil {
			s += ":443"
		}
	}
	return s, useTLS
}

// NewCd2Client connects to a CloudDrive2 gRPC endpoint with bearer token authentication.
func NewCd2Client(address, token string) (*Cd2Client, error) {
	target, useTLS := NormalizeCd2Address(address)
	if target == "" {
		return nil, &StopRunError{Message: "CloudDrive2 地址不能为空"}
	}

	creds := insecure.NewCredentials()
	if useTLS {
		creds = credentials.NewTLS(&tls.Config{MinVersion: tls.VersionTLS12})
	}

	conn, err := grpc.NewClient(
		target,
		grpc.WithTransportCredentials(creds),
		grpc.WithDefaultCallOptions(grpc.ForceCodec(wireCodec{})),
		grpc.WithKeepaliveParams(keepalive.ClientParameters{
			Time:                cd2KeepaliveTime,
			Timeout:             cd2KeepaliveTimeout,
			PermitWithoutStream: true,
		}),
	)
	if err != nil {
		return nil, wrapStopRun("连接 CloudDrive2 失败", err)
	}
	conn.Connect()
	return &Cd2Client{
		conn:           conn,
		target:         target,
		token:          strings.TrimSpace(token),
		useTLS:         useTLS,
		directURLCache: NewDirectURLCache(),
	}, nil
}

// BackendName returns "cd2".
func (c *Cd2Client) BackendName() string {
	return "cd2"
}

// Close closes the underlying gRPC client connection.
func (c *Cd2Client) Close() error {
	if c == nil || c.conn == nil {
		return nil
	}
	return c.conn.Close()
}

func (c *Cd2Client) callContext(ctx context.Context) (context.Context, context.CancelFunc) {
	if ctx == nil {
		ctx = context.Background()
	}
	if c.token != "" {
		ctx = metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+c.token)
	}
	return withTimeoutCap(ctx, cd2DefaultRPCTimeout)
}

// TestConnection verifies CloudDrive2 connectivity and auth by listing "/".
func (c *Cd2Client) TestConnection(ctx context.Context) error {
	if _, err := c.ListDir(ctx, "/"); err != nil {
		return wrapStopRun("CloudDrive2 连接测试失败", err)
	}
	return nil
}

// ResolveDir normalizes a CloudDrive2 directory path reference.
func (c *Cd2Client) ResolveDir(ctx context.Context, ref string) (string, error) {
	if ctx != nil && ctx.Err() != nil {
		return "", &StopRunError{Message: "任务已取消", Err: ctx.Err()}
	}
	return cleanCD2Path(ref), nil
}

// ListDir invokes CloudDrive2 GetSubFiles server stream for dirID.
func (c *Cd2Client) ListDir(ctx context.Context, dirID string) ([]Entry, error) {
	return c.listDirWithRefresh(ctx, dirID, false)
}

func (c *Cd2Client) listDirWithRefresh(ctx context.Context, dirID string, forceRefresh bool) ([]Entry, error) {
	if err := checkContextCanceled(ctx); err != nil {
		return nil, err
	}
	if c == nil || c.conn == nil {
		return nil, &StopRunError{Message: "CloudDrive2 客户端未初始化"}
	}
	dirPath := cleanCD2Path(dirID)
	callCtx, cancel := c.callContext(ctx)
	defer cancel()

	desc := &grpc.StreamDesc{
		StreamName:    "GetSubFiles",
		ServerStreams: true,
	}
	stream, err := c.conn.NewStream(callCtx, desc, cd2MethodGetSubFiles)
	if err != nil {
		return nil, wrapCloudOpError("CD2 GetSubFiles 调用失败: "+dirPath, err)
	}
	if err := stream.SendMsg(&listSubFileRequest{Path: dirPath, ForceRefresh: forceRefresh}); err != nil {
		return nil, wrapCloudOpError("CD2 发送 GetSubFiles 请求失败: "+dirPath, err)
	}
	if err := stream.CloseSend(); err != nil {
		return nil, wrapCloudOpError("CD2 CloseSend 失败: "+dirPath, err)
	}

	entries := make([]Entry, 0)
	for {
		var reply subFilesReply
		err := stream.RecvMsg(&reply)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, wrapCloudOpError("CD2 接收 GetSubFiles 响应失败: "+dirPath, err)
		}
		for _, f := range reply.SubFiles {
			if isCD2VirtualSearchFile(f) {
				continue
			}
			entryID := f.FullPathName
			if entryID == "" && f.Name != "" {
				entryID = joinCD2Path(dirPath, f.Name)
			}
			if entryID == "" {
				entryID = f.ID
			}
			if HasVirtualSearchPathSegment(entryID) {
				continue
			}
			var mtime int64
			if f.WriteTime != nil {
				mtime = f.WriteTime.Seconds
			}
			entries = append(entries, Entry{
				ID:    entryID,
				Name:  f.Name,
				IsDir: f.IsDirectory,
				Size:  f.Size,
				Mtime: mtime,
			})
		}
	}
	return entries, nil
}

func isCD2VirtualSearchFile(f cd2File) bool {
	if f.IsSearchResult {
		return true
	}
	if f.IsDirectory && IsVirtualSearchDirName(f.Name) {
		return true
	}
	return HasVirtualSearchPathSegment(f.FullPathName)
}

// Mkdir creates a folder under parentID and returns its path ID.
func (c *Cd2Client) Mkdir(ctx context.Context, parentID, name string, pacer *Pacer) (string, error) {
	if err := checkContextCanceled(ctx); err != nil {
		return "", err
	}
	if c == nil || c.conn == nil {
		return "", &StopRunError{Message: "CloudDrive2 客户端未初始化"}
	}
	parentPath := cleanCD2Path(parentID)
	name = strings.TrimSpace(name)
	if name == "" {
		return "", &StopRunError{Message: "目录名不能为空"}
	}

	if err := pacer.Act(ctx, "创建目录: "+name); err != nil {
		return "", err
	}
	targetPath := joinCD2Path(parentPath, name)
	if pacer != nil && pacer.DryRun {
		return targetPath, nil
	}

	invokeCreate := func() (createFolderResult, error) {
		callCtx, cancel := c.callContext(ctx)
		defer cancel()
		req := createFolderRequest{
			ParentPath: parentPath,
			FolderName: name,
		}
		var resp createFolderResult
		err := c.conn.Invoke(callCtx, cd2MethodCreateFolder, &req, &resp)
		return resp, err
	}

	resp, err := invokeCreate()
	// CloudDrive2 can momentarily fail with NotFound when creating a child under a freshly
	// created parent whose grandparent VFS cache has not refreshed yet. Force-refresh the
	// grandparent listing once; only retry CreateFolder if the parent directory is confirmed present.
	if parentPath != "/" &&
		((err != nil && isCloudNotFoundError(err)) ||
			(err == nil && resp.Result != nil && !resp.Result.Success && isCloudNotFoundMessage(resp.Result.ErrorMessage))) {
		grandParent := path.Dir(parentPath)
		parentBase := path.Base(parentPath)
		if entries, rErr := c.listDirWithRefresh(ctx, grandParent, true); rErr == nil {
			parentFound := false
			for _, ent := range entries {
				if ent.IsDir && ent.Name == parentBase {
					parentFound = true
					break
				}
			}
			if parentFound {
				resp, err = invokeCreate()
			}
		}
	}

	if err != nil {
		if isCD2AlreadyExistsError(err) {
			return c.verifyExistingCD2Dir(ctx, targetPath)
		}
		return "", wrapCloudOpError("CD2 创建目录失败: "+targetPath, err)
	}
	if resp.Result != nil && !resp.Result.Success {
		if isCD2AlreadyExists(resp.Result.ErrorMessage) {
			return c.verifyExistingCD2Dir(ctx, targetPath)
		}
		if isCloudNotFoundMessage(resp.Result.ErrorMessage) {
			return "", wrapNotFoundError(fmt.Sprintf("CD2 创建目录失败 (%s): %s", targetPath, resp.Result.ErrorMessage), nil)
		}
		return "", &StopRunError{
			Message: fmt.Sprintf("CD2 创建目录失败 (%s): %s", targetPath, resp.Result.ErrorMessage),
		}
	}
	if resp.FolderCreated != nil && resp.FolderCreated.FullPathName != "" {
		return resp.FolderCreated.FullPathName, nil
	}
	return targetPath, nil
}

func (c *Cd2Client) verifyExistingCD2Dir(ctx context.Context, targetPath string) (string, error) {
	info, err := c.FindFileInfo(ctx, targetPath)
	if err != nil {
		if isGRPCUnimplemented(err) {
			return targetPath, nil
		}
		return "", wrapCloudOpError("CD2 校验已存在目录失败: "+targetPath, err)
	}
	if info != nil && !info.IsDir {
		return "", &StopRunError{
			Message: fmt.Sprintf("CD2 创建目录失败 (%s): 同名路径已存在且不是目录", targetPath),
		}
	}
	if info != nil && info.FullPath != "" {
		return info.FullPath, nil
	}
	return targetPath, nil
}

// Rename renames a file or directory path on CloudDrive2.
func (c *Cd2Client) Rename(ctx context.Context, id, newName string, pacer *Pacer) error {
	if err := checkContextCanceled(ctx); err != nil {
		return err
	}
	if c == nil || c.conn == nil {
		return &StopRunError{Message: "CloudDrive2 客户端未初始化"}
	}
	filePath := cleanCD2Path(id)
	newName = strings.TrimSpace(newName)
	if newName == "" {
		return &StopRunError{Message: "新文件名不能为空"}
	}

	if err := pacer.Act(ctx, "重命名: "+path.Base(filePath)+" -> "+newName); err != nil {
		return err
	}
	if pacer != nil && pacer.DryRun {
		return nil
	}

	callCtx, cancel := c.callContext(ctx)
	defer cancel()

	req := renameFileRequest{
		TheFilePath: filePath,
		NewName:     newName,
	}
	var resp fileOperationResult
	if err := c.conn.Invoke(callCtx, cd2MethodRenameFile, &req, &resp); err != nil {
		return wrapCloudOpError("CD2 重命名失败: "+filePath, err)
	}
	if !resp.Success {
		if isCloudNotFoundMessage(resp.ErrorMessage) {
			return wrapNotFoundError(fmt.Sprintf("CD2 重命名失败 (%s): %s", filePath, resp.ErrorMessage), nil)
		}
		return &StopRunError{
			Message: fmt.Sprintf("CD2 重命名失败 (%s): %s", filePath, resp.ErrorMessage),
		}
	}
	return nil
}

// Move moves a file or directory into targetDirID using Rename conflict policy.
func (c *Cd2Client) Move(ctx context.Context, id, targetDirID string, pacer *Pacer) error {
	_, err := c.MoveWithResult(ctx, id, targetDirID, pacer)
	return err
}

// MoveWithResult moves a file or directory into targetDirID using Rename conflict policy and returns
// the actual destination path reported in ResultFilePaths when provided by CloudDrive2.
func (c *Cd2Client) MoveWithResult(ctx context.Context, id, targetDirID string, pacer *Pacer) (string, error) {
	if err := checkContextCanceled(ctx); err != nil {
		return "", err
	}
	if c == nil || c.conn == nil {
		return "", &StopRunError{Message: "CloudDrive2 客户端未初始化"}
	}
	srcPath := cleanCD2Path(id)
	destPath := cleanCD2Path(targetDirID)

	if err := pacer.Act(ctx, "移动: "+path.Base(srcPath)+" -> "+destPath); err != nil {
		return "", err
	}
	if pacer != nil && pacer.DryRun {
		return "", nil
	}

	callCtx, cancel := c.callContext(ctx)
	defer cancel()

	req := moveFileRequest{
		TheFilePaths:   []string{srcPath},
		DestPath:       destPath,
		ConflictPolicy: cd2ConflictPolicyRename,
	}
	var resp fileOperationResult
	if err := c.conn.Invoke(callCtx, cd2MethodMoveFile, &req, &resp); err != nil {
		return "", wrapCloudOpError("CD2 移动失败: "+srcPath, err)
	}
	if !resp.Success {
		if isCloudNotFoundMessage(resp.ErrorMessage) {
			return "", wrapNotFoundError(fmt.Sprintf("CD2 移动失败 (%s -> %s): %s", srcPath, destPath, resp.ErrorMessage), nil)
		}
		return "", &StopRunError{
			Message: fmt.Sprintf("CD2 移动失败 (%s -> %s): %s", srcPath, destPath, resp.ErrorMessage),
		}
	}
	for _, raw := range resp.ResultFilePaths {
		p := strings.ReplaceAll(strings.TrimSpace(raw), `\`, "/")
		if p == "" {
			continue
		}
		if strings.HasPrefix(p, "/") {
			return cleanCD2Path(p), nil
		}
		return joinCD2Path(destPath, p), nil
	}
	return "", nil
}

// BatchMove moves multiple paths into targetDirID using Rename conflict policy, automatically
// splitting into same-parent MoveFile RPCs (CloudDrive2 requires all entries in one MoveFile
// request to share the same parent directory), spending 1 Pacer op per source parent and
// mapping ResultFilePaths back to srcPath -> dstPath when provided.
func (c *Cd2Client) BatchMove(ctx context.Context, ids []string, targetDirID string, pacer *Pacer) (map[string]string, error) {
	if err := checkContextCanceled(ctx); err != nil {
		return nil, err
	}
	if c == nil || c.conn == nil {
		return nil, &StopRunError{Message: "CloudDrive2 客户端未初始化"}
	}
	cleaned := cleanCD2PathList(ids)
	result := make(map[string]string, len(cleaned))
	if len(cleaned) == 0 {
		return result, nil
	}
	dest := cleanCD2Path(targetDirID)

	var parentOrder []string
	byParent := make(map[string][]string)
	for _, srcPath := range cleaned {
		parent := path.Dir(srcPath)
		if _, exists := byParent[parent]; !exists {
			parentOrder = append(parentOrder, parent)
		}
		byParent[parent] = append(byParent[parent], srcPath)
	}

	for _, parent := range parentOrder {
		if err := checkContextCanceled(ctx); err != nil {
			return nil, err
		}
		batch := byParent[parent]
		if err := pacer.Act(ctx, fmt.Sprintf("批量移动 %d 个文件 -> %s", len(batch), dest)); err != nil {
			return nil, err
		}
		if pacer != nil && pacer.DryRun {
			continue
		}

		callCtx, cancel := c.callContext(ctx)
		req := moveFileRequest{
			TheFilePaths:   batch,
			DestPath:       dest,
			ConflictPolicy: cd2ConflictPolicyRename,
		}
		var resp fileOperationResult
		err := c.conn.Invoke(callCtx, cd2MethodMoveFile, &req, &resp)
		cancel()
		if err != nil {
			return nil, wrapCloudOpError("CD2 批量移动失败", err)
		}
		if !resp.Success {
			if isCloudNotFoundMessage(resp.ErrorMessage) {
				return nil, wrapNotFoundError(fmt.Sprintf("CD2 批量移动失败 (-> %s): %s", dest, resp.ErrorMessage), nil)
			}
			return nil, &StopRunError{
				Message: fmt.Sprintf("CD2 批量移动失败 (-> %s): %s", dest, resp.ErrorMessage),
			}
		}

		if len(resp.ResultFilePaths) == len(batch) {
			for i, raw := range resp.ResultFilePaths {
				p := strings.ReplaceAll(strings.TrimSpace(raw), `\`, "/")
				if p == "" {
					continue
				}
				if strings.HasPrefix(p, "/") {
					result[batch[i]] = cleanCD2Path(p)
				} else {
					result[batch[i]] = joinCD2Path(dest, p)
				}
			}
		} else if len(resp.ResultFilePaths) > 0 {
			srcByBase := make(map[string]string, len(batch))
			dupBase := make(map[string]bool)
			for _, src := range batch {
				b := path.Base(src)
				if _, exists := srcByBase[b]; exists {
					dupBase[b] = true
				} else {
					srcByBase[b] = src
				}
			}
			for _, raw := range resp.ResultFilePaths {
				p := strings.ReplaceAll(strings.TrimSpace(raw), `\`, "/")
				if p == "" {
					continue
				}
				var dst string
				if strings.HasPrefix(p, "/") {
					dst = cleanCD2Path(p)
				} else {
					dst = joinCD2Path(dest, p)
				}
				b := path.Base(dst)
				if !dupBase[b] {
					if src, ok := srcByBase[b]; ok {
						result[src] = dst
					}
				}
			}
		}
	}
	return result, nil
}

// Delete removes one or more paths on CloudDrive2.
func (c *Cd2Client) Delete(ctx context.Context, ids []string, pacer *Pacer, what string) error {
	if len(ids) == 0 {
		return nil
	}
	if err := checkContextCanceled(ctx); err != nil {
		return err
	}
	if c == nil || c.conn == nil {
		return &StopRunError{Message: "CloudDrive2 客户端未初始化"}
	}
	paths := make([]string, 0, len(ids))
	for _, id := range ids {
		if trimmed := strings.TrimSpace(id); trimmed != "" {
			paths = append(paths, cleanCD2Path(trimmed))
		}
	}
	if len(paths) == 0 {
		return nil
	}

	label := strings.TrimSpace(what)
	if label == "" {
		label = fmt.Sprintf("删除 %d 项", len(paths))
	}
	if err := pacer.Act(ctx, label); err != nil {
		return err
	}
	if pacer != nil && pacer.DryRun {
		return nil
	}

	callCtx, cancel := c.callContext(ctx)
	defer cancel()

	req := multiFileRequest{Paths: paths}
	var resp fileOperationResult
	if err := c.conn.Invoke(callCtx, cd2MethodDeleteFiles, &req, &resp); err != nil {
		return wrapCloudOpError("CD2 删除失败", err)
	}
	if !resp.Success {
		if isCloudNotFoundMessage(resp.ErrorMessage) {
			return wrapNotFoundError(fmt.Sprintf("CD2 删除失败: %s", resp.ErrorMessage), nil)
		}
		return &StopRunError{
			Message: fmt.Sprintf("CD2 删除失败: %s", resp.ErrorMessage),
		}
	}
	return nil
}

// GetDownloadSource resolves either a local FUSE path (when LocalMountPrefix matches) or CD2 download URL + headers.
func (c *Cd2Client) GetDownloadSource(ctx context.Context, fileID string, opts DownloadOptions) (*DownloadSource, error) {
	primary, _, err := c.getDownloadSourcePair(ctx, fileID, opts)
	return primary, err
}

func (c *Cd2Client) getDownloadSourcePair(ctx context.Context, fileID string, opts DownloadOptions) (primary *DownloadSource, fallback *DownloadSource, err error) {
	if err := checkContextCanceled(ctx); err != nil {
		return nil, nil, err
	}
	if c == nil || c.conn == nil {
		return nil, nil, &StopRunError{Message: "CloudDrive2 客户端未初始化"}
	}
	filePath := cleanCD2Path(fileID)
	if prefix := strings.TrimSpace(opts.LocalMountPrefix); prefix != "" && filePath != "/" {
		rel := strings.TrimPrefix(filePath, "/")
		candidatePath := filepath.Join(prefix, filepath.FromSlash(rel))
		if _, lstatErr := os.Lstat(candidatePath); lstatErr == nil {
			realPrefix, pErr := filepath.EvalSymlinks(prefix)
			if pErr != nil {
				return nil, nil, fmt.Errorf("解析本地挂载根目录失败: %w", pErr)
			}
			realPrefix, pErr = filepath.Abs(realPrefix)
			if pErr != nil {
				return nil, nil, fmt.Errorf("规范化本地挂载根目录失败: %w", pErr)
			}
			realTarget, tErr := filepath.EvalSymlinks(candidatePath)
			if tErr != nil {
				if !errors.Is(tErr, os.ErrNotExist) {
					return nil, nil, fmt.Errorf("解析本地挂载文件路径失败 (%s): %w", filePath, tErr)
				}
			} else {
				realTarget, tErr = filepath.Abs(realTarget)
				if tErr != nil {
					return nil, nil, fmt.Errorf("规范化本地挂载文件路径失败 (%s): %w", filePath, tErr)
				}
				if !isPathStrictlyInside(realPrefix, realTarget) {
					return nil, nil, fmt.Errorf("拒绝访问本地挂载目录越界路径: %s", filePath)
				}
				st, statErr := os.Stat(realTarget)
				if statErr == nil {
					if st.IsDir() {
						return nil, nil, fmt.Errorf("目标路径是目录，无法作为文件读取: %s", filePath)
					}
					info, findErr := c.FindFileInfo(ctx, filePath)
					if findErr != nil {
						return nil, nil, findErr
					}
					if info == nil || info.IsDir {
						return nil, nil, fmt.Errorf("CD2 目标路径不是有效文件: %s", filePath)
					}
					return &DownloadSource{LocalPath: realTarget}, nil, nil
				}
			}
		} else if !errors.Is(lstatErr, os.ErrNotExist) {
			return nil, nil, fmt.Errorf("检查本地挂载文件路径失败 (%s): %w", filePath, lstatErr)
		}
	}

	callCtx, cancel := c.callContext(ctx)
	defer cancel()

	req := getDownloadUrlPathRequest{
		Path:         filePath,
		LazyRead:     true,
		GetDirectURL: true,
	}
	var resp downloadUrlPathInfo
	if err := c.conn.Invoke(callCtx, cd2MethodGetDownloadUrlPath, &req, &resp); err != nil {
		return nil, nil, wrapCloudOpError("CD2 获取下载直链失败: "+filePath, err)
	}
	expiresAt := parseCD2ExpiresIn(resp.ExpiresIn, time.Now())

	baseHeaders := make(map[string]string, len(resp.AdditionalHeaders)+2)
	for k, v := range resp.AdditionalHeaders {
		baseHeaders[k] = v
	}
	if resp.UserAgent != "" {
		baseHeaders["User-Agent"] = resp.UserAgent
	}

	cloneHeaders := func() map[string]string {
		h := make(map[string]string, len(baseHeaders)+1)
		for k, v := range baseHeaders {
			h[k] = v
		}
		return h
	}

	buildProxySource := func(rawPath string) *DownloadSource {
		dlPath := strings.TrimSpace(rawPath)
		if dlPath == "" {
			return nil
		}
		headers := cloneHeaders()
		var resolvedURL string
		usedCD2Proxy := false
		if strings.HasPrefix(dlPath, "http://") || strings.HasPrefix(dlPath, "https://") {
			resolvedURL = dlPath
		} else {
			base := strings.TrimRight(strings.TrimSpace(opts.Cd2HttpBaseURL), "/")
			if base == "" {
				scheme := "http"
				if c.useTLS {
					scheme = "https"
				}
				base = scheme + "://" + c.target
			}
			if !strings.HasPrefix(dlPath, "/") {
				dlPath = "/" + dlPath
			}
			resolvedURL = base + dlPath
			usedCD2Proxy = true
		}
		if usedCD2Proxy && c.token != "" {
			hasAuth := false
			for k := range headers {
				if strings.EqualFold(k, "authorization") {
					hasAuth = true
					break
				}
			}
			if !hasAuth {
				headers["Authorization"] = "Bearer " + c.token
			}
		}
		return &DownloadSource{
			URL:       resolvedURL,
			Headers:   headers,
			ExpiresAt: expiresAt,
		}
	}

	directURL := strings.TrimSpace(resp.DirectURL)
	proxyPath := strings.TrimSpace(resp.DownloadURLPath)
	switch {
	case directURL != "":
		primary = &DownloadSource{
			URL:       directURL,
			Headers:   cloneHeaders(),
			ExpiresAt: expiresAt,
		}
		if proxyPath != "" {
			fallback = buildProxySource(proxyPath)
		}
		return primary, fallback, nil
	case proxyPath != "":
		return buildProxySource(proxyPath), nil, nil
	default:
		return nil, nil, fmt.Errorf("CD2 未返回可用下载直链: %s", filePath)
	}
}

func parseCD2ExpiresIn(raw uint64, now time.Time) int64 {
	if raw == 0 {
		return 0
	}
	if raw < cd2UnixTimestampMinSec {
		if raw > cd2MaxRelativeExpirySec {
			raw = cd2MaxRelativeExpirySec
		}
		return now.Add(time.Duration(raw) * time.Second).Unix()
	}
	if raw < cd2UnixTimestampMaxSec {
		return int64(raw)
	}
	if raw >= cd2UnixTimestampMinMS && raw < cd2UnixTimestampMaxMS {
		return int64(raw / 1000)
	}
	return 0
}

// DownloadBytes fetches file bytes up to maxBytes from local mount or CD2 download URL.
func (c *Cd2Client) DownloadBytes(ctx context.Context, fileID string, maxBytes int64, opts DownloadOptions) ([]byte, error) {
	if maxBytes <= 0 {
		maxBytes = 16 << 20
	}
	src, fallback, err := c.getDownloadSourcePair(ctx, fileID, opts)
	if err != nil {
		return nil, err
	}
	if src.LocalPath != "" {
		f, err := os.Open(src.LocalPath)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
		if err != nil {
			return nil, err
		}
		if int64(len(data)) > maxBytes {
			return nil, fmt.Errorf("file size exceeds limit %d bytes", maxBytes)
		}
		return data, nil
	}
	data, err := fetchBytesWithHeaders(ctx, src.URL, src.Headers, maxBytes)
	if err != nil && fallback != nil && strings.TrimSpace(fallback.URL) != "" && (ctx == nil || ctx.Err() == nil) {
		fbData, fbErr := fetchBytesWithHeaders(ctx, fallback.URL, fallback.Headers, maxBytes)
		if fbErr == nil {
			return fbData, nil
		}
		return nil, fmt.Errorf("直链下载失败 (%v); CD2 本地代理回退失败: %w", err, fbErr)
	}
	return data, err
}

// UploadFile creates and uploads a small file under parentDirID via CD2 CreateFile + WriteToFile.
func (c *Cd2Client) UploadFile(ctx context.Context, parentDirID, fileName string, data []byte, pacer *Pacer) (string, error) {
	if err := checkContextCanceled(ctx); err != nil {
		return "", err
	}
	if c == nil || c.conn == nil {
		return "", &StopRunError{Message: "CloudDrive2 客户端未初始化"}
	}
	parentPath := cleanCD2Path(parentDirID)
	fileName = strings.TrimSpace(fileName)
	if fileName == "" {
		return "", &StopRunError{Message: "上传文件名不能为空"}
	}
	targetPath := joinCD2Path(parentPath, fileName)

	if err := pacer.Act(ctx, "上传封面: "+fileName); err != nil {
		return "", err
	}
	if pacer != nil && pacer.DryRun {
		return targetPath, nil
	}

	var createResp createFileResult
	createReq := createFileRequest{ParentPath: parentPath, FileName: fileName}
	createCtx, cancelCreate := c.callContext(ctx)
	err := c.conn.Invoke(createCtx, cd2MethodCreateFile, &createReq, &createResp)
	cancelCreate()

	var (
		backupNameStr string
		backupPath    string
	)
	restoreBackup := func(cause error, removePartial bool) error {
		if backupPath == "" {
			return cause
		}
		rbBase := context.WithoutCancel(ctx)
		var cleanupErrs []error
		if removePartial {
			delCtx, cancelDel := c.callContext(rbBase)
			var delResp fileOperationResult
			derr := c.conn.Invoke(delCtx, cd2MethodDeleteFiles, &multiFileRequest{Paths: []string{targetPath}}, &delResp)
			cancelDel()
			if derr != nil {
				if !isCloudNotFoundError(derr) {
					cleanupErrs = append(cleanupErrs, fmt.Errorf("清理半成品残留失败 (%s): %w", targetPath, derr))
				}
			} else if !delResp.Success {
				if !isCloudNotFoundMessage(delResp.ErrorMessage) {
					msg := strings.TrimSpace(delResp.ErrorMessage)
					if msg == "" {
						msg = "unknown error"
					}
					cleanupErrs = append(cleanupErrs, fmt.Errorf("清理半成品残留失败 (%s): %s", targetPath, msg))
				}
			}
		}
		renCtx, cancelRen := c.callContext(rbBase)
		var renResp fileOperationResult
		rerr := c.conn.Invoke(renCtx, cd2MethodRenameFile, &renameFileRequest{
			TheFilePath: backupPath,
			NewName:     fileName,
		}, &renResp)
		cancelRen()
		if rerr != nil {
			errs := append([]error{cause, rerr}, cleanupErrs...)
			return &StopRunError{
				Message: fmt.Sprintf("CD2 覆盖 %s 失败且无法恢复备份 %s，请手动处理", targetPath, backupNameStr),
				Err:     errors.Join(errs...),
			}
		}
		if !renResp.Success {
			errs := append([]error{cause}, cleanupErrs...)
			return &StopRunError{
				Message: fmt.Sprintf("CD2 覆盖 %s 失败且无法恢复备份 %s (%s)，请手动处理", targetPath, backupNameStr, renResp.ErrorMessage),
				Err:     errors.Join(errs...),
			}
		}
		if len(cleanupErrs) > 0 {
			return fmt.Errorf("CD2 覆盖 %s 失败，已恢复原文件（但%v）: %w", targetPath, errors.Join(cleanupErrs...), cause)
		}
		return fmt.Errorf("CD2 覆盖 %s 失败，已恢复原文件: %w", targetPath, cause)
	}

	if err != nil {
		if !isCD2AlreadyExistsError(err) {
			return "", wrapCloudOpError("CD2 创建文件失败: "+targetPath, err)
		}
		// Refuse to rename/overwrite an existing directory; otherwise backup cleanup
		// would recursively delete the directory and everything inside it.
		info, findErr := c.FindFileInfo(ctx, targetPath)
		if findErr != nil {
			if !isGRPCUnimplemented(findErr) {
				return "", wrapCloudOpError("CD2 校验已存在目标类型失败: "+targetPath, findErr)
			}
			entries, listErr := c.ListDir(ctx, parentPath)
			if listErr != nil {
				return "", wrapCloudOpError("CD2 校验已存在目标类型失败: "+targetPath, listErr)
			}
			for _, e := range entries {
				if strings.EqualFold(e.Name, fileName) && e.IsDir {
					return "", fmt.Errorf("CD2 目标位置已存在同名目录 %s，拒绝覆盖: %w", targetPath, ErrAlreadyExists)
				}
			}
		} else if info == nil || info.IsDir || info.IsRoot || info.IsCloudRoot {
			return "", fmt.Errorf("CD2 目标位置已存在同名目录 %s，拒绝覆盖: %w", targetPath, ErrAlreadyExists)
		}
		// Backup existing file by renaming before writing the replacement so the
		// original is never permanently deleted prior to a verified upload.
		backupNameStr = backupName(fileName, replaceNow())
		backupPath = joinCD2Path(parentPath, backupNameStr)

		renCtx, cancelRen := c.callContext(ctx)
		var renResp fileOperationResult
		renErr := c.conn.Invoke(renCtx, cd2MethodRenameFile, &renameFileRequest{
			TheFilePath: targetPath,
			NewName:     backupNameStr,
		}, &renResp)
		cancelRen()
		if renErr != nil {
			return "", wrapCloudOpError("CD2 备份原文件失败: "+targetPath, renErr)
		}
		if !renResp.Success {
			return "", &StopRunError{
				Message: fmt.Sprintf("CD2 备份原文件失败 (%s): %s", targetPath, renResp.ErrorMessage),
			}
		}

		retryCtx, cancelRetry := c.callContext(ctx)
		retryErr := c.conn.Invoke(retryCtx, cd2MethodCreateFile, &createReq, &createResp)
		cancelRetry()
		if retryErr != nil {
			return "", restoreBackup(wrapCloudOpError("CD2 创建文件失败: "+targetPath, retryErr), false)
		}
	}
	if createResp.FileHandle == 0 {
		return "", restoreBackup(&StopRunError{Message: "CD2 CreateFile 未返回有效句柄: " + targetPath}, false)
	}

	closed := false
	abortHandle := func() {
		if closed {
			return
		}
		closed = true
		closeCtx, cancelClose := c.callContext(context.Background())
		defer cancelClose()
		var closeRes fileOperationResult
		_ = c.conn.Invoke(closeCtx, cd2MethodCloseFile, &closeFileRequest{
			FileHandle:        createResp.FileHandle,
			UploadImmediately: false,
		}, &closeRes)
	}
	defer abortHandle()

	cleanupBackup := func() {
		if backupPath == "" {
			return
		}
		delCtx, cancelDel := c.callContext(context.WithoutCancel(ctx))
		var delResp fileOperationResult
		_ = c.conn.Invoke(delCtx, cd2MethodDeleteFiles, &multiFileRequest{Paths: []string{backupPath}}, &delResp)
		cancelDel()
	}

	total := len(data)
	if total == 0 {
		closeCtx, cancelClose := c.callContext(ctx)
		var closeRes fileOperationResult
		cerr := c.conn.Invoke(closeCtx, cd2MethodCloseFile, &closeFileRequest{
			FileHandle:        createResp.FileHandle,
			UploadImmediately: true,
		}, &closeRes)
		cancelClose()
		if cerr != nil {
			abortHandle()
			return "", restoreBackup(wrapCloudOpError("CD2 关闭文件失败: "+targetPath, cerr), true)
		}
		if !closeRes.Success {
			abortHandle()
			return "", restoreBackup(&StopRunError{
				Message: fmt.Sprintf("CD2 关闭文件失败 (%s): %s", targetPath, closeRes.ErrorMessage),
			}, true)
		}
		closed = true
		cleanupBackup()
		return targetPath, nil
	}

	for offset := 0; offset < total; offset += cd2WriteChunkSize {
		if err := checkContextCanceled(ctx); err != nil {
			abortHandle()
			return "", restoreBackup(err, true)
		}
		end := offset + cd2WriteChunkSize
		if end > total {
			end = total
		}
		isLast := end == total
		chunk := data[offset:end]
		writeReq := writeFileRequest{
			FileHandle:        createResp.FileHandle,
			StartPos:          uint64(offset),
			Length:            uint64(len(chunk)),
			Buffer:            chunk,
			CloseFile:         isLast,
			UploadImmediately: isLast,
		}
		writeCtx, cancelWrite := c.callContext(ctx)
		var writeRes writeFileResult
		werr := c.conn.Invoke(writeCtx, cd2MethodWriteToFile, &writeReq, &writeRes)
		cancelWrite()
		if werr != nil {
			abortHandle()
			return "", restoreBackup(wrapCloudOpError("CD2 写入文件失败: "+targetPath, werr), true)
		}
		if writeRes.BytesWritten != uint64(len(chunk)) {
			abortHandle()
			return "", restoreBackup(&StopRunError{
				Message: fmt.Sprintf("CD2 写入字节数不完整 (%s): wrote %d, want %d", targetPath, writeRes.BytesWritten, len(chunk)),
			}, true)
		}
		if isLast {
			closed = true
		}
	}
	cleanupBackup()
	return targetPath, nil
}

func cleanCD2Path(p string) string {
	s := strings.ReplaceAll(strings.TrimSpace(p), `\`, "/")
	if s == "" || s == "/" {
		return "/"
	}
	if !strings.HasPrefix(s, "/") {
		s = "/" + s
	}
	cleaned := path.Clean(s)
	if cleaned == "." {
		return "/"
	}
	return cleaned
}

func joinCD2Path(parent, name string) string {
	p := cleanCD2Path(parent)
	n := strings.Trim(strings.ReplaceAll(strings.TrimSpace(name), `\`, "/"), "/")
	if n == "" {
		return p
	}
	if p == "/" {
		return "/" + n
	}
	return p + "/" + n
}

func isPathStrictlyInside(realRoot, realTarget string) bool {
	if realRoot == "" || realTarget == "" {
		return false
	}
	rel, err := filepath.Rel(realRoot, realTarget)
	if err != nil {
		return false
	}
	if rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	return !filepath.IsAbs(rel)
}

func isCD2AlreadyExistsError(err error) bool {
	if err == nil {
		return false
	}
	if st, ok := status.FromError(err); ok {
		if st.Code() == codes.AlreadyExists {
			return true
		}
		if st.Code() == codes.NotFound {
			return false
		}
		return isCD2AlreadyExists(st.Message())
	}
	return isCD2AlreadyExists(err.Error())
}

func isCD2AlreadyExists(errMsg string) bool {
	trimmed := strings.TrimSpace(errMsg)
	if trimmed == "" {
		return false
	}
	lower := strings.ToLower(trimmed)
	for _, neg := range []string{
		"not exist",
		"doesn't exist",
		"don't exist",
		"non-existent",
		"nonexistent",
		"no such",
		"not found",
	} {
		if strings.Contains(lower, neg) {
			return false
		}
	}
	for _, negCN := range []string{"不存在", "未找到", "找不到"} {
		if strings.Contains(trimmed, negCN) {
			return false
		}
	}
	if lower == "exists" || strings.HasSuffix(lower, ": exists") {
		return true
	}
	for _, pos := range []string{
		"already exist",
		"alreadyexists",
		"eexist",
		"file exists",
		"folder exists",
		"directory exists",
		"dir exists",
		"path exists",
		"target exists",
		"item exists",
		"name exists",
	} {
		if strings.Contains(lower, pos) {
			return true
		}
	}
	return strings.Contains(trimmed, "已存在") || strings.Contains(trimmed, "已经存在")
}

var (
	_ FileReplaceClient   = (*Cd2Client)(nil)
	_ FileMovePathClient  = (*Cd2Client)(nil)
	_ FileBatchMoveClient = (*Cd2Client)(nil)
	_ SafeDeleteClient    = (*Cd2Client)(nil)
	_ DirectURLResolver   = (*Cd2Client)(nil)
)

func (c *Cd2Client) getDirectURLCache() *DirectURLCache {
	if c == nil {
		return nil
	}
	c.cacheOnce.Do(func() {
		if c.directURLCache == nil {
			c.directURLCache = NewDirectURLCache()
		}
	})
	return c.directURLCache
}

// DirectURLCacheStats returns hit/miss counters and cached entry count for this CD2 client.
func (c *Cd2Client) DirectURLCacheStats() DirectURLCacheStats {
	cache := c.getDirectURLCache()
	if cache == nil {
		return DirectURLCacheStats{}
	}
	return cache.Stats()
}

// CacheStats returns direct URL cache hits, misses, and current entry count for this CD2 client.
func (c *Cd2Client) CacheStats() (hits, misses int64, size int) {
	stats := c.DirectURLCacheStats()
	return stats.Hits, stats.Misses, stats.Size
}

// ResetDirectURLCache clears cached direct URLs for this CD2 client.
func (c *Cd2Client) ResetDirectURLCache() {
	if cache := c.getDirectURLCache(); cache != nil {
		cache.Reset()
	}
}

func (c *Cd2Client) directURLCacheKey(req DirectURLRequest) (DirectURLCacheKey, string, error) {
	rawTarget := strings.TrimSpace(req.FilePath)
	if rawTarget == "" {
		rawTarget = strings.TrimSpace(req.FileID)
	}
	if rawTarget == "" {
		return DirectURLCacheKey{}, "", errors.New("CD2 解析直链需要 FilePath 或 FileID")
	}
	targetPath := cleanCD2Path(rawTarget)
	if targetPath == "/" {
		return DirectURLCacheKey{}, "", errors.New("CD2 直链目标不能是根目录")
	}

	httpBase := strings.TrimRight(strings.TrimSpace(req.Options.Cd2HttpBaseURL), "/")
	scope := c.StorageInstanceID()
	if httpBase != "" {
		if scope != "" {
			scope += "|" + httpBase
		} else {
			scope = httpBase
		}
	}

	// CD2 gRPC GetDownloadUrlPath does not vary by player User-Agent; omit UA
	// from the cache key so different players reuse the same cached direct URL.
	return DirectURLCacheKey{
		Backend:   "cd2",
		Scope:     scope,
		Key:       targetPath,
		UserAgent: "",
	}, targetPath, nil
}

// InvalidateDirectURL evicts the cached direct URL matching req (e.g. after an upstream HTTP 403).
func (c *Cd2Client) InvalidateDirectURL(req DirectURLRequest) {
	if c == nil {
		return
	}
	cache := c.getDirectURLCache()
	if cache == nil {
		return
	}
	key, _, err := c.directURLCacheKey(req)
	if err != nil {
		return
	}
	cache.InvalidateKey(key)
}

// ResolveDirectURL resolves a cached HTTP direct URL for CD2, always ignoring LocalMountPrefix.
func (c *Cd2Client) ResolveDirectURL(ctx context.Context, req DirectURLRequest) (*DirectURLResult, error) {
	if err := checkContextCanceled(ctx); err != nil {
		return nil, err
	}
	if c == nil || c.conn == nil {
		return nil, &StopRunError{Message: "CloudDrive2 客户端未初始化"}
	}

	cacheKey, targetPath, err := c.directURLCacheKey(req)
	if err != nil {
		return nil, err
	}

	cache := c.getDirectURLCache()
	return cache.Resolve(ctx, cacheKey, func(loadCtx context.Context) (*DirectURLResult, error) {
		// Force HTTP direct URL resolution by omitting LocalMountPrefix.
		src, err := c.GetDownloadSource(loadCtx, targetPath, DownloadOptions{
			Cd2HttpBaseURL: req.Options.Cd2HttpBaseURL,
		})
		if err != nil {
			return nil, err
		}
		if src == nil || strings.TrimSpace(src.URL) == "" {
			return nil, fmt.Errorf("CD2 未返回可用下载直链: %s", targetPath)
		}
		return &DirectURLResult{
			URL:       strings.TrimSpace(src.URL),
			Headers:   src.Headers,
			ExpiresAt: src.ExpiresAt,
		}, nil
	})
}

// StatObject fetches live entry metadata, parent directory path, and optional hash (e.g. "sha256:..."/"sha1:...") for a CD2 path.
func (c *Cd2Client) StatObject(ctx context.Context, id string) (Entry, string, string, error) {
	if err := checkContextCanceled(ctx); err != nil {
		return Entry{}, "", "", err
	}
	if c == nil || c.conn == nil {
		return Entry{}, "", "", &StopRunError{Message: "CloudDrive2 客户端未初始化"}
	}
	target := cleanCD2Path(id)
	info, err := c.FindFileInfo(ctx, target)
	if err != nil {
		return Entry{}, "", "", err
	}
	var hash string
	for _, alg := range []string{"sha256", "sha1", "md5"} {
		if v := strings.ToLower(strings.TrimSpace(info.Hashes[alg])); v != "" {
			hash = alg + ":" + v
			break
		}
	}
	name := info.Name
	if name == "" && target != "/" {
		name = path.Base(target)
	}
	return Entry{
		ID:    target,
		Name:  name,
		IsDir: info.IsDir,
		Size:  info.Size,
		Mtime: info.ModTime,
	}, path.Dir(target), hash, nil
}

// DeleteFile removes exactly one non-directory file on CloudDrive2 after confirming its object type.
func (c *Cd2Client) DeleteFile(ctx context.Context, id string, pacer *Pacer, what string) error {
	if err := checkContextCanceled(ctx); err != nil {
		return err
	}
	if c == nil || c.conn == nil {
		return &StopRunError{Message: "CloudDrive2 客户端未初始化"}
	}
	target := cleanCD2Path(id)
	if target == "" || target == "/" {
		return &StopRunError{Message: "拒绝删除 CloudDrive2 根目录"}
	}
	info, err := c.FindFileInfo(ctx, target)
	if err != nil {
		return err
	}
	if info.IsRoot || info.IsCloudRoot {
		return &StopRunError{Message: fmt.Sprintf("拒绝删除 CloudDrive2 根目录或云盘挂载点: %s", target)}
	}
	if info.IsDir {
		return fmt.Errorf("CD2 删除文件失败 (%s): %w", target, ErrIsDirectory)
	}
	label := strings.TrimSpace(what)
	if label == "" {
		label = "删除文件: " + path.Base(target)
	}
	if err := pacer.Act(ctx, label); err != nil {
		return err
	}
	if pacer != nil && pacer.DryRun {
		return nil
	}
	if pacer != nil && (pacer.DelayMin > 0 || pacer.DelayMax > 0) {
		current, cerr := c.FindFileInfo(ctx, target)
		if cerr != nil {
			return cerr
		}
		if current.IsDir {
			return fmt.Errorf("CD2 删除文件失败 (%s): %w", target, ErrIsDirectory)
		}
	}
	return c.Delete(ctx, []string{target}, nil, label)
}

// DeleteEmptyDir removes a CloudDrive2 directory only after verifying it is not root/cloud-root and ListDir confirms it is empty.
func (c *Cd2Client) DeleteEmptyDir(ctx context.Context, id string, pacer *Pacer, what string) error {
	if err := checkContextCanceled(ctx); err != nil {
		return err
	}
	if c == nil || c.conn == nil {
		return &StopRunError{Message: "CloudDrive2 客户端未初始化"}
	}
	target := cleanCD2Path(id)
	if target == "" || target == "/" {
		return &StopRunError{Message: "拒绝删除 CloudDrive2 根目录"}
	}
	info, err := c.FindFileInfo(ctx, target)
	if err != nil {
		return err
	}
	if info.IsRoot || info.IsCloudRoot {
		return &StopRunError{Message: fmt.Sprintf("拒绝删除 CloudDrive2 根目录或云盘挂载点: %s", target)}
	}
	if !info.IsDir {
		return fmt.Errorf("CD2 删除目录失败 (%s): %w", target, ErrNotDirectory)
	}
	entries, err := c.ListDir(ctx, target)
	if err != nil {
		return err
	}
	if len(entries) > 0 {
		return fmt.Errorf("CD2 删除目录失败 (%s): %w", target, ErrDirNotEmpty)
	}
	label := strings.TrimSpace(what)
	if label == "" {
		label = "删除空目录: " + path.Base(target)
	}
	if err := pacer.Act(ctx, label); err != nil {
		return err
	}
	if pacer != nil && pacer.DryRun {
		return nil
	}
	if pacer != nil && (pacer.DelayMin > 0 || pacer.DelayMax > 0) {
		entries, err = c.ListDir(ctx, target)
		if err != nil {
			return err
		}
		if len(entries) > 0 {
			return fmt.Errorf("CD2 删除目录失败 (%s): %w", target, ErrDirNotEmpty)
		}
	}
	return c.Delete(ctx, []string{target}, nil, label)
}

// ReplaceFile applies an OverwritePolicy to a generated file on CloudDrive2 using backup-then-upload with rollback
// (see ReplaceFile in replace.go).
func (c *Cd2Client) ReplaceFile(ctx context.Context, parentDirID, fileName string, data []byte, policy OverwritePolicy, pacer *Pacer) (ReplaceResult, error) {
	if c == nil || c.conn == nil {
		return ReplaceResult{}, &StopRunError{Message: "CloudDrive2 客户端未初始化"}
	}
	return ReplaceFile(ctx, c, c, parentDirID, fileName, data, policy, pacer)
}
