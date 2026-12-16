package library

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/jpeg"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"

	_ "image/png"

	"github.com/Agonie0v0/kurakeep/internal/artwork"
	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/cover"
	"github.com/Agonie0v0/kurakeep/internal/storage"
	_ "golang.org/x/image/bmp"
	_ "golang.org/x/image/webp"
)

// ArtworkActionResult reports the files updated and cached by an artwork mutation.
type ArtworkActionResult struct {
	ItemID    int64    `json:"item_id"`
	Delivered []string `json:"delivered,omitempty"`
	Warnings  []string `json:"warnings,omitempty"`
	CacheFile string   `json:"cache_file,omitempty"`
}

// GetArtworkBytes retrieves image/trailer bytes for kind ("poster", "thumb", "fanart", "extrafanart", "trailer", "nfo").
func (s *Service) GetArtworkBytes(ctx context.Context, itemID int64, kind string) ([]byte, string, error) {
	ic, err := s.itemCtx(ctx, itemID)
	if err != nil {
		return nil, "", err
	}
	normKind := strings.ToLower(strings.TrimSpace(kind))
	if normKind == "" {
		normKind = "poster"
	}

	// 1. Check WebUI cache for poster / fanart.
	if s.cover != nil {
		switch normKind {
		case "poster":
			if data, rerr := s.cover.ReadCache(cover.CachePosterName(cacheKeyID(itemID))); rerr == nil && len(data) > 0 {
				return data, detectContentType(data, "poster.jpg"), nil
			}
			if ic.item.HistoryID > 0 {
				if data, rerr := s.cover.ReadCache(cover.CachePosterName(ic.item.HistoryID)); rerr == nil && len(data) > 0 {
					return data, detectContentType(data, "poster.jpg"), nil
				}
			}
		case "fanart":
			if data, rerr := s.cover.ReadCache(fmt.Sprintf("h_%d_fanart.jpg", cacheKeyID(itemID))); rerr == nil && len(data) > 0 {
				return data, detectContentType(data, "fanart.jpg"), nil
			}
		}
	}

	// 2. Check local_strm / metadata_dir directories.
	candidates := candidateFilenamesForKind(normKind)
	if normKind == "nfo" {
		if nfoName := s.nfoFileNameForItem(ctx, ic); nfoName != "" && !strings.EqualFold(nfoName, "movie.nfo") {
			candidates = []string{nfoName}
		}
	}
	for _, root := range []string{ic.cfg.Cover.LocalStrmRoot, ic.cfg.Artwork.MetadataRoot} {
		if strings.TrimSpace(root) == "" || ic.relDir == "" {
			continue
		}
		if dir, derr := cover.ResolveLocalStrmDir(root, ic.relDir); derr == nil {
			for _, name := range candidates {
				if data, rerr := os.ReadFile(filepath.Join(dir, filepath.FromSlash(name))); rerr == nil && len(data) > 0 {
					return data, detectContentType(data, name), nil
				}
			}
		}
	}

	// 3. Check recorded media_assets & storage directory.
	assets, _ := s.db.ListMediaAssets(ctx, itemID)
	if acc, ok := ic.client.(storage.FileAccessClient); ok && acc != nil {
		dlOpts := downloadOptsFromConfig(ic.cfg)
		for _, a := range assets {
			if strings.EqualFold(a.Kind, normKind) && a.Status == "present" {
				if a.CloudFileID != "" {
					if data, derr := acc.DownloadBytes(ctx, a.CloudFileID, 50<<20, dlOpts); derr == nil && len(data) > 0 {
						return data, detectContentType(data, a.AssetKey), nil
					}
				}
				if a.LocalPath != "" {
					if data, rerr := os.ReadFile(a.LocalPath); rerr == nil && len(data) > 0 {
						return data, detectContentType(data, a.AssetKey), nil
					}
				}
			}
		}
		if ic.item.TargetDirID != "" {
			if entries, lerr := ic.client.ListDir(ctx, ic.item.TargetDirID); lerr == nil {
				for _, e := range entries {
					if e.IsDir {
						continue
					}
					for _, cand := range candidates {
						if strings.EqualFold(e.Name, cand) {
							if data, derr := acc.DownloadBytes(ctx, e.ID, 50<<20, dlOpts); derr == nil && len(data) > 0 {
								return data, detectContentType(data, e.Name), nil
							}
						}
					}
				}
			}
		}
	}

	return nil, "", fmt.Errorf("%w: artwork %q for item %d", ErrNotFound, normKind, itemID)
}

func candidateFilenamesForKind(kind string) []string {
	switch kind {
	case "poster":
		return []string{"poster.jpg", "poster.jpeg", "poster.png"}
	case "thumb":
		return []string{"thumb.jpg", "thumb.jpeg", "thumb.png"}
	case "fanart":
		return []string{"fanart.jpg", "fanart.jpeg", "fanart.png"}
	case "trailer":
		return []string{"trailer.mp4", "trailer.mkv", "trailer.webm"}
	case "nfo":
		return []string{"movie.nfo"}
	default:
		return []string{kind}
	}
}

func detectContentType(data []byte, name string) string {
	lower := strings.ToLower(name)
	switch {
	case strings.HasSuffix(lower, ".nfo"), strings.HasSuffix(lower, ".xml"):
		return "application/xml; charset=utf-8"
	case strings.HasSuffix(lower, ".mp4"):
		return "video/mp4"
	case strings.HasSuffix(lower, ".webm"):
		return "video/webm"
	case strings.HasSuffix(lower, ".mkv"):
		return "video/x-matroska"
	}
	if len(data) > 0 {
		return http.DetectContentType(data)
	}
	return "application/octet-stream"
}

// ManualCropPoster crops poster artwork at (x, y, w, h), re-renders poster.jpg + thumb.jpg + cache,
// and delivers safely via FileReplaceClient with overwrite policy.
func (s *Service) ManualCropPoster(ctx context.Context, itemID int64, x, y, w, h int) (*ArtworkActionResult, error) {
	ic, err := s.itemCtx(ctx, itemID)
	if err != nil {
		return nil, err
	}

	var (
		posterBytes []byte
		fanartBytes []byte
	)
	if b, _, perr := s.GetArtworkBytes(ctx, itemID, "poster"); perr == nil {
		posterBytes = b
	}
	if b, _, ferr := s.GetArtworkBytes(ctx, itemID, "fanart"); ferr == nil {
		fanartBytes = b
	}

	var (
		posterImg image.Image
		fanartImg image.Image
	)
	if len(posterBytes) > 0 {
		posterImg, _ = decodeArtworkImage(posterBytes)
	}
	if len(fanartBytes) > 0 {
		fanartImg, _ = decodeArtworkImage(fanartBytes)
	}

	srcImg := chooseCropSource(posterImg, fanartImg, x, y, w, h)
	if srcImg == nil {
		return nil, fmt.Errorf("%w: no source artwork available for crop", ErrNotFound)
	}
	cropped, err := artwork.ManualCrop(srcImg, x, y, w, h)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidArgument, err)
	}

	art := effectiveArtworkConfig(ic.cfg, ic.item.CategoryID)
	opts := artworkOptsForItem(art, ic.item)
	posterJPEG, err := renderSizedJPEG(cropped, opts.PosterWidth, opts.PosterHeight, opts.JPEGQuality)
	if err != nil {
		return nil, err
	}
	thumbSrc := fanartImg
	if thumbSrc == nil {
		thumbSrc = cropped
	}
	thumbRendered, err := artwork.RenderArtwork(cropped, thumbSrc, opts)
	if err != nil {
		return nil, err
	}
	thumbJPEG := thumbRendered.ThumbJPEG
	if opts.Watermark && len(opts.Badges) > 0 {
		if dec, derr := decodeArtworkImage(posterJPEG); derr == nil {
			wm := artwork.ApplyWatermarks(dec, opts.Badges, opts.WatermarkPosition, opts.WatermarkStyle)
			if re, rerr := encodeArtworkJPEG(wm, opts.JPEGQuality); rerr == nil {
				posterJPEG = re
			}
		}
	}

	var fanartJPEG []byte
	if fanartImg != nil {
		fanartJPEG = thumbRendered.FanartJPEG
	}
	cacheFile := s.saveArtworkCache(itemID, posterJPEG, fanartJPEG)

	out := &ArtworkActionResult{ItemID: itemID, CacheFile: cacheFile}
	delP, warnsP, fErr := s.deliverFile(ctx, ic, art, "poster.jpg", posterJPEG, config.OverwriteReplace)
	out.Delivered = append(out.Delivered, delP...)
	out.Warnings = append(out.Warnings, warnsP...)
	if fErr != nil {
		return nil, fErr
	}
	s.recordAsset(ctx, itemID, "poster", "poster", "", joinSlash(ic.item.TargetDir, "poster.jpg"), "", cacheFile, "present", ic.item.Provider, "", opts.PosterWidth, opts.PosterHeight, int64(len(posterJPEG)))

	delT, warnsT, fErr := s.deliverFile(ctx, ic, art, "thumb.jpg", thumbJPEG, config.OverwriteReplace)
	out.Delivered = append(out.Delivered, delT...)
	out.Warnings = append(out.Warnings, warnsT...)
	if fErr != nil {
		return nil, fErr
	}
	s.recordAsset(ctx, itemID, "thumb", "thumb", "", joinSlash(ic.item.TargetDir, "thumb.jpg"), "", "", "present", ic.item.Provider, "", opts.ThumbWidth, opts.ThumbHeight, int64(len(thumbJPEG)))

	return out, nil
}

func chooseCropSource(posterImg, fanartImg image.Image, x, y, w, h int) image.Image {
	fits := func(img image.Image) bool {
		if img == nil {
			return false
		}
		b := img.Bounds()
		return x >= 0 && y >= 0 && x+w <= b.Dx() && y+h <= b.Dy()
	}
	if fits(posterImg) {
		return posterImg
	}
	if fits(fanartImg) {
		return fanartImg
	}
	if posterImg != nil {
		return posterImg
	}
	return fanartImg
}

// ApplyWatermarks renders badge watermarks onto poster.jpg (and thumb.jpg if present), saves cache, and delivers safely.
func (s *Service) ApplyWatermarks(ctx context.Context, itemID int64, badges []string, pos, style string) (*ArtworkActionResult, error) {
	ic, err := s.itemCtx(ctx, itemID)
	if err != nil {
		return nil, err
	}
	art := effectiveArtworkConfig(ic.cfg, ic.item.CategoryID)
	if len(badges) == 0 {
		badges = badgesForItem(ic.item, art.WatermarkBadges)
	}
	if len(badges) == 0 {
		return nil, fmt.Errorf("%w: no watermark badges provided or matched", ErrInvalidArgument)
	}
	if strings.TrimSpace(pos) == "" {
		pos = art.WatermarkPosition
	}
	if strings.TrimSpace(style) == "" {
		style = art.WatermarkStyle
	}

	posterBytes, _, err := s.GetArtworkBytes(ctx, itemID, "poster")
	if err != nil {
		return nil, err
	}
	posterImg, err := decodeArtworkImage(posterBytes)
	if err != nil {
		return nil, err
	}
	opts := artworkOptsForItem(art, ic.item)
	wmPoster := artwork.ApplyWatermarks(posterImg, badges, pos, style)
	posterJPEG, err := encodeArtworkJPEG(wmPoster, opts.JPEGQuality)
	if err != nil {
		return nil, err
	}

	var fanartJPEG []byte
	if fb, _, ferr := s.GetArtworkBytes(ctx, itemID, "fanart"); ferr == nil {
		fanartJPEG = fb
	}
	cacheFile := s.saveArtworkCache(itemID, posterJPEG, fanartJPEG)

	out := &ArtworkActionResult{ItemID: itemID, CacheFile: cacheFile}
	delP, warnsP, fErr := s.deliverFile(ctx, ic, art, "poster.jpg", posterJPEG, config.OverwriteReplace)
	out.Delivered = append(out.Delivered, delP...)
	out.Warnings = append(out.Warnings, warnsP...)
	if fErr != nil {
		return nil, fErr
	}
	s.recordAsset(ctx, itemID, "poster", "poster", "", joinSlash(ic.item.TargetDir, "poster.jpg"), "", cacheFile, "present", ic.item.Provider, "", wmPoster.Bounds().Dx(), wmPoster.Bounds().Dy(), int64(len(posterJPEG)))

	if thumbBytes, _, terr := s.GetArtworkBytes(ctx, itemID, "thumb"); terr == nil {
		if thumbImg, derr := decodeArtworkImage(thumbBytes); derr == nil {
			wmThumb := artwork.ApplyWatermarks(thumbImg, badges, pos, style)
			if thumbJPEG, eerr := encodeArtworkJPEG(wmThumb, opts.JPEGQuality); eerr == nil {
				delT, warnsT, fErr := s.deliverFile(ctx, ic, art, "thumb.jpg", thumbJPEG, config.OverwriteReplace)
				out.Delivered = append(out.Delivered, delT...)
				out.Warnings = append(out.Warnings, warnsT...)
				if fErr != nil {
					return nil, fErr
				}
				s.recordAsset(ctx, itemID, "thumb", "thumb", "", joinSlash(ic.item.TargetDir, "thumb.jpg"), "", "", "present", ic.item.Provider, "", wmThumb.Bounds().Dx(), wmThumb.Bounds().Dy(), int64(len(thumbJPEG)))
			}
		}
	}
	return out, nil
}

// UploadArtwork validates and stores user-uploaded artwork (poster, thumb, fanart, extrafanart, trailer).
func (s *Service) UploadArtwork(ctx context.Context, itemID int64, kind string, data []byte) (*ArtworkActionResult, error) {
	if len(data) == 0 {
		return nil, fmt.Errorf("%w: uploaded artwork is empty", ErrInvalidArgument)
	}
	ic, err := s.itemCtx(ctx, itemID)
	if err != nil {
		return nil, err
	}
	normKind := strings.ToLower(strings.TrimSpace(kind))
	art := effectiveArtworkConfig(ic.cfg, ic.item.CategoryID)
	out := &ArtworkActionResult{ItemID: itemID}

	if normKind == "trailer" {
		ext := sniffTrailerExt(data)
		if ext == "" {
			return nil, fmt.Errorf("%w: unsupported trailer format (must be MP4/WebM/MKV)", ErrInvalidArgument)
		}
		rel := "trailer" + ext
		del, warns, fErr := s.deliverFile(ctx, ic, art, rel, data, config.OverwriteReplace)
		out.Delivered = append(out.Delivered, del...)
		out.Warnings = append(out.Warnings, warns...)
		if fErr != nil {
			return nil, fErr
		}
		s.recordAsset(ctx, itemID, "trailer", "trailer", "", joinSlash(ic.item.TargetDir, rel), "", "", "present", "upload", "", 0, 0, int64(len(data)))
		return out, nil
	}

	img, err := cover.DecodeUploadedImage(data)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidArgument, err)
	}
	jpegBytes, err := encodeArtworkJPEG(img, 90)
	if err != nil {
		return nil, err
	}
	w, h := img.Bounds().Dx(), img.Bounds().Dy()

	switch normKind {
	case "poster", "thumb", "fanart":
		rel := normKind + ".jpg"
		var cacheFile string
		if normKind == "poster" {
			cacheFile = s.saveArtworkCache(itemID, jpegBytes, nil)
		} else if normKind == "fanart" {
			if pb, _, perr := s.GetArtworkBytes(ctx, itemID, "poster"); perr == nil {
				cacheFile = s.saveArtworkCache(itemID, pb, jpegBytes)
			}
		}
		out.CacheFile = cacheFile
		del, warns, fErr := s.deliverFile(ctx, ic, art, rel, jpegBytes, config.OverwriteReplace)
		out.Delivered = append(out.Delivered, del...)
		out.Warnings = append(out.Warnings, warns...)
		if fErr != nil {
			return nil, fErr
		}
		s.recordAsset(ctx, itemID, normKind, normKind, "", joinSlash(ic.item.TargetDir, rel), "", cacheFile, "present", "upload", "", w, h, int64(len(jpegBytes)))
	case "extrafanart":
		assets, _ := s.db.ListMediaAssets(ctx, itemID)
		nextIdx := 1
		used := map[string]bool{}
		for _, a := range assets {
			if a.Kind == "extrafanart" {
				used[a.AssetKey] = true
			}
		}
		for used[fmt.Sprintf("extrafanart-%d.jpg", nextIdx)] {
			nextIdx++
		}
		name := fmt.Sprintf("extrafanart-%d.jpg", nextIdx)
		rel := "extrafanart/" + name
		del, warns, fErr := s.deliverFile(ctx, ic, art, rel, jpegBytes, config.OverwriteReplace)
		out.Delivered = append(out.Delivered, del...)
		out.Warnings = append(out.Warnings, warns...)
		if fErr != nil {
			return nil, fErr
		}
		s.recordAsset(ctx, itemID, "extrafanart", name, "", joinSlash(ic.item.TargetDir, rel), "", "", "present", "upload", "", w, h, int64(len(jpegBytes)))
	default:
		return nil, fmt.Errorf("%w: unsupported artwork kind %q", ErrInvalidArgument, kind)
	}
	return out, nil
}

func decodeArtworkImage(data []byte) (image.Image, error) {
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("%w: invalid image data: %v", ErrInvalidArgument, err)
	}
	return img, nil
}

func encodeArtworkJPEG(img image.Image, quality int) ([]byte, error) {
	if quality <= 0 || quality > 100 {
		quality = 88
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: quality}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func renderSizedJPEG(img image.Image, tw, th, quality int) ([]byte, error) {
	if tw <= 0 {
		tw = 600
	}
	if th <= 0 {
		th = 900
	}
	// RenderArtwork produces a clean scaled poster matching tw:th without upscaling artifacts.
	rendered, err := artwork.RenderArtwork(img, img, artwork.Options{
		PosterWidth:  tw,
		PosterHeight: th,
		JPEGQuality:  quality,
	})
	if err != nil {
		return nil, err
	}
	return rendered.PosterJPEG, nil
}

func sniffTrailerExt(data []byte) string {
	if len(data) >= 12 && string(data[4:8]) == "ftyp" {
		return ".mp4"
	}
	if len(data) >= 4 && data[0] == 0x1A && data[1] == 0x45 && data[2] == 0xDF && data[3] == 0xA3 {
		if bytes.Contains(data[:min(len(data), 128)], []byte("webm")) {
			return ".webm"
		}
		return ".mkv"
	}
	return ""
}

var _ = slices.Contains[[]string, string]
