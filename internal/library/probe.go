package library

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/Agonie0v0/kurakeep/internal/cleaner"
	"github.com/Agonie0v0/kurakeep/internal/cover"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/netguard"
	"github.com/Agonie0v0/kurakeep/internal/storage"
)

// ProbeResult holds ffprobe results together with the derived resolution tier and evidence-backed LTX tier.
type ProbeResult struct {
	ItemID         int64                 `json:"item_id"`
	Probed         bool                  `json:"probed"`
	Probe          *cover.MediaProbeInfo `json:"probe,omitempty"`
	QualityTier    string                `json:"quality_tier"`
	LTXQualityTier string                `json:"ltx_quality_tier"`
	Evidence       []string              `json:"evidence,omitempty"`
	Resolution     string                `json:"resolution,omitempty"`
	Codec          string                `json:"codec,omitempty"`
	Bitrate        int64                 `json:"bitrate,omitempty"`
	Duration       float64               `json:"duration,omitempty"`
	Error          string                `json:"error,omitempty"`
}

// ProbeItem probes the primary video stream for itemID via ffprobe / Prober, updates
// media_items + media_files quality metadata, and computes an evidence-backed LTX quality tier.
func (s *Service) ProbeItem(ctx context.Context, itemID int64) (*ProbeResult, error) {
	ic, err := s.itemCtx(ctx, itemID)
	if err != nil {
		return nil, err
	}
	defer ic.close()
	if s.opts.Prober == nil {
		return &ProbeResult{
			ItemID:         itemID,
			Probed:         false,
			QualityTier:    ic.item.QualityTier,
			LTXQualityTier: "unknown",
			Evidence:       []string{"prober unavailable"},
			Error:          "ffprobe/prober unavailable",
		}, nil
	}

	files, err := s.db.ListMediaFiles(ctx, itemID)
	if err != nil {
		return nil, err
	}
	var primary *db.MediaFile
	for i := range files {
		if files[i].Kind == "video" || files[i].Kind == "strm" {
			primary = &files[i]
			break
		}
	}
	fileID := ic.item.PrimaryFileID
	fileSize := ic.item.FileSize
	isStrm := false
	if primary != nil {
		if fileID == "" {
			fileID = primary.StorageFileID
		}
		isStrm = primary.Kind == "strm" || strings.EqualFold(filepath.Ext(strings.TrimSpace(primary.FileName)), ".strm")
		if primary.Size > 0 {
			fileSize = primary.Size
		}
	}
	if fileID == "" {
		return &ProbeResult{
			ItemID:         itemID,
			Probed:         false,
			QualityTier:    ic.item.QualityTier,
			LTXQualityTier: "unknown",
			Evidence:       []string{"missing primary video file_id"},
			Error:          "missing primary video file",
		}, nil
	}
	if !isStrm {
		isStrm = strings.EqualFold(filepath.Ext(strings.TrimSpace(fileID)), ".strm")
	}
	acc, ok := ic.client.(storage.FileAccessClient)
	if !ok || acc == nil {
		return nil, fmt.Errorf("%w: backend %s does not support file access", ErrUnsupported, ic.client.BackendName())
	}
	dlOpts := downloadOptsFromConfig(ic.cfg)
	src, err := acc.GetDownloadSource(ctx, fileID, dlOpts)
	if err != nil {
		return nil, err
	}
	if !isStrm && src != nil {
		isStrm = strings.EqualFold(filepath.Ext(strings.TrimSpace(src.LocalPath)), ".strm")
	}
	if isStrm {
		resolvedSrc, resolvedSize, _, strmErr := s.resolveStrmDownloadSource(ctx, ic, acc, fileID, src, dlOpts)
		if strmErr != nil {
			return nil, strmErr
		}
		src = resolvedSrc
		if resolvedSize > 0 {
			fileSize = resolvedSize
		} else if strings.TrimSpace(src.URL) != "" {
			fileSize = 0
		}
	} else if src != nil && strings.TrimSpace(src.LocalPath) == "" && strings.TrimSpace(src.URL) != "" {
		if err := netguard.ValidateNoCloudMetadataURLWithDNS(ctx, src.URL); err != nil {
			return nil, fmt.Errorf("%w: 探测源地址不安全: %v", ErrInvalidArgument, err)
		}
	}
	probe, err := s.opts.Prober.ProbeMediaInfo(ctx, src)
	if err != nil {
		return &ProbeResult{
			ItemID:         itemID,
			Probed:         false,
			QualityTier:    ic.item.QualityTier,
			LTXQualityTier: "unknown",
			Evidence:       []string{"ffprobe failed: " + err.Error()},
			Error:          err.Error(),
		}, nil
	}

	tier := QualityTierFromDimensions(probe.Width, probe.Height)
	ltxTier, evidence := EvaluateLTXQualityTier(probe, fileSize)

	res := &ProbeResult{
		ItemID:         itemID,
		Probed:         true,
		Probe:          probe,
		QualityTier:    tier,
		LTXQualityTier: ltxTier,
		Evidence:       evidence,
		Codec:          probe.Codec,
		Bitrate:        effectiveBitrate(probe, fileSize),
		Duration:       probe.Duration,
	}
	if probe.Width > 0 && probe.Height > 0 {
		res.Resolution = fmt.Sprintf("%dx%d", probe.Width, probe.Height)
	}

	if tier != "" {
		ic.item.QualityTier = tier
	}
	if probe.Duration > 0 && ic.item.Runtime == 0 {
		ic.item.Runtime = int(probe.Duration / 60.0)
	}
	_ = s.db.UpsertMediaItem(ctx, ic.item)

	if primary != nil {
		qi := cleaner.QualityInfo{
			Width:    probe.Width,
			Height:   probe.Height,
			Codec:    probe.Codec,
			Bitrate:  res.Bitrate,
			Duration: probe.Duration,
			Tier:     tier,
			Source:   "ffprobe",
		}
		primary.QualityJSON = cleaner.MarshalQualityJSON(qi)
		_ = s.db.UpsertMediaFile(ctx, primary)
	}
	return res, nil
}

// MaxBatchProbeItems limits the maximum number of items probed in a single BatchProbe call
// to prevent unbounded remote ffprobe storms against cloud backends like 115.
const MaxBatchProbeItems = 50

// BatchProbe runs ProbeItem across itemIDs.
func (s *Service) BatchProbe(ctx context.Context, itemIDs []int64) (*BatchResult, error) {
	if len(itemIDs) > MaxBatchProbeItems {
		return nil, fmt.Errorf("%w: 单次批量探测最多支持 %d 条，当前请求 %d 条，请分批执行", ErrInvalidArgument, MaxBatchProbeItems, len(itemIDs))
	}
	res := &BatchResult{
		Total:   len(itemIDs),
		Results: make([]BatchItemStatus, 0, len(itemIDs)),
	}
	for _, id := range itemIDs {
		if ctx.Err() != nil {
			return res, ctx.Err()
		}
		pr, err := s.ProbeItem(ctx, id)
		if err != nil {
			res.Failed++
			res.Results = append(res.Results, BatchItemStatus{ItemID: id, OK: false, Error: err.Error()})
			if isFatal(err) {
				return res, err
			}
			continue
		}
		if !pr.Probed {
			res.Failed++
			res.Results = append(res.Results, BatchItemStatus{ItemID: id, OK: false, Error: pr.Error})
			continue
		}
		res.Succeeded++
		res.Results = append(res.Results, BatchItemStatus{ItemID: id, OK: true})
	}
	return res, nil
}

// QualityTierFromDimensions derives a standard resolution tier from probed width and height.
func QualityTierFromDimensions(width, height int) string {
	short := height
	if width > 0 && height > 0 && width < height {
		short = width
	}
	switch {
	case short >= 4300 || width >= 7600:
		return "8K"
	case short >= 2100 || width >= 3800:
		return "4K"
	case short >= 1400 || width >= 2500:
		return "2K"
	case short >= 1050 || width >= 1900:
		return "1080p"
	case short >= 700 || width >= 1260:
		return "720p"
	case short > 0 || width > 0:
		return "SD"
	default:
		return ""
	}
}

func effectiveBitrate(p *cover.MediaProbeInfo, fileSize int64) int64 {
	if p == nil {
		return 0
	}
	if p.Bitrate > 0 {
		return p.Bitrate
	}
	if fileSize > 0 && p.Duration > 0 {
		return int64(float64(fileSize*8) / p.Duration)
	}
	return 0
}

// EvaluateLTXQualityTier computes an evidence-backed LTX quality tier from probed stream metrics.
// It returns "unknown" whenever dimensions, codec, duration, or bitrate evidence is insufficient.
func EvaluateLTXQualityTier(p *cover.MediaProbeInfo, fileSize int64) (string, []string) {
	if p == nil {
		return "unknown", []string{"missing probe result"}
	}
	var missing []string
	if p.Width <= 0 || p.Height <= 0 {
		missing = append(missing, "missing video dimensions")
	}
	codec := strings.ToLower(strings.TrimSpace(p.Codec))
	if codec == "" {
		missing = append(missing, "missing video codec")
	}
	bps := effectiveBitrate(p, fileSize)
	if bps <= 0 {
		missing = append(missing, "missing bitrate/duration evidence")
	}
	if p.Duration <= 0 {
		missing = append(missing, "missing duration")
	}
	if len(missing) > 0 {
		return "unknown", missing
	}

	tier := QualityTierFromDimensions(p.Width, p.Height)
	if tier == "" {
		return "unknown", []string{"unclassifiable dimensions"}
	}

	// Modern codecs (HEVC/AV1/VP9) deliver comparable fidelity at ~60% the bitrate of H.264/MPEG.
	effBps := float64(bps)
	switch codec {
	case "hevc", "h265", "av1", "vp9":
		effBps *= 1.5
	}
	effMbps := effBps / 1_000_000.0

	evidence := []string{
		fmt.Sprintf("resolution=%dx%d", p.Width, p.Height),
		fmt.Sprintf("codec=%s", codec),
		fmt.Sprintf("bitrate_kbps=%d", bps/1000),
		fmt.Sprintf("duration_sec=%.1f", p.Duration),
	}

	switch tier {
	case "8K":
		if effMbps >= 25 {
			return "8K", evidence
		}
		evidence = append(evidence, "low bitrate for 8K; downgraded to 4K")
		return "4K", evidence
	case "4K":
		if effMbps >= 10 {
			return "4K", evidence
		}
		if effMbps >= 4 {
			evidence = append(evidence, "bitrate below 4K floor; downgraded to 1080p")
			return "1080p", evidence
		}
		evidence = append(evidence, "severely low bitrate for 4K")
		return "SD", evidence
	case "2K":
		if effMbps >= 6 {
			return "2K", evidence
		}
		evidence = append(evidence, "bitrate below 2K floor; downgraded to 1080p")
		return "1080p", evidence
	case "1080p":
		if effMbps >= 3 {
			return "1080p", evidence
		}
		evidence = append(evidence, "bitrate below 1080p floor; downgraded to 720p")
		return "720p", evidence
	case "720p":
		if effMbps >= 1.2 {
			return "720p", evidence
		}
		evidence = append(evidence, "bitrate below 720p floor; downgraded to SD")
		return "SD", evidence
	default:
		return "SD", evidence
	}
}
