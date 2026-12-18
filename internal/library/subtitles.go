package library

import (
	"context"
	"fmt"
	"path"
	"path/filepath"
	"strings"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/jav"
	"github.com/Agonie0v0/kurakeep/internal/storage"
	"github.com/Agonie0v0/kurakeep/internal/subtitle"
)

// SubtitleFileView describes one indexed or discovered subtitle file on a media item.
type SubtitleFileView struct {
	ID            int64  `json:"id"`
	MediaItemID   int64  `json:"media_item_id"`
	FileName      string `json:"file_name"`
	FilePath      string `json:"file_path"`
	StorageFileID string `json:"storage_file_id"`
	Size          int64  `json:"size"`
	Part          int    `json:"part"`
	Lang          string `json:"lang"`
	Format        string `json:"format,omitempty"`
}

// SubtitlePreview contains safely decoded (UTF-8/UTF-16/GBK) subtitle preview lines and full UTF-8 text.
type SubtitlePreview struct {
	File       SubtitleFileView  `json:"file"`
	Encoding   subtitle.Encoding `json:"encoding"`
	Format     string            `json:"format"`
	Lines      []string          `json:"lines"`
	TotalLines int               `json:"total_lines"`
	Truncated  bool              `json:"truncated"`
	Cues       int               `json:"cues"`
	Text       string            `json:"text"`
}

// SubtitleSearchQuery specifies search hints for online subtitle lookup.
type SubtitleSearchQuery struct {
	Number string   `json:"number"`
	Title  string   `json:"title"`
	Langs  []string `json:"langs"`
	Part   int      `json:"part"`
	Year   int      `json:"year"`
}

// SubtitleDownloadOptions tunes how a downloaded online subtitle is named and delivered.
type SubtitleDownloadOptions struct {
	Part            int    `json:"part"`
	OverwritePolicy string `json:"overwrite_policy"`
}

// DefaultSubtitleRegistry builds a *subtitle.Registry from cfg.Subtitle.
func DefaultSubtitleRegistry(cfg config.AppConfig) *subtitle.Registry {
	reg := subtitle.NewRegistry()
	sc := cfg.Subtitle
	if !sc.Enabled && !sc.OnlineEnabled {
		return reg
	}
	providers := sc.OnlineProviders
	if len(providers) == 0 {
		providers = []string{"opensubtitles", "subtitlecat"}
	}
	for _, p := range providers {
		switch strings.ToLower(strings.TrimSpace(p)) {
		case "opensubtitles":
			if strings.TrimSpace(sc.OpenSubtitlesAPIKey) != "" {
				op := subtitle.NewOpenSubtitlesProvider(sc.OpenSubtitlesAPIKey, "")
				op.ProxyURL = cfg.Scraper.ProxyURL
				reg.Register(op)
			}
		case "subtitlecat":
			sp := subtitle.NewSubtitleCatProvider("")
			sp.ProxyURL = cfg.Scraper.ProxyURL
			reg.Register(sp)
		}
	}
	return reg
}

// ListSubtitles returns all subtitle files associated with itemID (checking DB and target dir).
func (s *Service) ListSubtitles(ctx context.Context, itemID int64) ([]SubtitleFileView, error) {
	ic, err := s.itemCtx(ctx, itemID)
	if err != nil {
		return nil, err
	}
	defer ic.close()
	files, err := s.db.ListMediaFiles(ctx, itemID)
	if err != nil {
		return nil, err
	}
	out := make([]SubtitleFileView, 0)
	seen := map[string]bool{}
	for _, f := range files {
		if f.Kind != "subtitle" {
			continue
		}
		seen[strings.ToLower(f.FileName)] = true
		info := subtitle.ParseSubtitleFile(f.FileName)
		lang := f.Lang
		if lang == "" {
			lang = info.Lang
		}
		out = append(out, SubtitleFileView{
			ID:            f.ID,
			MediaItemID:   f.MediaItemID,
			FileName:      f.FileName,
			FilePath:      f.FilePath,
			StorageFileID: f.StorageFileID,
			Size:          f.Size,
			Part:          f.Part,
			Lang:          lang,
			Format:        strings.TrimPrefix(info.Ext, "."),
		})
	}
	// Discover any untracked subtitle files sitting directly in TargetDirID.
	if ic.client != nil && ic.item.TargetDirID != "" {
		if entries, lerr := ic.client.ListDir(ctx, ic.item.TargetDirID); lerr == nil {
			for _, e := range entries {
				if e.IsDir || seen[strings.ToLower(e.Name)] {
					continue
				}
				info := subtitle.ParseSubtitleFile(e.Name)
				if !info.IsSubtitle || isSubtitleOwnedByOtherWork(e.Name, ic.item) {
					continue
				}
				mf := &db.MediaFile{
					MediaItemID:   itemID,
					FileKey:       fmt.Sprintf("item:%d:sub:%s", itemID, strings.ToLower(e.Name)),
					Kind:          "subtitle",
					FileName:      e.Name,
					FilePath:      joinSlash(ic.item.TargetDir, e.Name),
					StorageFileID: e.ID,
					Size:          e.Size,
					Mtime:         e.Mtime, Fingerprint: s.computeFileFingerprint(ctx, ic.client, e, isLocalStorage(ic.client)),
					Part: info.Part,
					Lang: info.Lang,
				}
				_ = s.db.UpsertMediaFile(ctx, mf)
				out = append(out, SubtitleFileView{
					ID:            mf.ID,
					MediaItemID:   itemID,
					FileName:      mf.FileName,
					FilePath:      mf.FilePath,
					StorageFileID: mf.StorageFileID,
					Size:          mf.Size,
					Part:          mf.Part,
					Lang:          mf.Lang,
					Format:        strings.TrimPrefix(info.Ext, "."),
				})
			}
		}
	}
	return out, nil
}

func (s *Service) findSubtitleFile(ctx context.Context, ic *itemContext, fileID int64) (*db.MediaFile, error) {
	files, err := s.db.ListMediaFiles(ctx, ic.item.ID)
	if err != nil {
		return nil, err
	}
	for i := range files {
		if files[i].Kind == "subtitle" && (fileID <= 0 || files[i].ID == fileID) {
			return &files[i], nil
		}
	}
	return nil, fmt.Errorf("%w: subtitle file %d for item %d", ErrNotFound, fileID, ic.item.ID)
}

// ReadSubtitlePreview downloads and safely decodes (UTF-8 / UTF-16 / GBK) a subtitle file for preview/editing.
func (s *Service) ReadSubtitlePreview(ctx context.Context, itemID, fileID int64, maxLines int) (*SubtitlePreview, error) {
	ic, err := s.itemCtx(ctx, itemID)
	if err != nil {
		return nil, err
	}
	defer ic.close()
	mf, err := s.findSubtitleFile(ctx, ic, fileID)
	if err != nil {
		return nil, err
	}
	acc, ok := ic.client.(storage.FileAccessClient)
	if !ok || acc == nil {
		return nil, fmt.Errorf("%w: backend %s does not support reading files", ErrUnsupported, ic.client.BackendName())
	}
	data, err := acc.DownloadBytes(ctx, mf.StorageFileID, subtitle.MaxSubtitleBytes, downloadOptsFromConfig(ic.cfg))
	if err != nil {
		return nil, err
	}
	prev, err := subtitle.Preview(data, maxLines)
	if err != nil {
		return nil, err
	}
	text, _, err := subtitle.Decode(data)
	if err != nil {
		return nil, err
	}
	return &SubtitlePreview{
		File: SubtitleFileView{
			ID:            mf.ID,
			MediaItemID:   mf.MediaItemID,
			FileName:      mf.FileName,
			FilePath:      mf.FilePath,
			StorageFileID: mf.StorageFileID,
			Size:          mf.Size,
			Part:          mf.Part,
			Lang:          mf.Lang,
			Format:        prev.Format,
		},
		Encoding:   prev.Encoding,
		Format:     prev.Format,
		Lines:      prev.Lines,
		TotalLines: prev.TotalLines,
		Truncated:  prev.Truncated,
		Cues:       prev.Cues,
		Text:       text,
	}, nil
}

// SaveSubtitleEdit validates newText, normalizes it to UTF-8, and replaces the subtitle file safely.
func (s *Service) SaveSubtitleEdit(ctx context.Context, itemID, fileID int64, newText string) (*SubtitleFileView, error) {
	ic, err := s.itemCtx(ctx, itemID)
	if err != nil {
		return nil, err
	}
	defer ic.close()
	mf, err := s.findSubtitleFile(ctx, ic, fileID)
	if err != nil {
		return nil, err
	}
	if _, err := indexedIdentity(*mf).verify(ctx, ic.client, ic.item.TargetDirID); err != nil {
		return nil, err
	}
	var orig []byte
	if acc, ok := ic.client.(storage.FileAccessClient); ok && acc != nil && mf.StorageFileID != "" {
		orig, _ = acc.DownloadBytes(ctx, mf.StorageFileID, subtitle.MaxSubtitleBytes, downloadOptsFromConfig(ic.cfg))
	}
	edited, err := subtitle.Edit(orig, newText)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidArgument, err)
	}
	if err := s.writeSubtitleToTarget(ctx, ic, mf.FileName, edited, config.OverwriteReplace); err != nil {
		return nil, err
	}
	mf.Size = int64(len(edited))
	mf.Mtime, mf.Fingerprint = 0, ""
	// Refresh StorageFileID if backend recreated the file with a new ID.
	if ic.client != nil && ic.item.TargetDirID != "" {
		if entries, lerr := ic.client.ListDir(ctx, ic.item.TargetDirID); lerr == nil {
			for _, e := range entries {
				if !e.IsDir && strings.EqualFold(e.Name, mf.FileName) {
					mf.StorageFileID = e.ID
					mf.Size, mf.Mtime = e.Size, e.Mtime
					mf.Fingerprint = s.computeFileFingerprint(ctx, ic.client, e, isLocalStorage(ic.client))
					break
				}
			}
		}
	}
	if err := s.db.UpsertMediaFile(ctx, mf); err != nil {
		return nil, err
	}
	s.recordAssetWithMeta(ctx, itemID, "subtitle", mf.FileName, "", mf.FilePath, mf.StorageFileID, "", "present", "edit", "", 0, 0, mf.Size, mf.Mtime, mf.Fingerprint)
	return &SubtitleFileView{
		ID:            mf.ID,
		MediaItemID:   mf.MediaItemID,
		FileName:      mf.FileName,
		FilePath:      mf.FilePath,
		StorageFileID: mf.StorageFileID,
		Size:          mf.Size,
		Part:          mf.Part,
		Lang:          mf.Lang,
	}, nil
}

// SearchOnlineSubtitles searches configured online subtitle providers for itemID.
func (s *Service) SearchOnlineSubtitles(ctx context.Context, itemID int64, q SubtitleSearchQuery) ([]subtitle.Result, []string, error) {
	ic, err := s.itemCtx(ctx, itemID)
	if err != nil {
		return nil, nil, err
	}
	defer ic.close()
	reg := s.opts.SubtitleRegistry(ic.cfg)
	if reg == nil {
		return []subtitle.Result{}, nil, nil
	}
	num := firstNonEmpty(q.Number, ic.item.Number, ic.item.OriginalNumber)
	title := firstNonEmpty(q.Title, ic.item.OriginalTitle, ic.item.Title)
	langs := q.Langs
	if len(langs) == 0 {
		langs = ic.cfg.Subtitle.PreferredLangs
	}
	year := q.Year
	if year == 0 {
		year = ic.item.Year
	}
	results, errs := reg.SearchAll(ctx, subtitle.Query{
		Number: num,
		Title:  title,
		Langs:  langs,
		Part:   q.Part,
		Year:   year,
	})
	var warnings []string
	for _, e := range errs {
		warnings = append(warnings, e.Error())
	}
	if results == nil {
		results = []subtitle.Result{}
	}
	return results, warnings, nil
}

// DownloadSubtitle fetches an online subtitle candidate, validates and converts it to UTF-8,
// names it consistently with the item's video stem, delivers it safely, and updates DB records.
func (s *Service) DownloadSubtitle(ctx context.Context, itemID int64, res subtitle.Result, opts SubtitleDownloadOptions) (*SubtitleFileView, error) {
	if strings.TrimSpace(res.Provider) == "" {
		return nil, fmt.Errorf("%w: subtitle provider is required", ErrInvalidArgument)
	}
	ic, err := s.itemCtx(ctx, itemID)
	if err != nil {
		return nil, err
	}
	defer ic.close()
	reg := s.opts.SubtitleRegistry(ic.cfg)
	if reg == nil {
		return nil, fmt.Errorf("%w: subtitle registry unavailable", ErrUnsupported)
	}
	raw, origName, err := reg.Fetch(ctx, res.Provider, res)
	if err != nil {
		return nil, err
	}
	utf8Data, _, err := subtitle.ConvertToUTF8(raw)
	if err != nil {
		return nil, err
	}

	files, err := s.db.ListMediaFiles(ctx, itemID)
	if err != nil {
		return nil, err
	}
	videoStem := ""
	for _, f := range files {
		if (f.Kind == "video" || f.Kind == "strm") && (opts.Part <= 0 || f.Part == opts.Part) {
			videoStem = strings.TrimSuffix(f.FileName, filepath.Ext(f.FileName))
			break
		}
	}
	if videoStem == "" {
		videoStem = firstNonEmpty(ic.item.Number, ic.item.OriginalNumber, "subtitle")
	}

	ext := strings.ToLower(filepath.Ext(firstNonEmpty(origName, res.Filename, ".srt")))
	if ext == "" {
		ext = ".srt"
	}
	langCode := res.Lang
	if langCode == "" {
		langCode = subtitle.ParseSubtitleFile(firstNonEmpty(origName, res.Filename)).Lang
	}
	langSuffix := subtitle.LangSuffix(langCode)
	fileName := jav.RenderSubtitleName(videoStem, jav.SubtitleInfo{IsSub: true, LangSuffix: langSuffix, Part: opts.Part}, ext)

	policy := strings.TrimSpace(opts.OverwritePolicy)
	if policy == "" {
		policy = config.OverwriteReplace
	}
	if storage.NormalizeOverwritePolicy(policy) == storage.OverwriteOverwrite {
		subKey := fmt.Sprintf("item:%d:sub:%s", itemID, strings.ToLower(fileName))
		for _, f := range files {
			if strings.EqualFold(f.Kind, "subtitle") && (strings.EqualFold(f.FileKey, subKey) || strings.EqualFold(f.FileName, fileName)) {
				if ic.client != nil && ic.item.TargetDirID != "" {
					if entries, lerr := ic.client.ListDir(ctx, ic.item.TargetDirID); lerr == nil {
						existsOnDisk := false
						for _, e := range entries {
							if !e.IsDir && strings.EqualFold(e.Name, fileName) {
								existsOnDisk = true
								break
							}
						}
						if existsOnDisk {
							if _, verr := indexedIdentity(f).verify(ctx, ic.client, ic.item.TargetDirID); verr != nil {
								return nil, verr
							}
						}
					}
				}
				break
			}
		}
	}
	if err := s.writeSubtitleToTarget(ctx, ic, fileName, utf8Data, policy); err != nil {
		return nil, err
	}

	var entry storage.Entry
	if ic.client != nil && ic.item.TargetDirID != "" {
		if entries, lerr := ic.client.ListDir(ctx, ic.item.TargetDirID); lerr == nil {
			for _, e := range entries {
				if !e.IsDir && strings.EqualFold(e.Name, fileName) {
					entry = e
					break
				}
			}
		}
	}

	mf := &db.MediaFile{
		MediaItemID:   itemID,
		FileKey:       fmt.Sprintf("item:%d:sub:%s", itemID, strings.ToLower(fileName)),
		Kind:          "subtitle",
		FileName:      fileName,
		FilePath:      joinSlash(ic.item.TargetDir, fileName),
		StorageFileID: entry.ID, Size: entry.Size, Mtime: entry.Mtime,
		Fingerprint: s.computeFileFingerprint(ctx, ic.client, entry, isLocalStorage(ic.client)),
		Part:        opts.Part,
		Lang:        langCode,
	}
	if err := s.db.UpsertMediaFile(ctx, mf); err != nil {
		return nil, err
	}
	s.recordAssetWithMeta(ctx, itemID, "subtitle", fileName, res.DownloadURL, mf.FilePath, mf.StorageFileID, "", "present", res.Provider, "", 0, 0, mf.Size, mf.Mtime, mf.Fingerprint)
	if !ic.item.HasSubtitle {
		ic.item.HasSubtitle = true
		_ = s.db.UpsertMediaItem(ctx, ic.item)
	}
	return &SubtitleFileView{
		ID:            mf.ID,
		MediaItemID:   itemID,
		FileName:      mf.FileName,
		FilePath:      mf.FilePath,
		StorageFileID: mf.StorageFileID,
		Size:          mf.Size,
		Part:          mf.Part,
		Lang:          mf.Lang,
		Format:        strings.TrimPrefix(path.Ext(fileName), "."),
	}, nil
}

func (s *Service) writeSubtitleToTarget(ctx context.Context, ic *itemContext, fileName string, data []byte, policy string) error {
	pacer := storage.NewPacerFromConfig(ic.cfg.Engine, false, nil)
	if ic.client != nil && ic.item.TargetDirID != "" {
		if rc, ok := ic.client.(storage.FileReplaceClient); ok {
			if _, err := rc.ReplaceFile(ctx, ic.item.TargetDirID, fileName, data, storage.NormalizeOverwritePolicy(policy), pacer); err != nil {
				return err
			}
			return nil
		}
		if up, ok := ic.client.(storage.FileUploadClient); ok {
			if _, err := storage.ReplaceFile(ctx, ic.client, up, ic.item.TargetDirID, fileName, data, storage.NormalizeOverwritePolicy(policy), pacer); err != nil {
				return err
			}
			return nil
		}
	}
	art := effectiveArtworkConfig(ic.cfg, ic.item.CategoryID)
	_, _, fatalErr := s.deliverFile(ctx, ic, art, fileName, data, policy)
	return fatalErr
}
