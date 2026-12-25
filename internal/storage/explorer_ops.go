package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"google.golang.org/grpc"
)

const (
	cd2MethodGetSearchResults           = "/clouddrive.CloudDriveFileSrv/GetSearchResults"
	cd2MethodFindFileByPath             = "/clouddrive.CloudDriveFileSrv/FindFileByPath"
	cd2MethodCopyFile                   = "/clouddrive.CloudDriveFileSrv/CopyFile"
	cd2MethodDeleteFilesPermanently     = "/clouddrive.CloudDriveFileSrv/DeleteFilesPermanently"
	cd2MethodGetFileDetailProperties    = "/clouddrive.CloudDriveFileSrv/GetFileDetailProperties"
	cd2MethodGetSpaceInfo               = "/clouddrive.CloudDriveFileSrv/GetSpaceInfo"
	cd2MethodAddSharedLink              = "/clouddrive.CloudDriveFileSrv/AddSharedLink"
	cd2MethodSyncFileChangesFromCloud   = "/clouddrive.CloudDriveFileSrv/SyncFileChangesFromCloud"

	// CD2ConflictPolicy values matching MoveFileRequest / CopyFileRequest ConflictPolicy enum.
	CD2ConflictOverwrite uint32 = 0
	CD2ConflictRename    uint32 = 1
	CD2ConflictSkip      uint32 = 2
)

// CloudFileDetail describes directory/file detail statistics from CloudDrive2.
type CloudFileDetail struct {
	TotalFileCount   int64  `json:"total_file_count"`
	TotalFolderCount int64  `json:"total_folder_count"`
	TotalSize        int64  `json:"total_size"`
	IsFaved          bool   `json:"is_faved"`
	IsShared         bool   `json:"is_shared"`
	OriginalPath     string `json:"original_path"`
}

// CloudSpaceInfo describes storage capacity metrics for a cloud drive path.
type CloudSpaceInfo struct {
	TotalSpace int64 `json:"total_space"`
	UsedSpace  int64 `json:"used_space"`
	FreeSpace  int64 `json:"free_space"`
}

// CloudSyncStats summarizes changes detected by SyncFileChangesFromCloud.
type CloudSyncStats struct {
	CreateCount uint64 `json:"create_count"`
	DeleteCount uint64 `json:"delete_count"`
	RenameCount uint64 `json:"rename_count"`
}

// CloudFileInfo holds rich metadata and capability flags decoded from CloudDriveFile.
type CloudFileInfo struct {
	ID                               string
	Name                             string
	FullPath                         string
	Size                             int64
	IsDir                            bool
	IsRoot                           bool
	IsCloudRoot                      bool
	IsCloudDirectory                 bool
	CreateTime                       int64
	ModTime                          int64
	AccessTime                       int64
	CloudName                        string
	CloudAccountID                   string
	CloudPath                        string
	CanSearch                        bool
	HasDetailProperties              bool
	Detail                           *CloudFileDetail
	CanOfflineDownload               bool
	CanAddShareLink                  bool
	CanDeletePermanently             bool
	CanSyncFileChangesFromCloud      bool
	SupportOfflineDownloadManagement bool
	ReadOnly                         bool
	Hashes                           map[string]string
}

// Optional explorer capability interfaces implemented by Cd2Client.

type ExplorerSubFileLister interface {
	ListSubFiles(ctx context.Context, dirPath string, forceRefresh bool) ([]CloudFileInfo, error)
}

type ExplorerInfoFinder interface {
	FindFileInfo(ctx context.Context, fullPath string) (*CloudFileInfo, error)
}

type ExplorerSearcher interface {
	SearchFiles(ctx context.Context, dirPath, query string, forceRefresh, fuzzy bool) ([]CloudFileInfo, error)
}

type ExplorerMover interface {
	MoveFiles(ctx context.Context, paths []string, destPath string, conflictPolicy uint32, moveAcrossClouds bool) error
}

type ExplorerCopier interface {
	CopyFiles(ctx context.Context, paths []string, destPath string, conflictPolicy uint32) error
}

type ExplorerPermanentDeleter interface {
	DeleteFilesPermanently(ctx context.Context, paths []string) error
}

type ExplorerDetailViewer interface {
	GetFileDetailProperties(ctx context.Context, targetPath string, forceRefresh bool) (*CloudFileDetail, error)
}

type ExplorerSpaceViewer interface {
	GetSpaceInfo(ctx context.Context, targetPath string) (*CloudSpaceInfo, error)
}

type ExplorerShareLinker interface {
	AddSharedLink(ctx context.Context, sharedURL, password, toFolder string) error
}

type ExplorerCloudSyncer interface {
	SyncFileChangesFromCloud(ctx context.Context, targetPath string) (*CloudSyncStats, error)
}

type ExplorerStreamUploader interface {
	UploadStream(ctx context.Context, parentDirID, fileName string, r io.Reader, pacer *Pacer) (string, int64, error)
}

// ExplorerExtendedClient aggregates all extended cloud file management capabilities.
type ExplorerExtendedClient interface {
	Client
	ExplorerSubFileLister
	ExplorerInfoFinder
	ExplorerSearcher
	ExplorerMover
	ExplorerCopier
	ExplorerPermanentDeleter
	ExplorerDetailViewer
	ExplorerSpaceViewer
	ExplorerShareLinker
	ExplorerCloudSyncer
	ExplorerStreamUploader
}

var _ ExplorerExtendedClient = (*Cd2Client)(nil)

// ListSubFiles lists children under dirPath with optional forceRefresh and full CloudDriveFile metadata.
func (c *Cd2Client) ListSubFiles(ctx context.Context, dirPath string, forceRefresh bool) ([]CloudFileInfo, error) {
	if err := checkContextCanceled(ctx); err != nil {
		return nil, err
	}
	if c == nil || c.conn == nil {
		return nil, &StopRunError{Message: "CloudDrive2 客户端未初始化"}
	}
	cleaned := cleanCD2Path(dirPath)
	callCtx, cancel := c.callContext(ctx)
	defer cancel()

	desc := &grpc.StreamDesc{
		StreamName:    "GetSubFiles",
		ServerStreams: true,
	}
	stream, err := c.conn.NewStream(callCtx, desc, cd2MethodGetSubFiles)
	if err != nil {
		return nil, wrapCloudOpError("CD2 GetSubFiles 调用失败: "+cleaned, err)
	}
	if err := stream.SendMsg(&listSubFileRequest{Path: cleaned, ForceRefresh: forceRefresh}); err != nil {
		return nil, wrapCloudOpError("CD2 发送 GetSubFiles 请求失败: "+cleaned, err)
	}
	if err := stream.CloseSend(); err != nil {
		return nil, wrapCloudOpError("CD2 CloseSend 失败: "+cleaned, err)
	}
	return recvCD2SubFiles(stream, cleaned, true)
}

// FindFileInfo fetches full CloudDriveFile metadata and capabilities for fullPath via FindFileByPath.
func (c *Cd2Client) FindFileInfo(ctx context.Context, fullPath string) (*CloudFileInfo, error) {
	if err := checkContextCanceled(ctx); err != nil {
		return nil, err
	}
	if c == nil || c.conn == nil {
		return nil, &StopRunError{Message: "CloudDrive2 客户端未初始化"}
	}
	cleaned := cleanCD2Path(fullPath)
	callCtx, cancel := c.callContext(ctx)
	defer cancel()

	req := findFileByPathRequest{Path: cleaned}
	var resp cd2File
	if err := c.conn.Invoke(callCtx, cd2MethodFindFileByPath, &req, &resp); err != nil {
		return nil, wrapCloudOpError("CD2 FindFileByPath 失败: "+cleaned, err)
	}
	info := cd2FileToCloudFileInfo(resp, "")
	if info.FullPath == "" {
		info.FullPath = cleaned
	}
	return &info, nil
}

// SearchFiles searches files under dirPath using CloudDrive2 GetSearchResults server stream.
func (c *Cd2Client) SearchFiles(ctx context.Context, dirPath, query string, forceRefresh, fuzzy bool) ([]CloudFileInfo, error) {
	if err := checkContextCanceled(ctx); err != nil {
		return nil, err
	}
	if c == nil || c.conn == nil {
		return nil, &StopRunError{Message: "CloudDrive2 客户端未初始化"}
	}
	q := strings.TrimSpace(query)
	if q == "" {
		return nil, &StopRunError{Message: "搜索关键词不能为空"}
	}
	cleaned := cleanCD2Path(dirPath)
	callCtx, cancel := c.callContext(ctx)
	defer cancel()

	desc := &grpc.StreamDesc{
		StreamName:    "GetSearchResults",
		ServerStreams: true,
	}
	stream, err := c.conn.NewStream(callCtx, desc, cd2MethodGetSearchResults)
	if err != nil {
		return nil, wrapStopRun("CD2 GetSearchResults 调用失败", err)
	}
	req := searchRequest{
		Path:         cleaned,
		SearchFor:    q,
		ForceRefresh: forceRefresh,
		FuzzyMatch:   fuzzy,
	}
	if err := stream.SendMsg(&req); err != nil {
		return nil, wrapStopRun("CD2 发送 GetSearchResults 请求失败", err)
	}
	if err := stream.CloseSend(); err != nil {
		return nil, wrapStopRun("CD2 CloseSend 失败", err)
	}
	return recvCD2SubFiles(stream, cleaned, false)
}

// MoveFiles batch-moves paths to destPath on CloudDrive2 with conflict policy and cross-cloud option.
func (c *Cd2Client) MoveFiles(ctx context.Context, paths []string, destPath string, conflictPolicy uint32, moveAcrossClouds bool) error {
	if err := checkContextCanceled(ctx); err != nil {
		return err
	}
	if c == nil || c.conn == nil {
		return &StopRunError{Message: "CloudDrive2 客户端未初始化"}
	}
	cleaned := cleanCD2PathList(paths)
	if len(cleaned) == 0 {
		return &StopRunError{Message: "请指定要移动的文件或目录"}
	}
	dest := cleanCD2Path(destPath)
	callCtx, cancel := c.callContext(ctx)
	defer cancel()

	req := moveFileRequest{
		TheFilePaths:           cleaned,
		DestPath:               dest,
		ConflictPolicy:         int32(conflictPolicy),
		ExplicitConflictPolicy: true,
		MoveAcrossClouds:       moveAcrossClouds,
	}
	var resp fileOperationResult
	if err := c.conn.Invoke(callCtx, cd2MethodMoveFile, &req, &resp); err != nil {
		return wrapCloudOpError("CD2 移动失败", err)
	}
	if !resp.Success {
		if isCloudNotFoundMessage(resp.ErrorMessage) {
			return wrapNotFoundError(fmt.Sprintf("CD2 移动失败: %s", resp.ErrorMessage), nil)
		}
		return &StopRunError{Message: fmt.Sprintf("CD2 移动失败: %s", resp.ErrorMessage)}
	}
	return nil
}

// CopyFiles batch-copies paths to destPath on CloudDrive2 with conflict policy.
func (c *Cd2Client) CopyFiles(ctx context.Context, paths []string, destPath string, conflictPolicy uint32) error {
	if err := checkContextCanceled(ctx); err != nil {
		return err
	}
	if c == nil || c.conn == nil {
		return &StopRunError{Message: "CloudDrive2 客户端未初始化"}
	}
	cleaned := cleanCD2PathList(paths)
	if len(cleaned) == 0 {
		return &StopRunError{Message: "请指定要复制的文件或目录"}
	}
	dest := cleanCD2Path(destPath)
	callCtx, cancel := c.callContext(ctx)
	defer cancel()

	req := copyFileRequest{
		TheFilePaths:           cleaned,
		DestPath:               dest,
		ConflictPolicy:         int32(conflictPolicy),
		ExplicitConflictPolicy: true,
	}
	var resp fileOperationResult
	if err := c.conn.Invoke(callCtx, cd2MethodCopyFile, &req, &resp); err != nil {
		return wrapStopRun("CD2 复制失败", err)
	}
	if !resp.Success {
		return &StopRunError{Message: fmt.Sprintf("CD2 复制失败: %s", resp.ErrorMessage)}
	}
	return nil
}

// DeleteFilesPermanently permanently deletes paths without moving to trash via DeleteFilesPermanently.
func (c *Cd2Client) DeleteFilesPermanently(ctx context.Context, paths []string) error {
	if err := checkContextCanceled(ctx); err != nil {
		return err
	}
	if c == nil || c.conn == nil {
		return &StopRunError{Message: "CloudDrive2 客户端未初始化"}
	}
	cleaned := cleanCD2PathList(paths)
	if len(cleaned) == 0 {
		return nil
	}
	callCtx, cancel := c.callContext(ctx)
	defer cancel()

	req := multiFileRequest{Paths: cleaned}
	var resp fileOperationResult
	if err := c.conn.Invoke(callCtx, cd2MethodDeleteFilesPermanently, &req, &resp); err != nil {
		return wrapStopRun("CD2 永久删除失败", err)
	}
	if !resp.Success {
		return &StopRunError{Message: fmt.Sprintf("CD2 永久删除失败: %s", resp.ErrorMessage)}
	}
	return nil
}

// GetFileDetailProperties queries recursive folder stats and sharing properties for targetPath.
func (c *Cd2Client) GetFileDetailProperties(ctx context.Context, targetPath string, forceRefresh bool) (*CloudFileDetail, error) {
	if err := checkContextCanceled(ctx); err != nil {
		return nil, err
	}
	if c == nil || c.conn == nil {
		return nil, &StopRunError{Message: "CloudDrive2 客户端未初始化"}
	}
	cleaned := cleanCD2Path(targetPath)
	callCtx, cancel := c.callContext(ctx)
	defer cancel()

	req := cd2FileRequest{Path: cleaned, ForceRefresh: forceRefresh}
	var resp cd2FileDetailProperties
	if err := c.conn.Invoke(callCtx, cd2MethodGetFileDetailProperties, &req, &resp); err != nil {
		return nil, wrapCloudOpError("CD2 获取详细属性失败: "+cleaned, err)
	}
	return &CloudFileDetail{
		TotalFileCount:   resp.TotalFileCount,
		TotalFolderCount: resp.TotalFolderCount,
		TotalSize:        resp.TotalSize,
		IsFaved:          resp.IsFaved,
		IsShared:         resp.IsShared,
		OriginalPath:     resp.OriginalPath,
	}, nil
}

// GetSpaceInfo queries total/used/free space for targetPath.
func (c *Cd2Client) GetSpaceInfo(ctx context.Context, targetPath string) (*CloudSpaceInfo, error) {
	if err := checkContextCanceled(ctx); err != nil {
		return nil, err
	}
	if c == nil || c.conn == nil {
		return nil, &StopRunError{Message: "CloudDrive2 客户端未初始化"}
	}
	cleaned := cleanCD2Path(targetPath)
	callCtx, cancel := c.callContext(ctx)
	defer cancel()

	req := cd2FileRequest{Path: cleaned}
	var resp cd2SpaceInfo
	if err := c.conn.Invoke(callCtx, cd2MethodGetSpaceInfo, &req, &resp); err != nil {
		return nil, wrapStopRun("CD2 获取空间信息失败: "+cleaned, err)
	}
	return &CloudSpaceInfo{
		TotalSpace: resp.TotalSpace,
		UsedSpace:  resp.UsedSpace,
		FreeSpace:  resp.FreeSpace,
	}, nil
}

// AddSharedLink saves a cloud share link into toFolder via CloudDrive2 AddSharedLink.
func (c *Cd2Client) AddSharedLink(ctx context.Context, sharedURL, password, toFolder string) error {
	if err := checkContextCanceled(ctx); err != nil {
		return err
	}
	if c == nil || c.conn == nil {
		return &StopRunError{Message: "CloudDrive2 客户端未初始化"}
	}
	u := strings.TrimSpace(sharedURL)
	if u == "" {
		return &StopRunError{Message: "分享链接不能为空"}
	}
	dest := cleanCD2Path(toFolder)
	if dest == "/" {
		return &StopRunError{Message: "转存目标目录不能为根目录 /"}
	}
	callCtx, cancel := c.callContext(ctx)
	defer cancel()

	req := cd2AddSharedLinkRequest{
		SharedLinkURL:  u,
		SharedPassword: strings.TrimSpace(password),
		ToFolder:       dest,
	}
	var resp cd2RestartOfflineResult
	if err := c.conn.Invoke(callCtx, cd2MethodAddSharedLink, &req, &resp); err != nil {
		return wrapStopRun("CD2 转存分享链接失败", err)
	}
	if (resp.HasSuccess && !resp.Success) || strings.TrimSpace(resp.ErrorMessage) != "" {
		return &StopRunError{Message: fmt.Sprintf("CD2 转存分享链接失败: %s", resp.ErrorMessage)}
	}
	return nil
}

// SyncFileChangesFromCloud triggers CloudDrive2 SyncFileChangesFromCloud for targetPath.
func (c *Cd2Client) SyncFileChangesFromCloud(ctx context.Context, targetPath string) (*CloudSyncStats, error) {
	if err := checkContextCanceled(ctx); err != nil {
		return nil, err
	}
	if c == nil || c.conn == nil {
		return nil, &StopRunError{Message: "CloudDrive2 客户端未初始化"}
	}
	cleaned := cleanCD2Path(targetPath)
	callCtx, cancel := c.callContext(ctx)
	defer cancel()

	req := cd2FileRequest{Path: cleaned}
	var resp cd2FileSystemChangeStatistics
	if err := c.conn.Invoke(callCtx, cd2MethodSyncFileChangesFromCloud, &req, &resp); err != nil {
		return nil, wrapStopRun("CD2 同步云端变化失败: "+cleaned, err)
	}
	return &CloudSyncStats{
		CreateCount: resp.CreateCount,
		DeleteCount: resp.DeleteCount,
		RenameCount: resp.RenameCount,
	}, nil
}

// UploadStream streams file data from r into parentDirID/fileName via CreateFile + WriteToFile + CloseFile
// without buffering the entire file in memory.
func (c *Cd2Client) UploadStream(ctx context.Context, parentDirID, fileName string, r io.Reader, pacer *Pacer) (string, int64, error) {
	if err := checkContextCanceled(ctx); err != nil {
		return "", 0, err
	}
	if c == nil || c.conn == nil {
		return "", 0, &StopRunError{Message: "CloudDrive2 客户端未初始化"}
	}
	parentPath := cleanCD2Path(parentDirID)
	fileName = strings.TrimSpace(fileName)
	if fileName == "" {
		return "", 0, &StopRunError{Message: "上传文件名不能为空"}
	}
	targetPath := joinCD2Path(parentPath, fileName)

	if err := pacer.Act(ctx, "上传文件: "+fileName); err != nil {
		return "", 0, err
	}
	if pacer != nil && pacer.DryRun {
		return targetPath, 0, nil
	}

	createCtx, cancelCreate := c.callContext(ctx)
	var createResp createFileResult
	createReq := createFileRequest{ParentPath: parentPath, FileName: fileName}
	err := c.conn.Invoke(createCtx, cd2MethodCreateFile, &createReq, &createResp)
	cancelCreate()
	if err != nil {
		return "", 0, wrapStopRun("CD2 创建文件失败: "+targetPath, err)
	}
	if createResp.FileHandle == 0 {
		return "", 0, &StopRunError{Message: "CD2 CreateFile 未返回有效句柄: " + targetPath}
	}

	closed := false
	defer func() {
		if !closed {
			closeCtx, cancelClose := c.callContext(context.Background())
			defer cancelClose()
			var closeRes fileOperationResult
			_ = c.conn.Invoke(closeCtx, cd2MethodCloseFile, &closeFileRequest{
				FileHandle:        createResp.FileHandle,
				UploadImmediately: false,
			}, &closeRes)
		}
	}()

	buf1 := make([]byte, cd2WriteChunkSize)
	buf2 := make([]byte, cd2WriteChunkSize)
	n1, err1 := readChunkFull(r, buf1)
	if err1 != nil && !errors.Is(err1, io.EOF) {
		return "", 0, wrapStopRun("读取上传文件流失败: "+targetPath, err1)
	}
	if n1 == 0 {
		closeCtx, cancelClose := c.callContext(ctx)
		var closeRes fileOperationResult
		cerr := c.conn.Invoke(closeCtx, cd2MethodCloseFile, &closeFileRequest{
			FileHandle:        createResp.FileHandle,
			UploadImmediately: true,
		}, &closeRes)
		cancelClose()
		if cerr != nil {
			return "", 0, wrapCloudOpError("CD2 关闭文件失败: "+targetPath, cerr)
		}
		if !closeRes.Success {
			return "", 0, &StopRunError{
				Message: fmt.Sprintf("CD2 关闭文件失败 (%s): %s", targetPath, closeRes.ErrorMessage),
			}
		}
		closed = true
		return targetPath, 0, nil
	}

	var offset uint64
	cur := buf1[:n1]
	for {
		if err := checkContextCanceled(ctx); err != nil {
			return "", int64(offset), err
		}
		n2, err2 := readChunkFull(r, buf2)
		if err2 != nil && !errors.Is(err2, io.EOF) {
			return "", int64(offset), wrapStopRun("读取上传文件流失败: "+targetPath, err2)
		}
		isLast := n2 == 0
		writeReq := writeFileRequest{
			FileHandle:        createResp.FileHandle,
			StartPos:          offset,
			Length:            uint64(len(cur)),
			Buffer:            cur,
			CloseFile:         isLast,
			UploadImmediately: isLast,
		}
		writeCtx, cancelWrite := c.callContext(ctx)
		var writeRes writeFileResult
		werr := c.conn.Invoke(writeCtx, cd2MethodWriteToFile, &writeReq, &writeRes)
		cancelWrite()
		if werr != nil {
			return "", int64(offset), wrapCloudOpError("CD2 写入文件失败: "+targetPath, werr)
		}
		if writeRes.BytesWritten != uint64(len(cur)) {
			return "", int64(offset), &StopRunError{
				Message: fmt.Sprintf("CD2 写入字节数不完整 (%s): wrote %d, want %d", targetPath, writeRes.BytesWritten, len(cur)),
			}
		}
		offset += uint64(len(cur))
		if isLast {
			closed = true
			break
		}
		buf1, buf2 = buf2, buf1
		cur = buf1[:n2]
	}
	return targetPath, int64(offset), nil
}

func readChunkFull(r io.Reader, buf []byte) (int, error) {
	n, err := io.ReadFull(r, buf)
	if errors.Is(err, io.ErrUnexpectedEOF) {
		return n, io.EOF
	}
	return n, err
}

func recvCD2SubFiles(stream grpc.ClientStream, fallbackDir string, filterSearchResult bool) ([]CloudFileInfo, error) {
	var out []CloudFileInfo
	for {
		var reply subFilesReply
		err := stream.RecvMsg(&reply)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, wrapCloudOpError("CD2 接收文件列表流失败: "+fallbackDir, err)
		}
		for _, f := range reply.SubFiles {
			if filterSearchResult {
				if isCD2VirtualSearchFile(f) {
					continue
				}
			} else if f.IsDirectory && IsVirtualSearchDirName(f.Name) {
				continue
			}
			info := cd2FileToCloudFileInfo(f, fallbackDir)
			if !filterSearchResult && HasVirtualSearchPathSegment(info.FullPath) {
				orig := ""
				if info.Detail != nil {
					orig = strings.TrimSpace(info.Detail.OriginalPath)
				}
				if orig != "" && !HasVirtualSearchPathSegment(orig) {
					cleanedOrig := cleanCD2Path(orig)
					info.FullPath = cleanedOrig
					info.ID = cleanedOrig
				}
			}
			out = append(out, info)
		}
	}
	return out, nil
}

func cd2FileToCloudFileInfo(f cd2File, fallbackDir string) CloudFileInfo {
	fullPath := f.FullPathName
	if fullPath == "" && f.Name != "" && fallbackDir != "" {
		fullPath = joinCD2Path(fallbackDir, f.Name)
	}
	if fullPath == "" {
		fullPath = f.ID
	}
	id := fullPath
	if id == "" {
		id = f.ID
	}

	var detail *CloudFileDetail
	if f.DetailProperties != nil {
		detail = &CloudFileDetail{
			TotalFileCount:   f.DetailProperties.TotalFileCount,
			TotalFolderCount: f.DetailProperties.TotalFolderCount,
			TotalSize:        f.DetailProperties.TotalSize,
			IsFaved:          f.DetailProperties.IsFaved,
			IsShared:         f.DetailProperties.IsShared,
			OriginalPath:     f.DetailProperties.OriginalPath,
		}
		if detail.OriginalPath == "" && f.OriginalPath != "" {
			detail.OriginalPath = f.OriginalPath
		}
	} else if f.OriginalPath != "" {
		detail = &CloudFileDetail{OriginalPath: f.OriginalPath}
	}

	var cloudName, cloudAccountID, cloudPath string
	readOnly := f.ReadOnly
	if f.CloudAPI != nil {
		cloudName = f.CloudAPI.Name
		cloudAccountID = f.CloudAPI.UserName
		cloudPath = f.CloudAPI.Path
		if f.CloudAPI.ReadOnly {
			readOnly = true
		}
	}

	hashes := make(map[string]string, len(f.FileHashes))
	for k, v := range f.FileHashes {
		if strings.TrimSpace(v) == "" {
			continue
		}
		switch k {
		case 1:
			hashes["md5"] = v
		case 2:
			hashes["sha1"] = v
		case 3:
			hashes["pikpak_sha1"] = v
		default:
			hashes[fmt.Sprintf("hash_%d", k)] = v
		}
	}

	return CloudFileInfo{
		ID:                               id,
		Name:                             f.Name,
		FullPath:                         fullPath,
		Size:                             f.Size,
		IsDir:                            f.IsDirectory,
		IsRoot:                           f.IsRoot,
		IsCloudRoot:                      f.IsCloudRoot,
		IsCloudDirectory:                 f.IsCloudDirectory,
		CreateTime:                       cd2TimestampSeconds(f.CreateTime),
		ModTime:                          cd2TimestampSeconds(f.WriteTime),
		AccessTime:                       cd2TimestampSeconds(f.AccessTime),
		CloudName:                        cloudName,
		CloudAccountID:                   cloudAccountID,
		CloudPath:                        cloudPath,
		CanSearch:                        f.CanSearch,
		HasDetailProperties:              f.HasDetailProperties,
		Detail:                           detail,
		CanOfflineDownload:               f.CanOfflineDownload,
		CanAddShareLink:                  f.CanAddShareLink,
		CanDeletePermanently:             f.CanDeletePermanently,
		CanSyncFileChangesFromCloud:      f.CanSyncFileChangesFromCloud,
		SupportOfflineDownloadManagement: f.SupportOfflineDownloadManagement,
		ReadOnly:                         readOnly,
		Hashes:                           hashes,
	}
}

func cd2TimestampSeconds(ts *cd2Timestamp) int64 {
	if ts == nil {
		return 0
	}
	return ts.Seconds
}

func cleanCD2PathList(paths []string) []string {
	out := make([]string, 0, len(paths))
	seen := make(map[string]struct{}, len(paths))
	for _, raw := range paths {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		p := cleanCD2Path(raw)
		if _, ok := seen[p]; ok {
			continue
		}
		seen[p] = struct{}{}
		out = append(out, p)
	}
	return out
}
