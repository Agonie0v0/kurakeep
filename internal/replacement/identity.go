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
	// IdentityMetadata: at least one moved file can only be verified by storage ID + size + mtime (backend cannot
	// hash cheaply). Fine for user-confirmed replacements, not sufficient for unattended auto-replace.
	IdentityMetadata = "size_mtime"
	// IdentityNone: no storage client was available at Preview time; nothing was verified live.
	IdentityNone = "none"
)

// contentHash returns the full-file "sha256:<hex>" content hash of fileID. Only local-filesystem-backed clients
// (storage.OSPathResolver) are hashed: remote backends would require downloading the whole video, so they report
// storage.ErrContentHashUnsupported and callers fall back to ID + size + mtime identity.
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
func planIdentityConfidence(hasClient bool, steps []Step) string {
	if !hasClient {
		return IdentityNone
	}
	for _, st := range steps {
		if st.Action != ActionRecycle && st.Action != ActionInstall && !(st.Action == ActionKeep && st.Kind == KindVideo) {
			continue
		}
		if !storage.IsContentHash(st.Fingerprint) {
			return IdentityMetadata
		}
	}
	return IdentityContentHash
}
