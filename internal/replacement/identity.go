package replacement

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"

	"github.com/Agonie0v0/kurakeep/internal/storage"
)

// Identity confidence levels reported in Plan.IdentityConfidence.
const (
	// IdentityContentHash: every file the plan moves has a full-content "sha256:" fingerprint, so Execute/Restore
	// detect any content change (including a 1-byte middle mutation with preserved size and mtime).
	IdentityContentHash = "content_sha256"
	// IdentityRemoteLocked: remote backend (115/CD2) where every moved file is locked by StorageFileID + Size + Mtime
	// (plus optional remote digest when exposed by the backend). Sufficient for legitimate auto-replacement.
	IdentityRemoteLocked = "remote_id_size_mtime"
	// IdentityMetadata: at least one moved file lacks a full lock (e.g. missing Mtime/Size/FileID on remote, or
	// missing SHA-256 on local OSPathResolver). Fine for manual review, not sufficient for unattended auto-replace.
	IdentityMetadata = "size_mtime"
	// IdentityNone: no storage client was available at Preview time; nothing was verified live.
	IdentityNone = "none"
)

type remoteStatClient interface {
	StatObject(ctx context.Context, id string) (storage.Entry, string, string, error)
}

func isOSPathResolverClient(c storage.Client) bool {
	_, ok := c.(storage.OSPathResolver)
	return ok
}

func isHexString(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return len(s) > 0
}

func isRemoteDigest(fp string) bool {
	fp = strings.TrimSpace(fp)
	if storage.IsContentHash(fp) {
		return true
	}
	if strings.HasPrefix(fp, "sha1:") && len(fp) == len("sha1:")+40 {
		return isHexString(fp[len("sha1:"):])
	}
	if strings.HasPrefix(fp, "md5:") && len(fp) == len("md5:")+32 {
		return isHexString(fp[len("md5:"):])
	}
	return false
}

func remoteDigest(ctx context.Context, client storage.Client, fileID string) string {
	if sc, ok := client.(remoteStatClient); ok && strings.TrimSpace(fileID) != "" {
		if _, _, hash, err := sc.StatObject(ctx, fileID); err == nil && isRemoteDigest(hash) {
			return strings.ToLower(strings.TrimSpace(hash))
		}
	}
	return ""
}

// contentHash returns the full-file "sha256:<hex>" content hash of fileID. Only local-filesystem-backed clients
// (storage.OSPathResolver) compute SHA-256 directly; remote backends expose available digests via StatObject or
// use StorageFileID + Size + Mtime identity locking.
func contentHash(ctx context.Context, client storage.Client, fileID string) (string, error) {
	if client == nil || strings.TrimSpace(fileID) == "" {
		return "", storage.ErrContentHashUnsupported
	}
	r, ok := client.(storage.OSPathResolver)
	if !ok {
		return "", storage.ErrContentHashUnsupported
	}
	if _, ok := r.ResolveOSPath(fileID); !ok {
		return "", storage.ErrContentHashUnsupported
	}
	return storage.ComputeFileSHA256(ctx, client, fileID)
}

// contentHashOrEmpty is contentHash without the error (empty when unsupported or failing).
func contentHashOrEmpty(ctx context.Context, client storage.Client, fileID string) string {
	h, err := contentHash(ctx, client, fileID)
	if err != nil {
		return ""
	}
	return h
}

// legacyQuickFPPattern matches the "<size>:<sha256 of head+tail>" fingerprints written by manifests before v2.0.2.
var legacyQuickFPPattern = regexp.MustCompile(`^\d+:[0-9a-f]{64}$`)

func isLegacyQuickFingerprint(fp string) bool { return legacyQuickFPPattern.MatchString(strings.TrimSpace(fp)) }

const legacyQuickHashChunkBytes = 64 * 1024

// legacyQuickFingerprint recomputes the pre-v2.0.2 head/tail fingerprint. It is ONLY used to verify recovery
// manifests recorded by older versions; new identities always use full-content SHA-256.
func legacyQuickFingerprint(ctx context.Context, client storage.Client, fileID string, size int64) string {
	acc, ok := client.(storage.FileAccessClient)
	if !ok || acc == nil || strings.TrimSpace(fileID) == "" {
		return ""
	}
	if src, err := acc.GetDownloadSource(ctx, fileID, storage.DownloadOptions{}); err == nil && src != nil && strings.TrimSpace(src.LocalPath) != "" {
		f, oerr := os.Open(src.LocalPath)
		if oerr == nil {
			defer f.Close()
			if st, serr := f.Stat(); serr == nil && !st.IsDir() {
				actualSize := st.Size()
				h := sha256.New()
				_, _ = fmt.Fprintf(h, "%d:", actualSize)
				buf := make([]byte, legacyQuickHashChunkBytes)
				if n, rerr := io.ReadFull(f, buf); n > 0 && (rerr == nil || rerr == io.EOF || rerr == io.ErrUnexpectedEOF) {
					_, _ = h.Write(buf[:n])
				}
				if actualSize > legacyQuickHashChunkBytes {
					if _, seekErr := f.Seek(actualSize-legacyQuickHashChunkBytes, io.SeekStart); seekErr == nil {
						if n, rerr := io.ReadFull(f, buf); n > 0 && (rerr == nil || rerr == io.EOF || rerr == io.ErrUnexpectedEOF) {
							_, _ = h.Write(buf[:n])
						}
					}
				}
				return fmt.Sprintf("%d:%s", actualSize, hex.EncodeToString(h.Sum(nil)))
			}
		}
	}
	if size >= 0 && size <= 1<<20 {
		if raw, err := acc.DownloadBytes(ctx, fileID, 1<<20, storage.DownloadOptions{}); err == nil {
			h := sha256.New()
			_, _ = fmt.Fprintf(h, "%d:", len(raw))
			headLen := min(len(raw), legacyQuickHashChunkBytes)
			_, _ = h.Write(raw[:headLen])
			if len(raw) > legacyQuickHashChunkBytes {
				_, _ = h.Write(raw[len(raw)-legacyQuickHashChunkBytes:])
			}
			return fmt.Sprintf("%d:%s", len(raw), hex.EncodeToString(h.Sum(nil)))
		}
	}
	return ""
}

// planIdentityConfidence derives Plan.IdentityConfidence from the moving steps (recycle/install)
// as well as incoming videos already residing in the target directory (ActionKeep).
func planIdentityConfidence(client storage.Client, steps []Step) string {
	if client == nil {
		return IdentityNone
	}
	_, isLocal := client.(storage.OSPathResolver)
	allSHA256 := true
	allRemoteLocked := true
	for _, st := range steps {
		if st.Action != ActionRecycle && st.Action != ActionInstall && !(st.Action == ActionKeep && st.Kind == KindVideo) {
			continue
		}
		if !storage.IsContentHash(st.Fingerprint) {
			allSHA256 = false
		}
		id := strings.TrimSpace(firstNonEmpty(st.StorageFileID, st.FileID))
		if id == "" || st.Size <= 0 || st.Mtime <= 0 {
			allRemoteLocked = false
		}
	}
	if allSHA256 {
		return IdentityContentHash
	}
	if !isLocal && allRemoteLocked {
		return IdentityRemoteLocked
	}
	return IdentityMetadata
}
