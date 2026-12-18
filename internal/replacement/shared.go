package replacement

import (
	"context"
	"path"
	"strings"

	"github.com/Agonie0v0/kurakeep/internal/cleaner"
	"github.com/Agonie0v0/kurakeep/internal/jav"
	"github.com/Agonie0v0/kurakeep/internal/metadata"
)

const (
	noteSharedDir   = "目录内还有其他作品，通用素材被共用，保留"
	noteSharedByRef = "素材被其他作品引用，保留"
	noteSharedCheck = "无法确认素材是否被其他作品共用，保守保留"
)

// protectSharedAssets turns recycle steps of existing assets that are (or may be) shared with another work into
// keep steps: assets referenced by another media item (CountMediaAssetReferences), and generic assets such as
// movie.nfo / poster.jpg / fanart.jpg in a directory that also holds another video work. Assets whose file name
// carries this work's number (e.g. ABC-001-CD1.srt) stay exclusive even in a shared directory.
func (s *Service) protectSharedAssets(ctx context.Context, steps []Step, existing, incoming Version, number string, mediaItemID int64) []Step {
	hasAssetRecycle := false
	for _, st := range steps {
		if st.Action == ActionRecycle && st.Kind == KindAsset {
			hasAssetRecycle = true
			break
		}
	}
	if !hasAssetRecycle {
		return steps
	}
	number = firstNonEmpty(number, metadata.CanonicalNumber(firstNonEmpty(existing.Number, incoming.Number)))
	dirShared := s.isMultiWorkDir(ctx, existing, incoming, number, mediaItemID)
	var refs AssetReferenceStore
	if mediaItemID > 0 && s.store != nil {
		refs, _ = s.store.(AssetReferenceStore)
	}
	for i := range steps {
		st := &steps[i]
		if st.Action != ActionRecycle || st.Kind != KindAsset {
			continue
		}
		if dirShared && !assetNamedForWork(st.FromPath, number) {
			st.Action, st.Note = ActionKeep, noteSharedDir
			continue
		}
		if refs == nil {
			continue
		}
		n, err := refs.CountMediaAssetReferences(ctx, st.FromPath, mediaItemID)
		switch {
		case err != nil:
			st.Action, st.Note = ActionKeep, noteSharedCheck
		case n > 0:
			st.Action, st.Note = ActionKeep, noteSharedByRef
		}
	}
	// An incoming asset with the same name as a kept shared asset cannot be installed next to it; leave it where it
	// is instead of failing the whole replacement on a name collision.
	keptNames := map[string]bool{}
	for _, st := range steps {
		if st.Action == ActionKeep && st.Kind == KindAsset && pathKey(path.Dir(st.FromPath)) == pathKey(existing.Dir) {
			keptNames[strings.ToLower(path.Base(st.FromPath))] = true
		}
	}
	for i := range steps {
		st := &steps[i]
		if st.Action == ActionInstall && st.Kind == KindAsset && keptNames[strings.ToLower(st.Name)] &&
			pathKey(firstNonEmpty(st.ToDir, existing.Dir)) == pathKey(existing.Dir) {
			st.Action, st.ToDir, st.Note = ActionKeep, "", "目标目录已有同名共用素材，未移入"
		}
	}
	return steps
}

// isMultiWorkDir reports whether existing.Dir also holds another work: another media item indexed in the same
// directory (DB), or a live video file that does not belong to this work.
func (s *Service) isMultiWorkDir(ctx context.Context, existing, incoming Version, number string, mediaItemID int64) bool {
	dir := cleanPath(existing.Dir)
	if dir == "" && existing.DirID == "" {
		return false
	}
	if mediaItemID > 0 && s.store != nil {
		if ds, ok := s.store.(DirSharingStore); ok {
			n, err := ds.CountOtherMediaItemsInDir(ctx, mediaItemID, dir, existing.DirID)
			if err != nil || n > 0 {
				return true // unknown => conservative
			}
		}
	}
	if s.client == nil {
		return false
	}
	dirID := strings.TrimSpace(existing.DirID)
	if dirID == "" {
		var err error
		dirID, err = s.client.ResolveDir(ctx, dir)
		if err != nil {
			return false
		}
	}
	entries, err := s.client.ListDir(ctx, dirID)
	if err != nil {
		return false
	}
	ownPaths := map[string]bool{}
	ownIDs := map[string]bool{}
	for _, v := range []Version{existing, incoming} {
		for _, f := range v.Files {
			ownPaths[pathKey(f.Path)] = true
			if f.FileID != "" {
				ownIDs[f.FileID] = true
			}
		}
	}
	for _, e := range entries {
		if e.IsDir || !cleaner.IsVideo(e.Name) {
			continue
		}
		if ownPaths[pathKey(joinStoragePath(dir, e.Name))] || (e.ID != "" && ownIDs[e.ID]) {
			continue
		}
		if parsed := jav.ParseName(e.Name); parsed.IsJAV && parsed.Number != "" && number != "" && metadata.SameNumber(parsed.Number, number) {
			continue // another copy/part of the same work, not a different work
		}
		return true
	}
	return false
}

// assetNamedForWork reports whether the asset file name carries the work number (exclusive to this work).
func assetNamedForWork(assetPath, number string) bool {
	if strings.TrimSpace(number) == "" {
		return false
	}
	base := path.Base(assetPath)
	if parsed := jav.ParseName(base); parsed.IsJAV && parsed.Number != "" && metadata.SameNumber(parsed.Number, number) {
		return true
	}
	n := metadata.NormalizeAlnum(number)
	return n != "" && strings.Contains(metadata.NormalizeAlnum(base), n)
}
