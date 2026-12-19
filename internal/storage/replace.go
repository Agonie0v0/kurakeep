package storage

import (
	"context"
	crand "crypto/rand"
	"errors"
	"fmt"
	"path"
	"strings"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/config"
)

// backendLocalName is the BackendName() of LocalClient (mirrors config.BackendLocal).
const backendLocalName = config.BackendLocal

// BackupPrefix prefixes the temporary backup name created while overwriting an existing file.
const BackupPrefix = ".kk_bak_"

// backupName returns ".kk_bak_<unix-nano>_<rand-hex>_<name>".
func backupName(name string, now time.Time) string {
	var suffix [4]byte
	_, _ = crand.Read(suffix[:])
	return fmt.Sprintf("%s%d_%x_%s", BackupPrefix, now.UnixNano(), suffix, name)
}

// IsBackupName reports whether name looks like a leftover backup created by ReplaceFile.
func IsBackupName(name string) bool {
	return strings.HasPrefix(name, BackupPrefix)
}

// replaceNow is overridable in tests.
var replaceNow = time.Now

// renamedID predicts the ID of an entry after Rename. Path-ID backends (CD2/local) change the ID,
// ID-based backends (115) keep it.
func renamedID(c Client, id, newName string) string {
	if strings.HasPrefix(id, "/") || strings.EqualFold(c.BackendName(), backendLocalName) {
		return joinCD2Path(path.Dir(cleanCD2Path(id)), newName)
	}
	return id
}

// ReplaceFile implements FileReplaceClient on top of any Client + FileUploadClient pair.
//
// Policy handling:
//   - target missing            -> upload, Action=created
//   - fail_if_exists            -> ErrAlreadyExists
//   - fill_missing              -> existing ID returned, Action=skipped_existing, nothing is touched
//   - overwrite                 -> existing file is renamed to ".kk_bak_<ts>_<name>", the new file is uploaded
//     and its ID verified, then the backup is deleted. When the upload fails (or returns an unusable ID) the backup
//     is renamed back to the original name so the previous file is never lost.
func ReplaceFile(
	ctx context.Context,
	c Client,
	up FileUploadClient,
	parentDirID, fileName string,
	data []byte,
	policy OverwritePolicy,
	pacer *Pacer,
) (ReplaceResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := checkContextCanceled(ctx); err != nil {
		return ReplaceResult{}, err
	}
	if c == nil || up == nil {
		return ReplaceResult{}, &StopRunError{Message: "storage client is nil"}
	}
	fileName = strings.TrimSpace(fileName)
	if fileName == "" || strings.ContainsAny(fileName, `/\`) || fileName == "." || fileName == ".." {
		return ReplaceResult{}, &StopRunError{Message: "上传文件名无效: " + fileName}
	}
	policy = NormalizeOverwritePolicy(string(policy))

	if pacer != nil && pacer.DryRun {
		id, err := up.UploadFile(ctx, parentDirID, fileName, data, pacer)
		if err != nil {
			return ReplaceResult{}, err
		}
		return ReplaceResult{ID: id, Action: ReplaceActionDryRun}, nil
	}

	entries, err := c.ListDir(ctx, parentDirID)
	if err != nil {
		return ReplaceResult{}, wrapStopRun("检查目标目录失败: "+fileName, err)
	}
	var existing *Entry
	for i := range entries {
		if !entries[i].IsDir && strings.EqualFold(entries[i].Name, fileName) {
			existing = &entries[i]
			break
		}
		if entries[i].IsDir && strings.EqualFold(entries[i].Name, fileName) {
			return ReplaceResult{}, fmt.Errorf("目标位置已存在同名目录 %s: %w", fileName, ErrAlreadyExists)
		}
	}

	if existing == nil {
		id, err := up.UploadFile(ctx, parentDirID, fileName, data, pacer)
		if err != nil {
			return ReplaceResult{}, err
		}
		return ReplaceResult{ID: id, Action: ReplaceActionCreated}, nil
	}

	switch policy {
	case OverwriteFillMissing:
		return ReplaceResult{ID: existing.ID, Action: ReplaceActionSkipped}, nil
	case OverwriteOverwrite:
		return overwriteExisting(ctx, c, up, parentDirID, fileName, data, *existing, pacer)
	default:
		return ReplaceResult{}, fmt.Errorf("目标已存在 %s，已保留原件: %w", fileName, ErrAlreadyExists)
	}
}

func overwriteExisting(
	ctx context.Context,
	c Client,
	up FileUploadClient,
	parentDirID, fileName string,
	data []byte,
	existing Entry,
	pacer *Pacer,
) (ReplaceResult, error) {
	bak := backupName(existing.Name, replaceNow())
	if err := c.Rename(ctx, existing.ID, bak, pacer); err != nil {
		return ReplaceResult{}, fmt.Errorf("备份原文件失败 (%s): %w", fileName, err)
	}
	backupID := renamedID(c, existing.ID, bak)

	rollback := func(cause error) (ReplaceResult, error) {
		// The caller's context may already be canceled; restoring must still run.
		rbCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 60*time.Second)
		defer cancel()
		var rbErrs []string
		if listed, lerr := c.ListDir(rbCtx, parentDirID); lerr == nil {
			// A partially written replacement under the original name must not shadow the backup.
			for _, e := range listed {
				if !e.IsDir && e.ID != backupID && strings.EqualFold(e.Name, existing.Name) {
					if derr := c.Delete(rbCtx, []string{e.ID}, nil, "清理上传失败残留: "+e.Name); derr != nil {
						rbErrs = append(rbErrs, "清理残留失败: "+derr.Error())
					}
				}
			}
		}
		if rerr := c.Rename(rbCtx, backupID, existing.Name, nil); rerr != nil {
			rbErrs = append(rbErrs, "恢复原文件失败: "+rerr.Error())
			return ReplaceResult{}, &StopRunError{
				Message: fmt.Sprintf("覆盖 %s 失败且无法恢复备份 %s，请手动处理", fileName, bak),
				Err:     errors.Join(append([]error{cause}, errors.New(strings.Join(rbErrs, "; ")))...),
			}
		}
		return ReplaceResult{}, fmt.Errorf("覆盖 %s 失败，已恢复原文件: %w", fileName, cause)
	}

	newID, err := up.UploadFile(ctx, parentDirID, fileName, data, pacer)
	if err != nil {
		return rollback(err)
	}
	if strings.TrimSpace(newID) == "" || newID == backupID {
		return rollback(errors.New("上传后未返回有效的新文件 ID"))
	}

	res := ReplaceResult{ID: newID, Action: ReplaceActionReplaced}
	if derr := c.Delete(ctx, []string{backupID}, pacer, "删除覆盖备份: "+bak); derr != nil {
		res.Warnings = append(res.Warnings, fmt.Sprintf("新文件已写入，但删除备份 %s 失败: %v", bak, derr))
	}
	return res, nil
}
