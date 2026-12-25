package library

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"io"
	"net/http"
	"os"
	"path"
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

const maxArtworkReadBytes int64 = 50 << 20

// ArtworkActionResult reports the files updated and cached by an artwork mutation.
type ArtworkActionResult struct {
	ItemID    int64    `json:"item_id"`
	Delivered []string `json:"delivered,omitempty"`
	Warnings  []string `json:"warnings,omitempty"`
	CacheFile string   `json:"cache_file,omitempty"`
}

// GetArtworkBytes retrieves image/trailer bytes for kind ("poster", "thumb", "fanart", "extrafanart/<name>", "trailer", "nfo").
func (s *Service) GetArtworkBytes(ctx context.Context, itemID int64, kind string) ([]byte, string, error) {
	if strings.ContainsRune(kind, '\x00') {
		return nil, "", fmt.Errorf("%w: invalid artwork kind", ErrInvalidArgument)
	}
	trimmedKind := strings.TrimSpace(kind)
	if trimmedKind == "" {
		trimmedKind = "poster"
	}
	normKind, extraBase, err := normalizeArtworkKind(trimmedKind)
	if err != nil {
		return nil, "", err
	}
	candidates, err := candidateFilenamesForKind(normKind)
	if err != nil {
		return nil, "", err
	}

	ic, err := s.itemCtx(ctx, itemID)
	if err != nil {
		return nil, "", err
	}
	defer ic.close()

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

	// 2. Check local_strm / metadata_dir directories with strict symlink containment and size limits.
	if normKind == "nfo" {
		if nfoName := s.nfoFileNameForItem(ctx, ic); nfoName != "" && !strings.EqualFold(nfoName, "movie.nfo") {
			otherCount, oerr := s.db.CountOtherMediaItemsInDir(ctx, ic.item.ID, ic.item.TargetDir, ic.item.TargetDirID)
			if oerr == nil && otherCount <= 0 {
				candidates = []string{nfoName, "movie.nfo"}
			} else {
				candidates = []string{nfoName}
			}
		}
	}
	artCfg := effectiveArtworkConfig(ic.cfg, ic.item.CategoryID)
	strmRoot, strmRelDir := resolveLibraryLocalStrm(ic.cfg, ic.item.CategoryID, ic.item.TargetDir, ic.relDir)
	type artDirCandidate struct {
		root string
		rel  string
	}
	var artCands []artDirCandidate
	if ic.cfg.Strm.Enabled && strmRoot != "" && strmRelDir != "" {
		artCands = append(artCands, artDirCandidate{root: strmRoot, rel: strmRelDir})
	}
	localRoots := uniqueStrings([]string{ic.cfg.Cover.LocalStrmRoot, ic.cfg.Artwork.MetadataRoot, artCfg.MetadataRoot})
	for _, root := range localRoots {
		if ic.relDir != "" {
			artCands = append(artCands, artDirCandidate{root: root, rel: ic.relDir})
		}
	}
	for _, c := range artCands {
		if dir, derr := cover.ResolveLocalStrmDir(c.root, c.rel); derr == nil {
			for _, name := range candidates {
				candPath := filepath.Join(dir, filepath.FromSlash(name))
				data, rerr := readContainedFile(c.root, candPath, maxArtworkReadBytes)
				if rerr == nil && len(data) > 0 {
					return data, detectContentType(data, name), nil
				}
				if errors.Is(rerr, ErrInvalidArgument) {
					return nil, "", rerr
				}
			}
		}
	}
	if strmRoot != "" {
		localRoots = uniqueStrings(append([]string{strmRoot}, localRoots...))
	}

	// 3. Check recorded media_assets & storage directory.
	allowedAssetRoots := append([]string(nil), localRoots...)
	if isLocalStorage(ic.client) {
		if ic.item.TargetDir != "" {
			allowedAssetRoots = append(allowedAssetRoots, filepath.FromSlash(ic.item.TargetDir))
		}
		if ic.root != nil && ic.root.RootPath != "" {
			allowedAssetRoots = append(allowedAssetRoots, filepath.FromSlash(ic.root.RootPath))
		}
		if ic.cfg.LocalRoot != "" {
			allowedAssetRoots = append(allowedAssetRoots, filepath.FromSlash(ic.cfg.LocalRoot))
		}
	}
	assets, _ := s.db.ListMediaAssets(ctx, itemID)
	acc, hasAcc := ic.client.(storage.FileAccessClient)
	dlOpts := downloadOptsFromConfig(ic.cfg)
	for _, a := range assets {
		matched := false
		if extraBase != "" {
			matched = strings.EqualFold(a.Kind, "extrafanart") && strings.EqualFold(a.AssetKey, extraBase)
		} else {
			matched = strings.EqualFold(a.Kind, normKind)
		}
		if !matched || a.Status != "present" {
			continue
		}
		if a.CloudFileID != "" && hasAcc && acc != nil {
			if data, derr := acc.DownloadBytes(ctx, a.CloudFileID, maxArtworkReadBytes, dlOpts); derr == nil && len(data) > 0 {
				return data, detectContentType(data, a.AssetKey), nil
			}
		}
		if a.LocalPath != "" {
			localCand := filepath.FromSlash(a.LocalPath)
			var sizeErr error
			for _, root := range allowedAssetRoots {
				data, rerr := readContainedFile(root, localCand, maxArtworkReadBytes)
				if rerr == nil && len(data) > 0 {
					return data, detectContentType(data, a.AssetKey), nil
				}
				if errors.Is(rerr, ErrInvalidArgument) && sizeErr == nil {
					sizeErr = rerr
				}
			}
			if sizeErr != nil {
				return nil, "", sizeErr
			}
		}
	}

	if hasAcc && acc != nil && ic.item.TargetDirID != "" {
		if entries, lerr := ic.client.ListDir(ctx, ic.item.TargetDirID); lerr == nil {
			if extraBase != "" {
				for _, e := range entries {
					if !e.IsDir || !strings.EqualFold(e.Name, "extrafanart") {
						continue
					}
					if subEntries, serr := ic.client.ListDir(ctx, e.ID); serr == nil {
						for _, se := range subEntries {
							if !se.IsDir && strings.EqualFold(se.Name, extraBase) {
								if data, derr := acc.DownloadBytes(ctx, se.ID, maxArtworkReadBytes, dlOpts); derr == nil && len(data) > 0 {
									return data, detectContentType(data, se.Name), nil
								}
							}
						}
					}
				}
			} else {
				for _, e := range entries {
					if e.IsDir {
						continue
					}
					for _, cand := range candidates {
						if strings.EqualFold(e.Name, cand) {
							if data, derr := acc.DownloadBytes(ctx, e.ID, maxArtworkReadBytes, dlOpts); derr == nil && len(data) > 0 {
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

func isCleanArtworkBaseName(base string) bool {
	if base == "" || base == "." || base == ".." || strings.TrimSpace(base) != base {
		return false
	}
	if strings.ContainsAny(base, `/\:*?"<>|`+"\x00") || strings.Contains(base, "..") {
		return false
	}
	if filepath.Base(base) != base || path.Base(base) != base {
		return false
	}
	for _, r := range base {
		if r < 0x20 {
			return false
		}
	}
	return true
}

func normalizeArtworkKind(kind string) (string, string, error) {
	if strings.ContainsRune(kind, '\x00') {
		return "", "", fmt.Errorf("%w: invalid artwork kind", ErrInvalidArgument)
	}
	trimmed := strings.TrimSpace(kind)
	if trimmed == "" || strings.Contains(trimmed, `\`) || strings.Contains(trimmed, "..") {
		return "", "", fmt.Errorf("%w: invalid artwork kind %q", ErrInvalidArgument, kind)
	}
	for _, r := range trimmed {
		if r < 0x20 {
			return "", "", fmt.Errorf("%w: invalid artwork kind %q", ErrInvalidArgument, kind)
		}
	}
	lower := strings.ToLower(trimmed)
	switch lower {
	case "poster", "thumb", "fanart", "trailer", "nfo":
		return lower, "", nil
	}
	if strings.HasPrefix(lower, "extrafanart/") {
		base := trimmed[len("extrafanart/"):]
		if !isCleanArtworkBaseName(base) {
			return "", "", fmt.Errorf("%w: invalid extrafanart filename %q", ErrInvalidArgument, kind)
		}
		return "extrafanart/" + base, base, nil
	}
	return "", "", fmt.Errorf("%w: unsupported artwork kind %q", ErrInvalidArgument, kind)
}

func candidateFilenamesForKind(kind string) ([]string, error) {
	normKind, extraBase, err := normalizeArtworkKind(kind)
	if err != nil {
		return nil, err
	}
	switch normKind {
	case "poster":
		return []string{"poster.jpg", "poster.jpeg", "poster.png"}, nil
	case "thumb":
		return []string{"thumb.jpg", "thumb.jpeg", "thumb.png"}, nil
	case "fanart":
		return []string{"fanart.jpg", "fanart.jpeg", "fanart.png"}, nil
	case "trailer":
		return []string{"trailer.mp4", "trailer.mkv", "trailer.webm"}, nil
	case "nfo":
		return []string{"movie.nfo"}, nil
	default:
		if extraBase != "" {
			return []string{"extrafanart/" + extraBase}, nil
		}
		return nil, fmt.Errorf("%w: unsupported artwork kind %q", ErrInvalidArgument, kind)
	}
}

func readContainedFile(rootDir, candidatePath string, maxBytes int64) ([]byte, error) {
	if strings.TrimSpace(rootDir) == "" || strings.TrimSpace(candidatePath) == "" {
		return nil, os.ErrNotExist
	}
	realRoot, err := filepath.EvalSymlinks(rootDir)
	if err != nil {
		return nil, err
	}
	realTarget, err := filepath.EvalSymlinks(candidatePath)
	if err != nil {
		return nil, err
	}
	rel, err := filepath.Rel(realRoot, realTarget)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return nil, fmt.Errorf("%w: artwork path escapes allowed directory", ErrInvalidArgument)
	}
	f, err := os.Open(realTarget)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if st.IsDir() {
		return nil, os.ErrNotExist
	}
	if maxBytes > 0 && st.Size() > maxBytes {
		return nil, fmt.Errorf("%w: artwork exceeds %d bytes", ErrInvalidArgument, maxBytes)
	}
	var reader io.Reader = f
	if maxBytes > 0 {
		reader = io.LimitReader(f, maxBytes+1)
	}
	data, err := io.ReadAll(reader)
	if err != nil {
		return nil, err
	}
	if maxBytes > 0 && int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("%w: artwork exceeds %d bytes", ErrInvalidArgument, maxBytes)
	}
	return data, nil
}

func isSVGPayload(data []byte) bool {
	if len(data) == 0 {
		return false
	}
	head := data
	if len(head) > 2048 {
		head = head[:2048]
	}
	s := strings.TrimPrefix(string(head), "\xef\xbb\xbf")
	s = strings.ToLower(strings.TrimSpace(s))
	if strings.HasPrefix(s, "<svg") {
		return true
	}
	svgIdx := strings.Index(s, "<svg")
	if svgIdx < 0 {
		return false
	}
	movieIdx := strings.Index(s, "<movie")
	return movieIdx < 0 || svgIdx < movieIdx
}

func detectContentType(data []byte, name string) string {
	lower := strings.ToLower(strings.TrimSpace(name))
	for _, dangerousExt := range []string{".html", ".htm", ".xhtml", ".svg", ".svgz", ".js", ".mjs", ".css"} {
		if strings.HasSuffix(lower, dangerousExt) {
			return "application/octet-stream"
		}
	}

	sniffed := ""
	if len(data) > 0 {
		sniffed = strings.ToLower(strings.TrimSpace(strings.Split(http.DetectContentType(data), ";")[0]))
	}
	if sniffed == "text/html" || isSVGPayload(data) {
		return "application/octet-stream"
	}

	switch sniffed {
	case "image/jpeg", "image/png", "image/webp", "image/gif", "image/bmp":
		return sniffed
	case "video/mp4", "video/webm":
		return sniffed
	}

	switch sniffTrailerExt(data) {
	case ".mp4":
		return "video/mp4"
	case ".webm":
		return "video/webm"
	case ".mkv":
		return "video/x-matroska"
	}

	if strings.HasSuffix(lower, ".nfo") || strings.HasSuffix(lower, ".xml") {
		return "application/xml"
	}
	return "application/octet-stream"
}

// ManualCropPoster crops poster artwork at (x, y, w, h), re-renders poster.jpg + thumb.jpg + cache,
// and delivers safely via FileReplaceClient with overwrite policy.
// When optional source is "fanart" or "poster", cropping strictly uses that artwork source without falling back.
func (s *Service) ManualCropPoster(ctx context.Context, itemID int64, x, y, w, h int, source ...string) (*ArtworkActionResult, error) {
	if len(source) > 1 {
		return nil, fmt.Errorf("%w: unexpected crop source arguments", ErrInvalidArgument)
	}
	srcKind := ""
	if len(source) == 1 {
		srcKind = strings.ToLower(strings.TrimSpace(source[0]))
	}
	switch srcKind {
	case "", "fanart", "poster":
	default:
		return nil, fmt.Errorf("%w: unsupported crop source %q", ErrInvalidArgument, srcKind)
	}
	if x < 0 || y < 0 || w <= 0 || h <= 0 {
		return nil, fmt.Errorf("%w: invalid crop coordinates (%d,%d,%d,%d)", ErrInvalidArgument, x, y, w, h)
	}

	ic, err := s.itemCtx(ctx, itemID)
	if err != nil {
		return nil, err
	}
	defer ic.close()

	var (
		posterImg image.Image
		fanartImg image.Image
		srcImg    image.Image
	)
	switch srcKind {
	case "fanart":
		b, _, ferr := s.GetArtworkBytes(ctx, itemID, "fanart")
		if ferr != nil {
			return nil, ferr
		}
		fanartImg, err = decodeArtworkImage(b)
		if err != nil {
			return nil, err
		}
		srcImg = fanartImg
	case "poster":
		b, _, perr := s.GetArtworkBytes(ctx, itemID, "poster")
		if perr != nil {
			return nil, perr
		}
		posterImg, err = decodeArtworkImage(b)
		if err != nil {
			return nil, err
		}
		srcImg = posterImg
		if fb, _, ferr := s.GetArtworkBytes(ctx, itemID, "fanart"); ferr == nil {
			fanartImg, _ = decodeArtworkImage(fb)
		}
	default:
		if b, _, perr := s.GetArtworkBytes(ctx, itemID, "poster"); perr == nil {
			posterImg, _ = decodeArtworkImage(b)
		}
		if b, _, ferr := s.GetArtworkBytes(ctx, itemID, "fanart"); ferr == nil {
			fanartImg, _ = decodeArtworkImage(b)
		}
		srcImg = chooseCropSource(posterImg, fanartImg, x, y, w, h)
	}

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
			wm := artwork.ApplyWatermarksWithColors(dec, opts.Badges, opts.WatermarkPosition, opts.WatermarkStyle, opts.BadgeColors)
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
	s.recordArtworkDelivery(ctx, ic, delP, "poster.jpg", posterJPEG, "poster", "poster", "", cacheFile, ic.item.Provider, opts.PosterWidth, opts.PosterHeight)

	delT, warnsT, fErr := s.deliverFile(ctx, ic, art, "thumb.jpg", thumbJPEG, config.OverwriteReplace)
	out.Delivered = append(out.Delivered, delT...)
	out.Warnings = append(out.Warnings, warnsT...)
	if fErr != nil {
		return nil, fErr
	}
	s.recordArtworkDelivery(ctx, ic, delT, "thumb.jpg", thumbJPEG, "thumb", "thumb", "", "", ic.item.Provider, opts.ThumbWidth, opts.ThumbHeight)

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
	defer ic.close()
	art := effectiveArtworkConfig(ic.cfg, ic.item.CategoryID)
	if len(badges) == 0 {
		badges = badgesForItem(ic.item, art.WatermarkBadges, art.WatermarkCustomRules)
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
	wmPoster := artwork.ApplyWatermarksWithColors(posterImg, badges, pos, style, opts.BadgeColors)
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
	s.recordArtworkDelivery(ctx, ic, delP, "poster.jpg", posterJPEG, "poster", "poster", "", cacheFile, ic.item.Provider, wmPoster.Bounds().Dx(), wmPoster.Bounds().Dy())

	if thumbBytes, _, terr := s.GetArtworkBytes(ctx, itemID, "thumb"); terr == nil {
		if thumbImg, derr := decodeArtworkImage(thumbBytes); derr == nil {
			wmThumb := artwork.ApplyWatermarksWithColors(thumbImg, badges, pos, style, opts.BadgeColors)
			if thumbJPEG, eerr := encodeArtworkJPEG(wmThumb, opts.JPEGQuality); eerr == nil {
				delT, warnsT, fErr := s.deliverFile(ctx, ic, art, "thumb.jpg", thumbJPEG, config.OverwriteReplace)
				out.Delivered = append(out.Delivered, delT...)
				out.Warnings = append(out.Warnings, warnsT...)
				if fErr != nil {
					return nil, fErr
				}
				s.recordArtworkDelivery(ctx, ic, delT, "thumb.jpg", thumbJPEG, "thumb", "thumb", "", "", ic.item.Provider, wmThumb.Bounds().Dx(), wmThumb.Bounds().Dy())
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
	defer ic.close()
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
		s.recordArtworkDelivery(ctx, ic, del, rel, data, "trailer", "trailer", "", "", "upload", 0, 0)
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
		s.recordArtworkDelivery(ctx, ic, del, rel, jpegBytes, normKind, normKind, "", cacheFile, "upload", w, h)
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
		s.recordArtworkDelivery(ctx, ic, del, rel, jpegBytes, "extrafanart", name, "", "", "upload", w, h)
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
