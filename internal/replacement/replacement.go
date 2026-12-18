// Package replacement implements the quality / subtitle upgrade engine: it decides whether an incoming
// version of a work should replace the existing library version, executes the replacement by moving the old
// version into a recycle directory (never deleting), records a recovery manifest and can restore it later.
package replacement

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/jav"
	"github.com/Agonie0v0/kurakeep/internal/metadata"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

// Decisions reported in Plan.Decision.
const (
	DecisionReplace = "replace"
	DecisionKeep    = "keep"
	DecisionReject  = "reject"
)

// Step actions reported in Step.Action.
const (
	ActionRecycle = "recycle" // existing item moved into the recycle directory
	ActionInstall = "install" // incoming item moved into the library directory
	ActionKeep    = "keep"    // item left untouched (shared asset / already in place)
)

// Step kinds reported in Step.Kind.
const (
	KindVideo = "video"
	KindAsset = "asset"
)

// Record statuses (mirrors db.ReplacementRecord.Status).
const (
	StatusReplaced = "replaced"
	StatusRestored = "restored"
)

// defaultQualityOrder is used when config.ReplacementConfig.QualityOrder is empty (highest first).
var defaultQualityOrder = []string{"8K", "4K", "2K", "1080P", "720P", "SD"}

// Store is the persistence subset used by Service. *db.DB satisfies it.
type Store interface {
	InsertReplacementRecord(ctx context.Context, rec *db.ReplacementRecord) error
	GetReplacementRecord(ctx context.Context, id int64) (*db.ReplacementRecord, error)
	ListReplacementRecords(ctx context.Context, status string, mediaItemID int64, limit int) ([]db.ReplacementRecord, error)
	MarkReplacementRestored(ctx context.Context, id int64) error
}

var _ Store = (*db.DB)(nil)

// MediaIndexStore is optionally implemented by the Store (*db.DB does) so Execute/Restore keep media_items and
// media_files in sync with the files actually present in the library after the move.
type MediaIndexStore interface {
	GetMediaItem(ctx context.Context, id int64) (*db.MediaItem, error)
	UpsertMediaItem(ctx context.Context, item *db.MediaItem) error
	ListMediaFiles(ctx context.Context, mediaItemID int64) ([]db.MediaFile, error)
	ReplaceMediaFilesForItem(ctx context.Context, mediaItemID int64, files []db.MediaFile) error
}

// AssetReferenceStore is optionally implemented by the Store to report assets referenced by other media items.
type AssetReferenceStore interface {
	CountMediaAssetReferences(ctx context.Context, localPath string, excludeMediaItemID int64) (int, error)
}

// mediaAssetsStore is optionally implemented by the Store to read indexed media assets.
type mediaAssetsStore interface {
	ListMediaAssets(ctx context.Context, mediaItemID int64) ([]db.MediaAsset, error)
}

// DirSharingStore is optionally implemented by the Store to report other media items in the same directory.
type DirSharingStore interface {
	CountOtherMediaItemsInDir(ctx context.Context, excludeID int64, targetDir, targetDirID string) (int, error)
}

var (
	_ MediaIndexStore     = (*db.DB)(nil)
	_ AssetReferenceStore = (*db.DB)(nil)
	_ DirSharingStore     = (*db.DB)(nil)
)

// Service previews, executes and restores replacements.
type Service struct {
	client       storage.Client
	store        Store
	cfg          config.ReplacementConfig
	storageScope string

	// Pacer optionally rate-limits forward moves (rollback moves are never paced or capped).
	Pacer *storage.Pacer
}

// New constructs a Service.
func New(client storage.Client, store Store, cfg config.ReplacementConfig) *Service {
	return &Service{client: client, store: store, cfg: cfg, storageScope: storage.InstanceID(config.AppConfig{}, client)}
}

// WithStorageConfig provides the account/address for adapters that only expose BackendName.
func (s *Service) WithStorageConfig(cfg config.AppConfig) *Service {
	s.storageScope = storage.InstanceID(cfg, s.client)
	return s
}

// Config returns the replacement configuration the service was built with.
func (s *Service) Config() config.ReplacementConfig { return s.cfg }

// VideoFile is one video file of a version.
type VideoFile struct {
	Path          string `json:"path"`                      // storage path ("/lib/ABC-123/ABC-123.mp4")
	FileID        string `json:"file_id,omitempty"`         // storage ID; defaults to Path (path-ID backends)
	StorageFileID string `json:"storage_file_id,omitempty"` // explicit storage file ID (mirrors FileID)
	PickCode      string `json:"pick_code,omitempty"`       // 115 pick_code (or backend file key)
	ParentDirID   string `json:"parent_dir_id,omitempty"`   // direct parent directory ID
	TargetName    string `json:"target_name,omitempty"`   // target filename after install rename
	Size          int64  `json:"size"`
	Mtime         int64  `json:"mtime,omitempty"`
	Fingerprint   string `json:"fingerprint,omitempty"`
	// Quality is e.g. 8k, 4k, 2k, 1080p, 720p, sd, unknown. Empty => inferred from the file name.
	Quality string `json:"quality,omitempty"`
	// HasSubtitle marks hard/embedded Chinese subtitles. Also inferred (OR) from the file name (-C, 中字...).
	HasSubtitle bool `json:"has_subtitle"`
	// Part is the 1-based part number of a multi-part work, 0 for a single full file. 0 => inferred from name.
	Part int `json:"part"`
}

// AssetIdentity records the pre-stored file identity of an asset for verification.
type AssetIdentity struct {
	ID          string `json:"id,omitempty"`
	Size        int64  `json:"size,omitempty"`
	Mtime       int64  `json:"mtime,omitempty"`
	Fingerprint string `json:"fingerprint,omitempty"`
}

// Version describes one version of a work (existing library copy or incoming candidate).
type Version struct {
	Number        string      `json:"number"`
	ProductID     string      `json:"product_id,omitempty"`
	Dir           string      `json:"dir"`                       // storage path of the directory; defaults to the first file's directory
	DirID         string      `json:"dir_id,omitempty"`          // storage directory ID (important for 115 CIDs)
	LibraryRootID string      `json:"library_root_id,omitempty"` // owning library root directory ID
	Files         []VideoFile `json:"files"`
	// Assets are nfo/poster/fanart/subtitle paths belonging to the version (usually in Dir).
	Assets []string `json:"assets,omitempty"`
	// AssetIDs optionally maps asset path -> storage ID (needed for ID-based backends such as 115).
	AssetIDs map[string]string `json:"asset_ids,omitempty"`
	// AssetParentDirIDs optionally maps asset path -> direct parent directory ID (e.g. extrafanart subdir on 115).
	AssetParentDirIDs map[string]string `json:"asset_parent_dir_ids,omitempty"`
	// AssetTargetNames optionally maps incoming asset path -> target base filename after install.
	AssetTargetNames map[string]string `json:"asset_target_names,omitempty"`
	// AssetMeta optionally carries pre-stored DB identity (size/mtime/sha256) keyed by asset path.
	AssetMeta map[string]AssetIdentity `json:"asset_meta,omitempty"`
	StrmPath  string                   `json:"strm_path,omitempty"`
}

// PreviewRequest asks for a replacement decision.
type PreviewRequest struct {
	Existing Version `json:"existing"`
	Incoming Version `json:"incoming"`
	// Force overrides the comparison (quality/subtitle/size/whitelist) but never identity, parts or STRM checks.
	Force bool `json:"force"`
	// StrmOriginals optionally maps strm path -> original video path (used by link_strm_original).
	StrmOriginals map[string]string `json:"strm_originals,omitempty"`
	// LibraryRoot is the base directory for a relative RecycleDir. Defaults to the parent of Existing.Dir so the
	// recycle bin stays on the same drive/cloud as the library.
	LibraryRoot string `json:"library_root,omitempty"`
	// LibraryRootID is the storage directory ID of LibraryRoot (essential on 115 CID roots).
	LibraryRootID string `json:"library_root_id,omitempty"`
	// MediaItemID is the media_items row of Existing (0 = unknown). Used to detect assets shared with other works.
	MediaItemID int64 `json:"media_item_id,omitempty"`
}

// Score summarizes a version for comparison.
type Score struct {
	Quality     string `json:"quality"` // normalized (e.g. 4K), empty when unknown
	Rank        int    `json:"rank"`    // higher is better, 0 = unknown
	HasSubtitle bool   `json:"has_subtitle"`
	Size        int64  `json:"size"`  // total size of the best file per part
	Parts       []int  `json:"parts"` // distinct part numbers (0 = single full file)
}

// Step is one planned file operation.
type Step struct {
	Action        string `json:"action"` // recycle | install | keep
	Kind          string `json:"kind"`   // video | asset
	Name          string `json:"name"`
	TargetName    string `json:"target_name,omitempty"` // desired base name in target dir after install
	FromPath      string `json:"from_path"`
	FileID        string `json:"file_id"`
	StorageFileID string `json:"storage_file_id,omitempty"`
	PickCode      string `json:"pick_code,omitempty"`
	ParentDirID   string `json:"parent_dir_id,omitempty"`
	Size          int64  `json:"size,omitempty"`
	Mtime         int64  `json:"mtime,omitempty"`
	Fingerprint   string `json:"fingerprint,omitempty"`
	ToDir         string `json:"to_dir,omitempty"`    // target directory path for install; for recycle filled at Execute
	ToDirID       string `json:"to_dir_id,omitempty"` // target directory ID for install
	Note          string `json:"note,omitempty"`
}

// Plan is the result of Preview.
type Plan struct {
	StorageScope  string   `json:"storage_scope"`
	MediaItemID   int64    `json:"media_item_id"`
	TargetDir     string   `json:"target_dir"`
	TargetDirID   string   `json:"target_dir_id,omitempty"`
	LibraryRoot   string   `json:"library_root,omitempty"`
	LibraryRootID string   `json:"library_root_id,omitempty"`
	Decision      string   `json:"decision"` // replace | keep | reject
	Reasons       []string `json:"reasons"`
	Steps         []Step   `json:"steps"`
	Warnings      []string `json:"warnings"`
	Existing      Version  `json:"existing"`
	Incoming      Version  `json:"incoming"`

	Number        string `json:"number"` // canonical number
	Forced        bool   `json:"forced"` // Force changed a keep into replace
	ExistingScore Score  `json:"existing_score"`
	IncomingScore Score  `json:"incoming_score"`
	// RecycleRoot is the recycle base directory; Execute creates RecycleRoot/<timestamp>_<number>/ under it.
	RecycleRoot   string `json:"recycle_root"`
	RecycleRootID string `json:"recycle_root_id,omitempty"`
	// StrmOriginal is the existing original video the STRM file points to (when link_strm_original applied).
	StrmOriginal string `json:"strm_original,omitempty"`
	// IdentityConfidence is IdentityContentHash, IdentityRemoteLocked, IdentityMetadata or IdentityNone (replace plans only).
	IdentityConfidence string `json:"identity_confidence,omitempty"`
	// RequireContentIdentity makes Execute refuse (with zero moves) unless every moved file passes identity locking
	// (full-content SHA-256 on local backends; StorageFileID+Size+Mtime or hash on remote backends). Set it for unattended execution.
	RequireContentIdentity bool `json:"require_content_identity,omitempty"`
}

// ShouldAutoExecute reports whether the policy allows executing the plan without user confirmation
// (enabled + auto_replace + replace decision that was not forced). It does NOT consider identity confidence;
// unattended callers should use CanAutoExecute.
func (s *Service) ShouldAutoExecute(plan *Plan) bool {
	return plan != nil && s.cfg.Enabled && s.cfg.AutoReplace && plan.Decision == DecisionReplace && !plan.Forced
}

// HasContentIdentity reports whether every file the plan moves is identified by a full-content SHA-256 hash.
func (p *Plan) HasContentIdentity() bool {
	return p != nil && p.IdentityConfidence == IdentityContentHash
}

// CanAutoExecute is ShouldAutoExecute plus identity confidence:
// local OSPathResolver backends require full-content SHA-256; remote backends (115/CD2) support remote
// StorageFileID + Size + Mtime (+ optional digest) locking.
func (s *Service) CanAutoExecute(plan *Plan) (bool, string) {
	if !s.ShouldAutoExecute(plan) {
		return false, ""
	}
	if plan.HasContentIdentity() {
		return true, ""
	}
	if !isOSPathResolverClient(s.client) && plan.IdentityConfidence == IdentityRemoteLocked {
		return true, ""
	}
	if !isOSPathResolverClient(s.client) {
		return false, "远端文件缺少完整的 FileID/大小/修改时间锁定，无法确认文件身份，自动洗版改为人工确认"
	}
	return false, "存储后端无法计算文件内容哈希，无法确认文件身份，自动洗版改为人工确认"
}

// Preview evaluates identity, completeness, STRM safety and quality policy and returns a plan.
// Validation failures are reported as a reject decision, not as an error.
func (s *Service) Preview(ctx context.Context, req PreviewRequest) (*Plan, error) {
	if ctx != nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if s == nil {
		return nil, errors.New("replacement service is nil")
	}
	existing := normalizeVersion(req.Existing)
	incoming := normalizeVersion(req.Incoming)
	assetIDs := make(map[string]fileIdentity)
	assetErrs := make(map[string]error)
	var identityErr error
	if s.client != nil {
		identityErr = s.verifyTarget(ctx, req.MediaItemID, existing.Number, existing.Dir, s.storageScope)
		var dbAssets map[string]AssetIdentity
		if identityErr == nil && req.MediaItemID > 0 {
			dbAssets, identityErr = s.loadIndexedAssetMeta(ctx, req.MediaItemID)
		}
		if identityErr == nil {
			identityErr = s.populateVersionIdentities(ctx, &existing, assetIDs, assetErrs, dbAssets, true, req.MediaItemID)
		}
		if identityErr == nil {
			identityErr = s.verifyIndexedFiles(ctx, req.MediaItemID, existing)
		}
		if identityErr == nil {
			identityErr = s.populateVersionIdentities(ctx, &incoming, assetIDs, nil, nil, false, 0)
		}
	}
	libRootID := strings.TrimSpace(firstNonEmpty(req.LibraryRootID, existing.LibraryRootID))
	if libRootID == "" && !isPathBasedClient(s.client) && isAllDigits(cleanPath(req.LibraryRoot)) {
		libRootID = cleanPath(req.LibraryRoot)
	}
	plan := &Plan{
		StorageScope:  s.storageScope,
		MediaItemID:   req.MediaItemID,
		TargetDir:     existing.Dir,
		TargetDirID:   existing.DirID,
		LibraryRoot:   cleanPath(req.LibraryRoot),
		LibraryRootID: libRootID,
		Existing:      existing,
		Incoming:      incoming,
		Reasons:       []string{},
		Steps:         []Step{},
		Warnings:      []string{},
		Number:        metadata.CanonicalNumber(firstNonEmpty(existing.Number, incoming.Number)),
		ExistingScore: s.score(existing),
		IncomingScore: s.score(incoming),
	}
	reject := func(reason string) (*Plan, error) {
		plan.Decision = DecisionReject
		plan.Reasons = append(plan.Reasons, reason)
		plan.Steps = []Step{}
		return plan, nil
	}

	if reason := checkIdentity(existing, incoming); reason != "" {
		return reject(reason)
	}
	if identityErr != nil {
		return reject(identityErr.Error())
	}
	if reason := checkParts(existing, incoming); reason != "" {
		return reject(reason)
	}
	if s.cfg.LinkStrmOriginal && existing.StrmPath != "" {
		orig, reason := checkStrm(existing, req.StrmOriginals)
		if reason != "" {
			return reject(reason)
		}
		plan.StrmOriginal = orig
		plan.Warnings = append(plan.Warnings, fmt.Sprintf("STRM %s 指向的原始文件将被替换，请在替换后重新生成 STRM", existing.StrmPath))
	}

	decision, reasons := s.compare(plan.ExistingScore, plan.IncomingScore)
	plan.Reasons = append(plan.Reasons, reasons...)
	if decision == DecisionReplace && s.isWhitelisted(existing.Number, incoming.Number) {
		decision = DecisionKeep
		plan.Reasons = append(plan.Reasons, fmt.Sprintf("番号 %s 在白名单中，不自动替换", plan.Number))
	}
	if decision == DecisionKeep && req.Force {
		decision = DecisionReplace
		plan.Forced = true
		plan.Warnings = append(plan.Warnings, "已强制替换：忽略质量/字幕/体积/白名单比较结果")
	}
	if decision == DecisionReplace && plan.IncomingScore.Rank < plan.ExistingScore.Rank {
		plan.Warnings = append(plan.Warnings, "新版本画质低于现有版本")
	}
	if decision == DecisionReplace && plan.ExistingScore.HasSubtitle && !plan.IncomingScore.HasSubtitle {
		plan.Warnings = append(plan.Warnings, "现有版本带字幕，新版本无字幕，替换后将失去字幕")
	}
	plan.Decision = decision
	if decision != DecisionReplace {
		return plan, nil
	}

	plan.RecycleRoot, plan.RecycleRootID = s.resolveRecycleRoot(existing, req.LibraryRoot, plan.LibraryRootID)
	plan.Steps = buildSteps(existing, incoming, assetIDs)
	plan.Steps = s.protectSharedAssets(ctx, plan.Steps, existing, incoming, plan.Number, req.MediaItemID)
	for _, st := range plan.Steps {
		if st.Action == ActionRecycle && st.Kind == KindAsset {
			if aErr := assetErrs[pathKey(st.FromPath)]; aErr != nil {
				return reject(aErr.Error())
			}
		}
	}
	plan.IdentityConfidence = planIdentityConfidence(s.client, plan.Steps)
	return plan, nil
}

// List returns replacement records (status "", "all", "replaced", "restored", ...).
func (s *Service) List(ctx context.Context, status string, mediaItemID int64, limit int) ([]db.ReplacementRecord, error) {
	if s == nil || s.store == nil {
		return nil, errors.New("replacement store is not configured")
	}
	return s.store.ListReplacementRecords(ctx, status, mediaItemID, limit)
}

// --- normalization & scoring ---

func cleanPath(p string) string {
	s := strings.TrimSpace(strings.ReplaceAll(p, `\`, "/"))
	if s == "" {
		return ""
	}
	c := path.Clean(s)
	if c == "." {
		return ""
	}
	return c
}

func pathKey(p string) string { return strings.ToLower(cleanPath(p)) }

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func normalizeVersion(v Version) Version {
	out := v
	out.Number = strings.TrimSpace(v.Number)
	out.ProductID = strings.TrimSpace(v.ProductID)
	out.DirID = strings.TrimSpace(v.DirID)
	out.LibraryRootID = strings.TrimSpace(v.LibraryRootID)
	out.StrmPath = cleanPath(v.StrmPath)
	out.Files = make([]VideoFile, 0, len(v.Files))
	for _, f := range v.Files {
		f.Path = cleanPath(f.Path)
		if f.Path == "" {
			continue
		}
		f.FileID = strings.TrimSpace(firstNonEmpty(f.FileID, f.StorageFileID))
		if f.FileID == "" {
			f.FileID = f.Path
		}
		f.StorageFileID = strings.TrimSpace(firstNonEmpty(f.StorageFileID, f.FileID))
		f.ParentDirID = strings.TrimSpace(f.ParentDirID)
		f.TargetName = strings.TrimSpace(f.TargetName)
		// Only full-content hashes (or verified remote digests) identify file content; dedup keys like "jav:..." are cleared.
		f.Fingerprint = strings.TrimSpace(f.Fingerprint)
		if !storage.IsContentHash(f.Fingerprint) && !isRemoteDigest(f.Fingerprint) {
			f.Fingerprint = ""
		}
		parsed := jav.ParseName(path.Base(f.Path))
		f.Quality = normalizeQuality(f.Quality)
		if f.Quality == "" {
			f.Quality = normalizeQuality(parsed.ResolutionTag)
		}
		if parsed.HasChineseSub {
			f.HasSubtitle = true
		}
		if f.Part <= 0 && parsed.IsJAV && parsed.Part > 0 {
			f.Part = parsed.Part
		}
		if f.Part < 0 {
			f.Part = 0
		}
		out.Files = append(out.Files, f)
	}
	out.Assets = make([]string, 0, len(v.Assets))
	seen := map[string]bool{}
	for _, a := range v.Assets {
		a = cleanPath(a)
		if a == "" || seen[pathKey(a)] {
			continue
		}
		seen[pathKey(a)] = true
		out.Assets = append(out.Assets, a)
	}
	out.AssetIDs = make(map[string]string, len(v.AssetIDs))
	for k, id := range v.AssetIDs {
		if strings.TrimSpace(id) != "" {
			out.AssetIDs[pathKey(k)] = strings.TrimSpace(id)
		}
	}
	out.AssetParentDirIDs = make(map[string]string, len(v.AssetParentDirIDs))
	for k, pid := range v.AssetParentDirIDs {
		if strings.TrimSpace(pid) != "" {
			out.AssetParentDirIDs[pathKey(k)] = strings.TrimSpace(pid)
		}
	}
	out.AssetTargetNames = make(map[string]string, len(v.AssetTargetNames))
	for k, tn := range v.AssetTargetNames {
		if strings.TrimSpace(tn) != "" {
			out.AssetTargetNames[pathKey(k)] = strings.TrimSpace(tn)
		}
	}
	if len(v.AssetMeta) > 0 {
		out.AssetMeta = make(map[string]AssetIdentity, len(v.AssetMeta))
		for k, meta := range v.AssetMeta {
			key := pathKey(k)
			if key == "" {
				continue
			}
			meta.ID = strings.TrimSpace(meta.ID)
			meta.Fingerprint = strings.TrimSpace(meta.Fingerprint)
			if !storage.IsContentHash(meta.Fingerprint) && !isRemoteDigest(meta.Fingerprint) {
				meta.Fingerprint = ""
			}
			out.AssetMeta[key] = meta
			if meta.ID != "" && out.AssetIDs[key] == "" {
				out.AssetIDs[key] = meta.ID
			}
		}
	}
	out.Dir = cleanPath(v.Dir)
	if out.Dir == "" && len(out.Files) > 0 {
		if d := path.Dir(out.Files[0].Path); d != "." {
			out.Dir = d
		}
	}
	if out.Dir == "" && out.DirID != "" {
		out.Dir = out.DirID
	}
	if out.DirID == "" && isAllDigits(out.Dir) {
		out.DirID = out.Dir
	}
	return out
}

func (v Version) assetID(p string) string {
	if id := v.AssetIDs[pathKey(p)]; id != "" {
		return id
	}
	return p
}

func (v Version) assetParentDirID(p string) string {
	if pid := v.AssetParentDirIDs[pathKey(p)]; pid != "" {
		return pid
	}
	return ""
}

func (v Version) assetTargetName(p string) string {
	return v.AssetTargetNames[pathKey(p)]
}

func (v Version) assetMeta(p string) (AssetIdentity, bool) {
	if len(v.AssetMeta) == 0 {
		return AssetIdentity{}, false
	}
	m, ok := v.AssetMeta[pathKey(p)]
	return m, ok
}

// normalizeQuality maps free-form resolution labels to the canonical upper-case tags used by QualityOrder.
func normalizeQuality(q string) string {
	s := strings.ToUpper(strings.TrimSpace(q))
	switch s {
	case "", "UNKNOWN", "UNK", "N/A":
		return ""
	case "8K", "4320P", "4320I":
		return "8K"
	case "4K", "2160P", "2160I", "UHD":
		return "4K"
	case "2K", "1440P", "1440I", "QHD":
		return "2K"
	case "1080P", "1080I", "FHD", "1080":
		return "1080P"
	case "720P", "720I", "HD", "720":
		return "720P"
	case "SD", "480P", "480I", "576P", "540P", "360P", "480":
		return "SD"
	}
	return s
}

func (s *Service) qualityRank(q string) int {
	order := s.cfg.QualityOrder
	if len(order) == 0 {
		order = defaultQualityOrder
	}
	q = normalizeQuality(q)
	if q == "" {
		return 0
	}
	for i, o := range order {
		if normalizeQuality(o) == q {
			return len(order) - i
		}
	}
	return 0
}

var subtitleExts = []string{".srt", ".ass", ".ssa", ".vtt", ".sub", ".idx", ".sup", ".smi"}

func isSubtitleAsset(p string) bool {
	return slices.Contains(subtitleExts, strings.ToLower(path.Ext(p)))
}

// score takes the best file per part; the version quality is the worst of those (a version is only as good as
// its weakest part).
func (s *Service) score(v Version) Score {
	best := map[int]VideoFile{}
	for _, f := range v.Files {
		cur, ok := best[f.Part]
		if !ok || s.betterFile(f, cur) {
			best[f.Part] = f
		}
	}
	sc := Score{Parts: []int{}}
	first := true
	for part, f := range best {
		sc.Parts = append(sc.Parts, part)
		sc.Size += f.Size
		r := s.qualityRank(f.Quality)
		if first || r < sc.Rank {
			sc.Rank, sc.Quality = r, f.Quality
			first = false
		}
		if f.HasSubtitle {
			sc.HasSubtitle = true
		}
	}
	slices.Sort(sc.Parts)
	for _, a := range v.Assets {
		if isSubtitleAsset(a) {
			sc.HasSubtitle = true
		}
	}
	if sc.Rank == 0 {
		sc.Quality = ""
	}
	return sc
}

func (s *Service) betterFile(a, b VideoFile) bool {
	ra, rb := s.qualityRank(a.Quality), s.qualityRank(b.Quality)
	if ra != rb {
		return ra > rb
	}
	if a.HasSubtitle != b.HasSubtitle {
		return a.HasSubtitle
	}
	return a.Size > b.Size
}

// --- validation ---

func sameProductID(a, b string) bool {
	return metadata.CanonicalAlnum(a) == metadata.CanonicalAlnum(b)
}

func checkIdentity(existing, incoming Version) string {
	hasExNum := existing.Number != ""
	hasInNum := incoming.Number != ""
	hasExPID := existing.ProductID != ""
	hasInPID := incoming.ProductID != ""

	if hasExNum && hasInNum {
		if !metadata.SameNumber(existing.Number, incoming.Number) &&
			metadata.CanonicalNumber(existing.Number) != metadata.CanonicalNumber(incoming.Number) {
			return fmt.Sprintf("作品身份不一致：现有 %s，新版本 %s", existing.Number, incoming.Number)
		}
	}
	if hasExPID && hasInPID && !sameProductID(existing.ProductID, incoming.ProductID) {
		return fmt.Sprintf("产品 ID 不一致：现有 %s，新版本 %s", existing.ProductID, incoming.ProductID)
	}
	switch {
	case hasExNum && hasInNum:
		// already verified above
	case hasExPID && hasInPID:
		// already verified above
	case hasExNum && hasInPID && !hasInNum:
		if !sameProductID(metadata.ProductID(existing.Number), incoming.ProductID) {
			return fmt.Sprintf("作品身份不一致：现有 %s，新版本产品 ID %s", existing.Number, incoming.ProductID)
		}
	case hasInNum && hasExPID && !hasExNum:
		if !sameProductID(existing.ProductID, metadata.ProductID(incoming.Number)) {
			return fmt.Sprintf("作品身份不一致：现有产品 ID %s，新版本 %s", existing.ProductID, incoming.Number)
		}
	default:
		return "番号或产品 ID 缺失，无法确认是同一作品"
	}
	if len(existing.Files) == 0 {
		return "现有版本没有视频文件"
	}
	if len(incoming.Files) == 0 {
		return "新版本没有视频文件"
	}
	existingKeys := map[string]bool{}
	for _, f := range existing.Files {
		existingKeys[pathKey(f.Path)] = true
	}
	for _, f := range incoming.Files {
		if existingKeys[pathKey(f.Path)] {
			return "新版本文件与现有版本是同一文件: " + f.Path
		}
		if incoming.Number != "" {
			parsed := jav.ParseName(path.Base(f.Path))
			if parsed.IsJAV && parsed.Number != "" && !metadata.SameNumber(parsed.Number, incoming.Number) {
				return fmt.Sprintf("新版本文件 %s 识别为 %s，与番号 %s 不符", path.Base(f.Path), parsed.Number, incoming.Number)
			}
		}
	}
	return ""
}

func distinctParts(files []VideoFile) []int {
	var parts []int
	for _, f := range files {
		if !slices.Contains(parts, f.Part) {
			parts = append(parts, f.Part)
		}
	}
	slices.Sort(parts)
	return parts
}

func checkParts(existing, incoming Version) string {
	inParts := distinctParts(incoming.Files)
	exParts := distinctParts(existing.Files)
	if len(inParts) == 1 && inParts[0] == 0 {
		return "" // a single full file replaces any existing layout
	}
	if slices.Contains(inParts, 0) {
		return "新版本同时包含完整文件与分段文件，无法确定替换关系"
	}
	if len(inParts) == 1 && inParts[0] > 0 {
		return fmt.Sprintf("新版本仅包含单个分段 CD%d，无法确认分段完整性（现有分段 %v）", inParts[0], exParts)
	}
	for i, p := range inParts {
		if p != i+1 {
			return fmt.Sprintf("新版本分段不连续（现有分段 %v，新版本分段 %v）", exParts, inParts)
		}
	}
	for _, p := range exParts {
		if p != 0 && !slices.Contains(inParts, p) {
			return fmt.Sprintf("新版本分段不完整：缺少 CD%d（现有分段 %v，新版本分段 %v）", p, exParts, inParts)
		}
	}
	return ""
}

func checkStrm(existing Version, originals map[string]string) (string, string) {
	var target string
	for k, v := range originals {
		if pathKey(k) == pathKey(existing.StrmPath) {
			if target != "" && pathKey(target) != pathKey(v) {
				return "", fmt.Sprintf("STRM %s 存在多个原始文件映射，拒绝替换", existing.StrmPath)
			}
			target = cleanPath(v)
		}
	}
	if target == "" {
		return "", fmt.Sprintf("STRM %s 缺少原始文件映射，拒绝替换", existing.StrmPath)
	}
	var matches []string
	for _, f := range existing.Files {
		if pathKey(f.Path) == pathKey(target) {
			matches = append(matches, f.Path)
		}
	}
	if len(matches) == 0 && !strings.Contains(target, "/") {
		for _, f := range existing.Files {
			if strings.EqualFold(path.Base(f.Path), target) {
				matches = append(matches, f.Path)
			}
		}
	}
	switch len(matches) {
	case 0:
		return "", fmt.Sprintf("STRM %s 指向的原始文件 %s 不属于现有版本，拒绝替换", existing.StrmPath, target)
	case 1:
		return matches[0], ""
	default:
		return "", fmt.Sprintf("STRM %s 的原始文件映射不唯一（匹配 %d 个文件），拒绝替换", existing.StrmPath, len(matches))
	}
}

func (s *Service) isWhitelisted(numbers ...string) bool {
	for _, w := range s.cfg.WhitelistNumbers {
		for _, n := range numbers {
			if n != "" && strings.TrimSpace(w) != "" && metadata.SameNumber(n, w) {
				return true
			}
		}
	}
	return false
}

// compare applies prefer_subtitle, quality_order and min_size_gain_pct.
func (s *Service) compare(ex, in Score) (string, []string) {
	if s.cfg.PreferSubtitle && in.HasSubtitle != ex.HasSubtitle {
		if in.HasSubtitle && in.Rank >= ex.Rank {
			return DecisionReplace, []string{fmt.Sprintf("新版本带字幕且画质不低于现有版本（%s >= %s）", qLabel(in), qLabel(ex))}
		}
		if ex.HasSubtitle && ex.Rank >= in.Rank {
			return DecisionKeep, []string{fmt.Sprintf("现有版本带字幕且画质不低于新版本（%s >= %s）", qLabel(ex), qLabel(in))}
		}
	}
	if in.Rank > ex.Rank {
		return DecisionReplace, []string{fmt.Sprintf("新版本画质更高（%s > %s）", qLabel(in), qLabel(ex))}
	}
	if in.Rank < ex.Rank {
		return DecisionKeep, []string{fmt.Sprintf("新版本画质较低（%s < %s）", qLabel(in), qLabel(ex))}
	}
	pct := s.cfg.MinSizeGainPct
	if pct < 0 {
		pct = 0
	}
	if ex.Size > 0 && in.Size > ex.Size && (in.Size-ex.Size)*100 >= int64(pct)*ex.Size {
		return DecisionReplace, []string{fmt.Sprintf("同画质（%s），新版本体积增加 %.1f%%（阈值 %d%%）", qLabel(in), gainPct(ex.Size, in.Size), pct)}
	}
	return DecisionKeep, []string{fmt.Sprintf("同画质（%s），体积增益 %.1f%% 未达阈值 %d%%", qLabel(in), gainPct(ex.Size, in.Size), pct)}
}

func qLabel(sc Score) string {
	if sc.Quality == "" {
		return "未知"
	}
	return sc.Quality
}

func gainPct(oldSize, newSize int64) float64 {
	if oldSize <= 0 {
		return 0
	}
	return float64(newSize-oldSize) * 100 / float64(oldSize)
}

// --- planning ---

func isAbsStoragePath(p string) bool {
	if strings.HasPrefix(p, "/") {
		return true
	}
	return len(p) >= 2 && ((p[0] >= 'A' && p[0] <= 'Z') || (p[0] >= 'a' && p[0] <= 'z')) && p[1] == ':'
}

func (s *Service) recycleRoot(existing Version, libraryRoot string) string {
	root, _ := s.resolveRecycleRoot(existing, libraryRoot, existing.LibraryRootID)
	return root
}

func (s *Service) resolveRecycleRoot(existing Version, libraryRoot, libraryRootID string) (string, string) {
	dir := cleanPath(s.cfg.RecycleDir)
	if dir == "" {
		dir = ".kurakeep_recycle"
	}
	if isAbsStoragePath(dir) {
		return dir, ""
	}
	if !isPathBasedClient(s.client) && isAllDigits(dir) {
		return dir, dir
	}
	base := cleanPath(libraryRoot)
	rootID := strings.TrimSpace(firstNonEmpty(libraryRootID, existing.LibraryRootID))
	if base == "" {
		exDir := cleanPath(existing.Dir)
		if !isPathBasedClient(s.client) && (isAllDigits(exDir) || (!strings.Contains(exDir, "/") && existing.DirID != "")) {
			base = firstNonEmpty(exDir, existing.DirID)
			if rootID == "" && isAllDigits(existing.DirID) {
				rootID = existing.DirID
			}
		} else {
			base = path.Dir(firstNonEmpty(exDir, "/"))
		}
	}
	if isAllDigits(base) && !isPathBasedClient(s.client) {
		return strings.TrimRight(base, "/") + "/" + strings.TrimLeft(dir, "/"), ""
	}
	if !isAbsStoragePath(base) {
		base = "/" + base
	}
	return path.Join(base, dir), ""
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func relChildPath(base, target string) (string, bool) {
	b := strings.TrimRight(cleanPath(base), "/")
	t := strings.TrimRight(cleanPath(target), "/")
	if b == "" || t == "" || strings.EqualFold(b, t) {
		return "", false
	}
	if strings.HasPrefix(strings.ToLower(t), strings.ToLower(b)+"/") {
		return strings.Trim(t[len(b)+1:], "/"), true
	}
	return "", false
}

type fileIdentity struct {
	ID          string
	PickCode    string
	Size        int64
	Mtime       int64
	Fingerprint string
}

func (s *Service) lookupLiveEntry(ctx context.Context, dirCache map[string][]storage.Entry, filePath, fileID, parentDirID, versionDir, versionDirID string) (storage.Entry, bool) {
	if s == nil || s.client == nil {
		return storage.Entry{}, false
	}
	baseName := path.Base(filePath)
	isPathBackend := isPathBasedClient(s.client)
	matchFrom := func(entries []storage.Entry) (storage.Entry, bool) {
		if len(entries) == 0 {
			return storage.Entry{}, false
		}
		if !isPathBackend && fileID != "" && fileID != filePath {
			if ent, found := findEntryStrict(entries, fileID, ""); found {
				return ent, true
			}
			return findEntryStrict(entries, "", baseName)
		}
		if ent, found := findEntryStrict(entries, fileID, ""); found {
			return ent, true
		}
		if ent, found := findEntryStrict(entries, filePath, ""); found {
			return ent, true
		}
		return findEntryStrict(entries, "", baseName)
	}
	listByID := func(dirID string) ([]storage.Entry, bool) {
		if strings.TrimSpace(dirID) == "" {
			return nil, false
		}
		cacheKey := "id:" + dirID
		if cached, ok := dirCache[cacheKey]; ok {
			return cached, len(cached) > 0
		}
		listed, err := s.client.ListDir(ctx, dirID)
		if err != nil {
			dirCache[cacheKey] = nil
			return nil, false
		}
		dirCache[cacheKey] = listed
		return listed, len(listed) > 0
	}

	if parentDirID != "" {
		if entries, ok := listByID(parentDirID); ok {
			if ent, found := matchFrom(entries); found {
				return ent, true
			}
		}
	}

	parentDir := cleanPath(path.Dir(filePath))
	if parentDir == "." || parentDir == "" {
		parentDir = cleanPath(versionDir)
	}
	if !isPathBackend && versionDirID != "" {
		if rel, ok := relChildPath(versionDir, parentDir); ok {
			if childID, rerr := resolveRelativeChildDirID(ctx, s.client, versionDirID, rel); rerr == nil && childID != "" {
				if entries, ok := listByID(childID); ok {
					if ent, found := matchFrom(entries); found {
						return ent, true
					}
				}
			}
		} else if parentDir == "" || cleanPath(parentDir) == cleanPath(versionDir) {
			if entries, ok := listByID(versionDirID); ok {
				if ent, found := matchFrom(entries); found {
					return ent, true
				}
			}
		}
	}
	if parentDir != "" {
		entries, ok := dirCache[parentDir]
		if !ok {
			dirID, err := s.client.ResolveDir(ctx, parentDir)
			if err != nil && versionDirID != "" && (cleanPath(parentDir) == cleanPath(versionDir) || parentDir == ".") {
				dirID, err = versionDirID, nil
			}
			if err != nil {
				dirCache[parentDir] = nil
			} else {
				listed, lerr := s.client.ListDir(ctx, dirID)
				if lerr != nil {
					dirCache[parentDir] = nil
				} else {
					entries = listed
					dirCache[parentDir] = entries
				}
			}
		}
		if ent, found := matchFrom(entries); found {
			return ent, true
		}
	}
	if !isPathBackend && fileID != "" {
		if sc, ok := s.client.(remoteStatClient); ok {
			if ent, _, _, err := sc.StatObject(ctx, fileID); err == nil && !ent.IsDir && ent.ID != "" {
				return ent, true
			}
		}
	}
	return storage.Entry{}, false
}

func resolveRelativeChildDirID(ctx context.Context, client storage.Client, baseDirID, rel string) (string, error) {
	cur := strings.TrimSpace(baseDirID)
	if cur == "" {
		return "", errors.New("base dir id is empty")
	}
	for _, seg := range strings.Split(strings.Trim(rel, "/"), "/") {
		seg = strings.TrimSpace(seg)
		if seg == "" || seg == "." {
			continue
		}
		entries, err := client.ListDir(ctx, cur)
		if err != nil {
			return "", err
		}
		next := ""
		for _, e := range entries {
			if e.IsDir && strings.EqualFold(e.Name, seg) {
				next = e.ID
				break
			}
		}
		if next == "" {
			return "", fmt.Errorf("dir segment %s not found under %s", seg, cur)
		}
		cur = next
	}
	return cur, nil
}

func mergeAssetIdentity(dst *AssetIdentity, src AssetIdentity) error {
	if src.ID != "" {
		if dst.ID == "" {
			dst.ID = src.ID
		} else if dst.ID != src.ID {
			return fmt.Errorf("附件存储 ID 与索引不一致: %s vs %s", dst.ID, src.ID)
		}
	}
	if src.Size > 0 {
		if dst.Size == 0 {
			dst.Size = src.Size
		} else if dst.Size != src.Size {
			return fmt.Errorf("附件大小与索引不一致: %d vs %d", dst.Size, src.Size)
		}
	}
	if src.Mtime != 0 {
		if dst.Mtime == 0 {
			dst.Mtime = src.Mtime
		} else if dst.Mtime != src.Mtime {
			return fmt.Errorf("附件修改时间与索引不一致: %d vs %d", dst.Mtime, src.Mtime)
		}
	}
	if storage.IsContentHash(src.Fingerprint) {
		if dst.Fingerprint == "" {
			dst.Fingerprint = src.Fingerprint
		} else if dst.Fingerprint != src.Fingerprint {
			return fmt.Errorf("附件内容指纹与索引不一致")
		}
	}
	return nil
}

func (s *Service) populateVersionIdentities(ctx context.Context, v *Version, assetOut map[string]fileIdentity, assetErrs map[string]error, dbAssets map[string]AssetIdentity, existing bool, mediaItemID int64) error {
	dirCache := make(map[string][]storage.Entry)
	for i := range v.Files {
		f := &v.Files[i]
		ent, ok := s.lookupLiveEntry(ctx, dirCache, f.Path, f.FileID, f.ParentDirID, v.Dir, v.DirID)
		if !ok {
			return fmt.Errorf("无法核对洗版文件 %s，文件不存在或 ID 已变更", f.Path)
		}
		// An indexed target is evidence, never replace its expected hash with a fresh one.
		// Stand-alone incoming size estimates are used for scoring only until listed.
		expectedSize := f.Size
		if !existing && f.Mtime == 0 && f.Fingerprint == "" {
			expectedSize = 0
		}
		fp, err := s.verifyLiveEntryIdentity(ctx, ent, expectedSize, f.Mtime, f.Fingerprint, f.Path)
		if err != nil {
			return err
		}
		f.FileID, f.StorageFileID, f.Size, f.Mtime, f.Fingerprint = ent.ID, ent.ID, ent.Size, ent.Mtime, fp
		if f.ParentDirID == "" && !isPathBasedClient(s.client) && ent.ID != "" {
			if sc, ok := s.client.(remoteStatClient); ok {
				if _, pid, _, serr := sc.StatObject(ctx, ent.ID); serr == nil && pid != "" {
					f.ParentDirID = pid
				}
			}
		}
	}
	for _, a := range v.Assets {
		key := pathKey(a)
		ent, ok := s.lookupLiveEntry(ctx, dirCache, a, v.assetID(a), v.assetParentDirID(a), v.Dir, v.DirID)
		if !ok {
			if existing && assetErrs != nil {
				assetErrs[key] = fmt.Errorf("无法核对洗版附件 %s，文件不存在或 ID 已变更", a)
			}
			continue
		}
		if ent.ID != "" && v.AssetIDs[key] == "" {
			v.AssetIDs[key] = ent.ID
		}
		if !existing {
			assetOut[key] = fileIdentity{
				ID:          ent.ID,
				Size:        ent.Size,
				Mtime:       ent.Mtime,
				Fingerprint: contentHashOrEmpty(ctx, s.client, ent.ID),
			}
			continue
		}
		meta, hasMeta := v.assetMeta(a)
		if dbMeta, hasDB := dbAssets[key]; hasDB {
			if err := mergeAssetIdentity(&meta, dbMeta); err != nil {
				if assetErrs != nil {
					assetErrs[key] = fmt.Errorf("%s (%s)", err.Error(), a)
				}
				continue
			}
			hasMeta = true
		}
		liveFP, err := s.verifyLiveEntryIdentity(ctx, ent, meta.Size, meta.Mtime, meta.Fingerprint, a)
		if err != nil {
			if assetErrs != nil {
				assetErrs[key] = err
			}
			continue
		}
		// For existing indexed assets without a pre-stored sha256 hash, never synthesize a strong
		// content fingerprint from whatever file happens to sit on disk; auto-replace requires
		// a pre-stored DB hash while manual execution still captures the verified hash at move time.
		outFP := liveFP
		if !storage.IsContentHash(meta.Fingerprint) && (mediaItemID > 0 || hasMeta) {
			outFP = ""
		}
		assetOut[key] = fileIdentity{
			ID:          ent.ID,
			Size:        ent.Size,
			Mtime:       ent.Mtime,
			Fingerprint: outFP,
		}
	}
	return nil
}

func isPathBasedClient(c storage.Client) bool {
	if c == nil {
		return false
	}
	b := c.BackendName()
	return strings.EqualFold(b, config.BackendLocal) || strings.EqualFold(b, config.BackendCD2)
}

// compatibleAssetSlot reports whether an existing metadata/artwork/trailer asset is natively compatible
// across video quality upgrades and returns its logical slot for replacement matching.
// Subtitles and non-standard sidecars return ("", false) so replaced-version subtitles are still recycled.
func compatibleAssetSlot(assetPath string) (string, bool) {
	cleaned := cleanPath(assetPath)
	base := path.Base(cleaned)
	if base == "" || base == "." || base == "/" {
		return "", false
	}
	if isSubtitleAsset(base) {
		return "", false
	}
	lower := strings.ToLower(base)
	ext := strings.ToLower(path.Ext(base))
	if lower == "movie.nfo" {
		return "nfo", true
	}
	if strings.EqualFold(path.Base(path.Dir(cleaned)), "extrafanart") {
		return "extrafanart:" + lower, true
	}
	switch lower {
	case "poster.jpg", "poster.jpeg", "poster.png", "poster.webp":
		return "poster", true
	case "thumb.jpg", "thumb.jpeg", "thumb.png", "thumb.webp":
		return "thumb", true
	case "fanart.jpg", "fanart.jpeg", "fanart.png", "fanart.webp":
		return "fanart", true
	}
	stem := strings.TrimSuffix(lower, ext)
	if stem == "trailer" || strings.HasSuffix(stem, "-trailer") || strings.HasSuffix(stem, "_trailer") {
		return "trailer", true
	}
	return "", false
}

func buildSteps(existing, incoming Version, assetIDs map[string]fileIdentity) []Step {
	steps := make([]Step, 0, len(existing.Files)+len(existing.Assets)+len(incoming.Files)+len(incoming.Assets))
	incomingAssets := map[string]bool{}
	incomingCompatSlots := map[string]bool{}
	existingAssets := map[string]bool{}
	for _, a := range existing.Assets {
		existingAssets[pathKey(a)] = true
	}
	for _, a := range incoming.Assets {
		incomingAssets[pathKey(a)] = true
		if !existingAssets[pathKey(a)] {
			if slot, ok := compatibleAssetSlot(a); ok {
				incomingCompatSlots[slot] = true
			}
		}
	}
	for _, f := range existing.Files {
		parentID := firstNonEmpty(f.ParentDirID, existing.DirID)
		steps = append(steps, Step{
			Action:        ActionRecycle,
			Kind:          KindVideo,
			Name:          path.Base(f.Path),
			FromPath:      f.Path,
			FileID:        f.FileID,
			StorageFileID: firstNonEmpty(f.StorageFileID, f.FileID),
			PickCode:      f.PickCode,
			ParentDirID:   parentID,
			Size:          f.Size,
			Mtime:         f.Mtime,
			Fingerprint:   f.Fingerprint,
		})
	}
	for _, a := range existing.Assets {
		id := assetIDs[pathKey(a)]
		parentID := firstNonEmpty(existing.assetParentDirID(a), existing.DirID)
		fileID := existing.assetID(a)
		if incomingAssets[pathKey(a)] {
			steps = append(steps, Step{
				Action:        ActionKeep,
				Kind:          KindAsset,
				Name:          path.Base(a),
				FromPath:      a,
				FileID:        fileID,
				StorageFileID: fileID,
				ParentDirID:   parentID,
				Size:          id.Size,
				Mtime:         id.Mtime,
				Fingerprint:   id.Fingerprint,
				Note:          "新旧版本共用，保留",
			})
			continue
		}
		if slot, ok := compatibleAssetSlot(a); ok && !incomingCompatSlots[slot] {
			steps = append(steps, Step{
				Action:        ActionKeep,
				Kind:          KindAsset,
				Name:          path.Base(a),
				FromPath:      a,
				FileID:        fileID,
				StorageFileID: fileID,
				ParentDirID:   parentID,
				Size:          id.Size,
				Mtime:         id.Mtime,
				Fingerprint:   id.Fingerprint,
				Note:          "现有兼容元数据和艺术图保留",
			})
			continue
		}
		steps = append(steps, Step{
			Action:        ActionRecycle,
			Kind:          KindAsset,
			Name:          path.Base(a),
			FromPath:      a,
			FileID:        fileID,
			StorageFileID: fileID,
			ParentDirID:   parentID,
			Size:          id.Size,
			Mtime:         id.Mtime,
			Fingerprint:   id.Fingerprint,
		})
	}
	install := func(kind, p, fileID, pickCode, parentDirID, targetName string, size, mtime int64, fp string) {
		sameDir := pathKey(path.Dir(p)) == pathKey(existing.Dir)
		if !sameDir && parentDirID != "" && existing.DirID != "" && parentDirID == existing.DirID {
			sameDir = true
		}
		if sameDir && (targetName == "" || targetName == path.Base(p)) {
			steps = append(steps, Step{
				Action:        ActionKeep,
				Kind:          kind,
				Name:          path.Base(p),
				TargetName:    targetName,
				FromPath:      p,
				FileID:        fileID,
				StorageFileID: fileID,
				PickCode:      pickCode,
				ParentDirID:   parentDirID,
				Size:          size,
				Mtime:         mtime,
				Fingerprint:   fp,
				Note:          "已位于目标目录",
			})
			return
		}
		steps = append(steps, Step{
			Action:        ActionInstall,
			Kind:          kind,
			Name:          path.Base(p),
			TargetName:    targetName,
			FromPath:      p,
			FileID:        fileID,
			StorageFileID: fileID,
			PickCode:      pickCode,
			ParentDirID:   parentDirID,
			Size:          size,
			Mtime:         mtime,
			Fingerprint:   fp,
			ToDir:         existing.Dir,
			ToDirID:       existing.DirID,
		})
	}
	for _, f := range incoming.Files {
		install(KindVideo, f.Path, f.FileID, f.PickCode, firstNonEmpty(f.ParentDirID, incoming.DirID), f.TargetName, f.Size, f.Mtime, f.Fingerprint)
	}
	for _, a := range incoming.Assets {
		if existingAssets[pathKey(a)] {
			continue // shared, already listed as keep
		}
		id := assetIDs[pathKey(a)]
		install(KindAsset, a, incoming.assetID(a), "", firstNonEmpty(incoming.assetParentDirID(a), incoming.DirID), incoming.assetTargetName(a), id.Size, id.Mtime, id.Fingerprint)
	}
	return steps
}

// isNotFound reports a missing record.
func isNotFound(err error) bool { return errors.Is(err, sql.ErrNoRows) }
