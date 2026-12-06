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
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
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
)

// Cd2Client implements Client against CloudDrive2's gRPC API without generated pb code.
type Cd2Client struct {
	conn   *grpc.ClientConn
	target string
	token  string
	useTLS bool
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
	)
	if err != nil {
		return nil, wrapStopRun("连接 CloudDrive2 失败", err)
	}
	return &Cd2Client{
		conn:   conn,
		target: target,
		token:  strings.TrimSpace(token),
		useTLS: useTLS,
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
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		return context.WithTimeout(ctx, cd2DefaultRPCTimeout)
	}
	return ctx, func() {}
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
	dirPath := cleanCD2Path(dirID)
	callCtx, cancel := c.callContext(ctx)
	defer cancel()

	desc := &grpc.StreamDesc{
		StreamName:    "GetSubFiles",
		ServerStreams: true,
	}
	stream, err := c.conn.NewStream(callCtx, desc, cd2MethodGetSubFiles)
	if err != nil {
		return nil, wrapStopRun("CD2 GetSubFiles 调用失败", err)
	}
	if err := stream.SendMsg(&listSubFileRequest{Path: dirPath}); err != nil {
		return nil, wrapStopRun("CD2 发送 GetSubFiles 请求失败", err)
	}
	if err := stream.CloseSend(); err != nil {
		return nil, wrapStopRun("CD2 CloseSend 失败", err)
	}

	entries := make([]Entry, 0)
	for {
		var reply subFilesReply
		err := stream.RecvMsg(&reply)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, wrapStopRun("CD2 接收 GetSubFiles 响应失败", err)
		}
		for _, f := range reply.SubFiles {
			entryID := f.FullPathName
			if entryID == "" && f.Name != "" {
				entryID = joinCD2Path(dirPath, f.Name)
			}
			if entryID == "" {
				entryID = f.ID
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

// Mkdir creates a folder under parentID and returns its path ID.
func (c *Cd2Client) Mkdir(ctx context.Context, parentID, name string, pacer *Pacer) (string, error) {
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

	callCtx, cancel := c.callContext(ctx)
	defer cancel()

	req := createFolderRequest{
		ParentPath: parentPath,
		FolderName: name,
	}
	var resp createFolderResult
	if err := c.conn.Invoke(callCtx, cd2MethodCreateFolder, &req, &resp); err != nil {
		return "", wrapStopRun("CD2 创建目录失败: "+targetPath, err)
	}
	if resp.Result != nil && !resp.Result.Success {
		if isCD2AlreadyExists(resp.Result.ErrorMessage) {
			return targetPath, nil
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

// Rename renames a file or directory path on CloudDrive2.
func (c *Cd2Client) Rename(ctx context.Context, id, newName string, pacer *Pacer) error {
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
		return wrapStopRun("CD2 重命名失败: "+filePath, err)
	}
	if !resp.Success {
		return &StopRunError{
			Message: fmt.Sprintf("CD2 重命名失败 (%s): %s", filePath, resp.ErrorMessage),
		}
	}
	return nil
}

// Move moves a file or directory into targetDirID using Rename conflict policy.
func (c *Cd2Client) Move(ctx context.Context, id, targetDirID string, pacer *Pacer) error {
	srcPath := cleanCD2Path(id)
	destPath := cleanCD2Path(targetDirID)

	if err := pacer.Act(ctx, "移动: "+path.Base(srcPath)+" -> "+destPath); err != nil {
		return err
	}
	if pacer != nil && pacer.DryRun {
		return nil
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
		return wrapStopRun("CD2 移动失败: "+srcPath, err)
	}
	if !resp.Success {
		return &StopRunError{
			Message: fmt.Sprintf("CD2 移动失败 (%s -> %s): %s", srcPath, destPath, resp.ErrorMessage),
		}
	}
	return nil
}

// Delete removes one or more paths on CloudDrive2.
func (c *Cd2Client) Delete(ctx context.Context, ids []string, pacer *Pacer, what string) error {
	if len(ids) == 0 {
		return nil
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
		return wrapStopRun("CD2 删除失败", err)
	}
	if !resp.Success {
		return &StopRunError{
			Message: fmt.Sprintf("CD2 删除失败: %s", resp.ErrorMessage),
		}
	}
	return nil
}

// GetDownloadSource resolves either a local FUSE path (when LocalMountPrefix matches) or CD2 download URL + headers.
func (c *Cd2Client) GetDownloadSource(ctx context.Context, fileID string, opts DownloadOptions) (*DownloadSource, error) {
	filePath := cleanCD2Path(fileID)
	if prefix := strings.TrimSpace(opts.LocalMountPrefix); prefix != "" {
		rel := strings.TrimPrefix(filePath, "/")
		localPath := filepath.Join(prefix, filepath.FromSlash(rel))
		if info, err := os.Stat(localPath); err == nil && !info.IsDir() {
			return &DownloadSource{LocalPath: localPath}, nil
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
		return nil, wrapStopRun("CD2 获取下载直链失败: "+filePath, err)
	}

	headers := make(map[string]string, len(resp.AdditionalHeaders)+2)
	for k, v := range resp.AdditionalHeaders {
		headers[k] = v
	}
	if resp.UserAgent != "" {
		headers["User-Agent"] = resp.UserAgent
	}

	var resolvedURL string
	usedCD2Proxy := false
	switch {
	case strings.TrimSpace(resp.DirectURL) != "":
		resolvedURL = strings.TrimSpace(resp.DirectURL)
	case strings.TrimSpace(resp.DownloadURLPath) != "":
		dlPath := strings.TrimSpace(resp.DownloadURLPath)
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
	default:
		return nil, fmt.Errorf("CD2 未返回可用下载直链: %s", filePath)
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
		URL:     resolvedURL,
		Headers: headers,
	}, nil
}

// DownloadBytes fetches file bytes up to maxBytes from local mount or CD2 download URL.
func (c *Cd2Client) DownloadBytes(ctx context.Context, fileID string, maxBytes int64, opts DownloadOptions) ([]byte, error) {
	if maxBytes <= 0 {
		maxBytes = 16 << 20
	}
	src, err := c.GetDownloadSource(ctx, fileID, opts)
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
	return fetchBytesWithHeaders(ctx, src.URL, src.Headers, maxBytes)
}

// UploadFile creates and uploads a small file under parentDirID via CD2 CreateFile + WriteToFile.
func (c *Cd2Client) UploadFile(ctx context.Context, parentDirID, fileName string, data []byte, pacer *Pacer) (string, error) {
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

	callCtx, cancel := c.callContext(ctx)
	defer cancel()

	var createResp createFileResult
	createReq := createFileRequest{ParentPath: parentPath, FileName: fileName}
	if err := c.conn.Invoke(callCtx, cd2MethodCreateFile, &createReq, &createResp); err != nil {
		// If file already exists and CreateFile refused, try deleting old cover once and recreating.
		if isCD2AlreadyExists(err.Error()) {
			var delResp fileOperationResult
			_ = c.conn.Invoke(callCtx, cd2MethodDeleteFiles, &multiFileRequest{Paths: []string{targetPath}}, &delResp)
			if retryErr := c.conn.Invoke(callCtx, cd2MethodCreateFile, &createReq, &createResp); retryErr != nil {
				return "", wrapStopRun("CD2 创建文件失败: "+targetPath, retryErr)
			}
		} else {
			return "", wrapStopRun("CD2 创建文件失败: "+targetPath, err)
		}
	}
	if createResp.FileHandle == 0 {
		return "", &StopRunError{Message: "CD2 CreateFile 未返回有效句柄: " + targetPath}
	}

	closed := false
	defer func() {
		if !closed {
			closeCtx, cancelClose := c.callContext(context.Background())
			defer cancelClose()
			var closeRes fileOperationResult
			_ = c.conn.Invoke(closeCtx, cd2MethodCloseFile, &closeFileRequest{
				FileHandle:        createResp.FileHandle,
				UploadImmediately: true,
			}, &closeRes)
		}
	}()

	total := len(data)
	if total == 0 {
		var closeRes fileOperationResult
		if err := c.conn.Invoke(callCtx, cd2MethodCloseFile, &closeFileRequest{
			FileHandle:        createResp.FileHandle,
			UploadImmediately: true,
		}, &closeRes); err != nil {
			return "", wrapStopRun("CD2 关闭文件失败: "+targetPath, err)
		}
		closed = true
		return targetPath, nil
	}

	for offset := 0; offset < total; offset += cd2WriteChunkSize {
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
		var writeRes writeFileResult
		if err := c.conn.Invoke(callCtx, cd2MethodWriteToFile, &writeReq, &writeRes); err != nil {
			return "", wrapStopRun("CD2 写入文件失败: "+targetPath, err)
		}
		if isLast {
			closed = true
		}
	}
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

func isCD2AlreadyExists(errMsg string) bool {
	lower := strings.ToLower(errMsg)
	return strings.Contains(lower, "already exist") ||
		strings.Contains(lower, "exists") ||
		strings.Contains(errMsg, "已存在")
}
