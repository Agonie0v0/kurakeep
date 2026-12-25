package library

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"slices"
	"strings"

	"github.com/Agonie0v0/kurakeep/internal/artwork"
	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/cover"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/metadata"
	"github.com/Agonie0v0/kurakeep/internal/nfo"
	"github.com/Agonie0v0/kurakeep/internal/scraper"
	"github.com/Agonie0v0/kurakeep/internal/storage"
	"github.com/Agonie0v0/kurakeep/internal/subtitle"
)

// BackfillOptions selects which items and missing asset kinds to backfill.
type BackfillOptions struct {
	RootID          int64    `json:"root_id"`
	CategoryID      string   `json:"category_id"`
	ItemIDs         []int64  `json:"item_ids"`
	Kinds           []string `json:"kinds"` // nfo | poster | thumb | fanart | extrafanart | trailer | subtitle
	Limit           int      `json:"limit"`
	OverwritePolicy string   `json:"overwrite_policy"`
}

// BackfillProgress reports live progress for an active or completed backfill run.
type BackfillProgress struct {
	Running    bool   `json:"running"`
	Total      int    `json:"total"`
	Done       int    `json:"done"`
	Succeeded  int    `json:"succeeded"`
	Partial    int    `json:"partial"`
	Failed     int    `json:"failed"`
	Current    string `json:"current,omitempty"`
	StartedAt  int64  `json:"started_at,omitempty"`
	FinishedAt int64  `json:"finished_at,omitempty"`
}

// BackfillRunResult summarizes a backfill execution including created scrape_jobs.
type BackfillRunResult struct {
	Progress BackfillProgress `json:"progress"`
	Jobs     []db.ScrapeJob   `json:"jobs"`
}

type jobStepState struct {
	Kinds           []string          `json:"kinds"`
	OverwritePolicy string            `json:"overwrite_policy"`
	Steps           map[string]string `json:"steps"` // step -> done | failed | skipped
	Errors          map[string]string `json:"errors,omitempty"`
	Movie           *metadata.Movie   `json:"movie,omitempty"`
}

// GetBackfillSummary counts indexed items missing each asset kind (nfo, poster, thumb, fanart, extrafanart, trailer, subtitle).
func (s *Service) GetBackfillSummary(ctx context.Context, rootID int64, categoryID string) (db.MissingAssetSummary, error) {
	return s.db.GetMissingAssetsSummary(ctx, rootID, categoryID)
}

// GetBackfillProgress returns the current or most recent backfill progress snapshot.
func (s *Service) GetBackfillProgress() BackfillProgress {
	s.backfillMu.Lock()
	defer s.backfillMu.Unlock()
	return s.backfill
}

// ListJobs lists scrape/backfill jobs filtered by status.
func (s *Service) ListJobs(ctx context.Context, status string, limit int) ([]db.ScrapeJob, error) {
	return s.db.ListScrapeJobs(ctx, status, limit)
}

// RunBackfill discovers items missing requested assets, creates scrape_jobs, records per-step
// results, and executes backfill synchronously. Use RetryJob(ctx, jobID) to retry failed steps only.
func (s *Service) RunBackfill(ctx context.Context, opts BackfillOptions) (*BackfillRunResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	s.backfillMu.Lock()
	if s.backfill.Running {
		s.backfillMu.Unlock()
		return nil, fmt.Errorf("%w: backfill already running", ErrBusy)
	}
	bctx, cancel := context.WithCancel(ctx)
	s.backfillStop = cancel
	s.backfill = BackfillProgress{Running: true, StartedAt: s.now().Unix()}
	s.backfillMu.Unlock()
	return s.runBackfillLockedState(bctx, cancel, opts)
}

// StartBackfillAsync validates that no backfill is running under backfillMu, marks Running=true
// synchronously, and launches the backfill job in a background goroutine.
func (s *Service) StartBackfillAsync(ctx context.Context, opts BackfillOptions) (BackfillProgress, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	s.backfillMu.Lock()
	if s.backfill.Running {
		s.backfillMu.Unlock()
		return BackfillProgress{}, fmt.Errorf("%w: backfill already running", ErrBusy)
	}
	bctx, cancel := context.WithCancel(ctx)
	progress := BackfillProgress{Running: true, StartedAt: s.now().Unix()}
	s.backfillStop = cancel
	s.backfill = progress
	s.backfillMu.Unlock()

	go func() {
		_, _ = s.runBackfillLockedState(bctx, cancel, opts)
	}()
	return progress, nil
}

func (s *Service) runBackfillLockedState(bctx context.Context, cancel context.CancelFunc, opts BackfillOptions) (*BackfillRunResult, error) {
	defer func() {
		cancel()
		s.backfillMu.Lock()
		s.backfill.Running = false
		s.backfill.Current = ""
		s.backfill.FinishedAt = s.now().Unix()
		s.backfillStop = nil
		s.backfillMu.Unlock()
	}()

	kinds := normalizeBackfillKinds(opts.Kinds)
	items, err := s.selectBackfillItems(bctx, opts, kinds)
	if err != nil {
		return nil, err
	}

	s.backfillMu.Lock()
	s.backfill.Total = len(items)
	s.backfillMu.Unlock()

	policy := strings.TrimSpace(opts.OverwritePolicy)
	if policy == "" {
		policy = config.OverwriteFillMissing
	}

	jobs := make([]db.ScrapeJob, 0, len(items))
	for _, it := range items {
		if bctx.Err() != nil {
			return &BackfillRunResult{Progress: s.GetBackfillProgress(), Jobs: jobs}, bctx.Err()
		}
		s.backfillMu.Lock()
		s.backfill.Current = firstNonEmpty(it.Number, it.Title, it.ItemKey)
		s.backfillMu.Unlock()

		missing := s.missingKindsForItem(bctx, it.ID, kinds)
		if len(missing) == 0 && len(opts.ItemIDs) == 0 {
			s.backfillMu.Lock()
			s.backfill.Done++
			s.backfill.Succeeded++
			s.backfillMu.Unlock()
			continue
		}
		if len(missing) == 0 {
			missing = slices.Clone(kinds)
		}

		steps := map[string]string{"scrape": "pending"}
		for _, k := range missing {
			steps[k] = "pending"
		}
		state := jobStepState{
			Kinds:           missing,
			OverwritePolicy: policy,
			Steps:           steps,
			Errors:          map[string]string{},
		}
		rawState, _ := json.Marshal(state)
		job := &db.ScrapeJob{
			JobKey:      fmt.Sprintf("backfill:%d:%d", it.ID, s.now().UnixNano()),
			MediaItemID: it.ID,
			SourceKey:   it.ItemKey,
			Number:      it.Number,
			CategoryID:  it.CategoryID,
			Status:      "running",
			Step:        "scrape",
			Attempts:    1,
			MaxAttempts: 3,
			ResultJSON:  string(rawState),
		}
		if cerr := s.db.CreateScrapeJob(bctx, job); cerr != nil {
			return &BackfillRunResult{Progress: s.GetBackfillProgress(), Jobs: jobs}, cerr
		}

		s.executeJobSteps(bctx, job, &state)
		updatedJob, _ := s.db.GetScrapeJob(bctx, job.ID)
		if updatedJob != nil {
			*job = *updatedJob
		}
		jobs = append(jobs, *job)

		s.backfillMu.Lock()
		s.backfill.Done++
		switch job.Status {
		case "done":
			s.backfill.Succeeded++
		case "partial_assets":
			s.backfill.Partial++
		default:
			s.backfill.Failed++
		}
		s.backfillMu.Unlock()

		if job.ErrorMsg != "" && bctx.Err() != nil {
			return &BackfillRunResult{Progress: s.GetBackfillProgress(), Jobs: jobs}, bctx.Err()
		}
	}

	return &BackfillRunResult{Progress: s.GetBackfillProgress(), Jobs: jobs}, nil
}

// RetryJob retries ONLY the failed (or pending) steps of a failed / partial_assets scrape job,
// leaving previously completed steps untouched.
func (s *Service) RetryJob(ctx context.Context, jobID int64) (*db.ScrapeJob, error) {
	if jobID <= 0 {
		return nil, fmt.Errorf("%w: job id", ErrInvalidArgument)
	}
	job, err := s.db.GetScrapeJob(ctx, jobID)
	if err != nil {
		if isNoRows(err) {
			return nil, fmt.Errorf("%w: scrape job %d", ErrNotFound, jobID)
		}
		return nil, err
	}
	if err := s.db.IncrementScrapeJobAttempt(ctx, jobID); err != nil {
		return nil, err
	}
	var state jobStepState
	if strings.TrimSpace(job.ResultJSON) != "" {
		_ = json.Unmarshal([]byte(job.ResultJSON), &state)
	}
	if state.Steps == nil {
		state.Steps = map[string]string{}
	}
	if state.Errors == nil {
		state.Errors = map[string]string{}
	}
	if len(state.Kinds) == 0 && job.FailedStep != "" {
		for _, part := range strings.Split(job.FailedStep, ",") {
			p := strings.TrimSpace(part)
			if p != "" && p != "scrape" {
				state.Kinds = append(state.Kinds, p)
			}
		}
	}
	if state.OverwritePolicy == "" {
		state.OverwritePolicy = config.OverwriteFillMissing
	}

	s.executeJobSteps(ctx, job, &state)
	return s.db.GetScrapeJob(ctx, jobID)
}

func (s *Service) executeJobSteps(ctx context.Context, job *db.ScrapeJob, state *jobStepState) {
	ic, err := s.itemCtx(ctx, job.MediaItemID)
	if err != nil {
		state.Steps["scrape"] = "failed"
		state.Errors["scrape"] = err.Error()
		s.persistJobState(ctx, job.ID, "failed", "scrape", "scrape", err.Error(), "", state)
		return
	}
	defer ic.close()

	var traces []metadata.ProviderTrace
	didScrape := false
	canScrape := shouldScrapeMetadataForItem(ic.cfg, ic.item)
	if state.Steps["scrape"] != "done" && state.Steps["scrape"] != "skipped" {
		if !canScrape {
			state.Steps["scrape"] = "skipped"
			delete(state.Errors, "scrape")
		} else if needsMetadataScrape(ic.item, state) {
			eng, eerr := s.opts.ScraperFactory(ic.cfg)
			if eerr != nil {
				state.Steps["scrape"] = "failed"
				state.Errors["scrape"] = eerr.Error()
				s.persistJobState(ctx, job.ID, "failed", "scrape", "scrape", eerr.Error(), "", state)
				return
			}
			num := firstNonEmpty(ic.item.Number, ic.item.OriginalNumber, ic.item.Title)
			sr, serr := eng.ScrapeByNumber(ctx, num, &scraper.ScrapeOptions{
				Dir:          ic.item.TargetDir,
				Existing:     itemToMetadataMovie(ic.item),
				LockedFields: slices.Clone(ic.item.LockedFields),
			})
			if sr != nil {
				traces = sr.Traces
			}
			if serr != nil {
				state.Steps["scrape"] = "failed"
				state.Errors["scrape"] = serr.Error()
				tracesRaw, _ := json.Marshal(traces)
				s.persistJobState(ctx, job.ID, "failed", "scrape", "scrape", serr.Error(), string(tracesRaw), state)
				return
			}
			if sr != nil && sr.Conflict {
				state.Steps["scrape"] = "failed"
				state.Errors["scrape"] = sr.ConflictReason
				tracesRaw, _ := json.Marshal(traces)
				s.persistJobState(ctx, job.ID, "needs_review", "scrape", "scrape", sr.ConflictReason, string(tracesRaw), state)
				return
			}
			if sr != nil {
				didScrape = true
				cp := sr.Movie
				state.Movie = &cp
				applyMovieToItemRespectingLocks(ic.item, &cp)
				_ = s.db.UpsertMediaItem(ctx, ic.item)
				if !nfo.IsLocked(ic.item.LockedFields, "actors") && len(ic.item.Actors) > 0 {
					s.syncActorsFromItem(ctx, ic.item.ID, ic.item.Actors)
				}
			}
			state.Steps["scrape"] = "done"
			delete(state.Errors, "scrape")
		} else {
			state.Steps["scrape"] = "done"
			delete(state.Errors, "scrape")
		}
	}

	mv := state.Movie
	hasScrapedMovie := didScrape || mv != nil
	if mv == nil {
		mv = itemToMetadataMovie(ic.item)
	}
	art := effectiveArtworkConfig(ic.cfg, ic.item.CategoryID)
	opts := artworkOptsForItem(art, ic.item)

	var (
		posterImg        image.Image
		fanartImg        image.Image
		posterURL        string
		fanartURL        string
		imgWarnings      []string
		localFallbackErr error
		imgFetched       bool
	)
	ensureImages := func() {
		if imgFetched {
			return
		}
		imgFetched = true
		if canScrape || strings.TrimSpace(mv.PosterURL) != "" || strings.TrimSpace(mv.CoverURL) != "" || strings.TrimSpace(mv.ThumbURL) != "" {
			posterImg, fanartImg, posterURL, fanartURL, imgWarnings = s.fetchRemoteArtworkImages(ctx, ic.cfg, mv, art.PreferHDPoster)
		}
		// Fallback to existing local/cached poster or fanart so clean-pipeline items (or items
		// that already have poster/fanart on disk) can derive missing thumb/poster/fanart offline.
		recordLocalErr := func(kind string, err error) {
			if err == nil {
				return
			}
			if localFallbackErr == nil || errors.Is(localFallbackErr, ErrNotFound) || !errors.Is(err, ErrNotFound) {
				localFallbackErr = fmt.Errorf("local %s: %w", kind, err)
			}
		}
		if posterImg == nil {
			b, _, gerr := s.GetArtworkBytes(ctx, ic.item.ID, "poster")
			if gerr != nil {
				recordLocalErr("poster", gerr)
			} else if len(b) > 0 {
				if decoded, derr := artwork.DecodeImage(b); derr == nil {
					posterImg = decoded
				} else {
					recordLocalErr("poster", derr)
				}
			}
		}
		if fanartImg == nil {
			for _, fallbackKind := range []string{"fanart", "thumb"} {
				b, _, gerr := s.GetArtworkBytes(ctx, ic.item.ID, fallbackKind)
				if gerr != nil {
					recordLocalErr(fallbackKind, gerr)
					continue
				}
				if len(b) > 0 {
					if decoded, derr := artwork.DecodeImage(b); derr == nil {
						fanartImg = decoded
						break
					} else {
						recordLocalErr(fallbackKind, derr)
					}
				}
			}
		}
		if posterImg != nil || fanartImg != nil {
			localFallbackErr = nil
		}
	}

	// Execute non-NFO asset steps first so newly backfilled poster/thumb/fanart/trailer
	// are accurately recorded when rendering movie.nfo in the same run.
	orderedKinds := make([]string, 0, len(state.Kinds))
	hasNFO := false
	for _, kind := range state.Kinds {
		if kind == "nfo" {
			hasNFO = true
			continue
		}
		orderedKinds = append(orderedKinds, kind)
	}
	if hasNFO {
		orderedKinds = append(orderedKinds, "nfo")
	}

	for _, kind := range orderedKinds {
		if state.Steps[kind] == "done" || state.Steps[kind] == "skipped" {
			continue
		}
		if ctx.Err() != nil {
			state.Steps[kind] = "failed"
			state.Errors[kind] = ctx.Err().Error()
			break
		}
		if !canScrape && (kind == "extrafanart" || kind == "trailer" || kind == "subtitle") {
			state.Steps[kind] = "skipped"
			delete(state.Errors, kind)
			continue
		}
		var stepErr error
		switch kind {
		case "poster":
			ensureImages()
			if posterImg == nil && fanartImg == nil {
				stepErr = formatArtworkMissingErr("poster", canScrape, imgWarnings, localFallbackErr)
			} else {
				rendered, rerr := artwork.RenderArtwork(posterImg, fanartImg, opts)
				if rerr != nil {
					stepErr = rerr
				} else {
					cacheFile := s.saveArtworkCache(ic.item.ID, rendered.PosterJPEG, rendered.FanartJPEG)
					del, warns, fErr := s.deliverFile(ctx, ic, art, "poster.jpg", rendered.PosterJPEG, state.OverwritePolicy)
					if fErr != nil {
						stepErr = fErr
					} else if len(del) == 0 {
						stepErr = fmt.Errorf("%s", firstNonEmpty(strings.Join(warns, "; "), "poster delivery skipped"))
					} else {
						s.recordArtworkDelivery(ctx, ic, del, "poster.jpg", rendered.PosterJPEG, "poster", "poster", posterURL, cacheFile, ic.item.Provider, opts.PosterWidth, opts.PosterHeight)
					}
				}
			}
		case "thumb":
			ensureImages()
			if posterImg == nil && fanartImg == nil {
				stepErr = formatArtworkMissingErr("thumb", canScrape, imgWarnings, localFallbackErr)
			} else {
				rendered, rerr := artwork.RenderArtwork(posterImg, fanartImg, opts)
				if rerr != nil {
					stepErr = rerr
				} else {
					del, warns, fErr := s.deliverFile(ctx, ic, art, "thumb.jpg", rendered.ThumbJPEG, state.OverwritePolicy)
					if fErr != nil {
						stepErr = fErr
					} else if len(del) == 0 {
						stepErr = fmt.Errorf("%s", firstNonEmpty(strings.Join(warns, "; "), "thumb delivery skipped"))
					} else {
						s.recordArtworkDelivery(ctx, ic, del, "thumb.jpg", rendered.ThumbJPEG, "thumb", "thumb", fanartURL, "", ic.item.Provider, opts.ThumbWidth, opts.ThumbHeight)
					}
				}
			}
		case "fanart":
			ensureImages()
			if posterImg == nil && fanartImg == nil {
				stepErr = formatArtworkMissingErr("fanart", canScrape, imgWarnings, localFallbackErr)
			} else {
				rendered, rerr := artwork.RenderArtwork(posterImg, fanartImg, opts)
				if rerr != nil {
					stepErr = rerr
				} else {
					del, warns, fErr := s.deliverFile(ctx, ic, art, "fanart.jpg", rendered.FanartJPEG, state.OverwritePolicy)
					if fErr != nil {
						stepErr = fErr
					} else if len(del) == 0 {
						stepErr = fmt.Errorf("%s", firstNonEmpty(strings.Join(warns, "; "), "fanart delivery skipped"))
					} else {
						if s.cover != nil && len(rendered.FanartJPEG) > 0 {
							var existingPoster []byte
							if b, err := s.cover.ReadCache(cover.CachePosterName(cacheKeyID(ic.item.ID))); err == nil && len(b) > 0 {
								existingPoster = b
							} else if ic.item.HistoryID > 0 {
								if b, err := s.cover.ReadCache(cover.CachePosterName(ic.item.HistoryID)); err == nil && len(b) > 0 {
									existingPoster = b
								}
							}
							if len(existingPoster) > 0 {
								s.saveArtworkCache(ic.item.ID, existingPoster, rendered.FanartJPEG)
							}
						}
						s.recordArtworkDelivery(ctx, ic, del, "fanart.jpg", rendered.FanartJPEG, "fanart", "fanart", fanartURL, "", ic.item.Provider, opts.FanartWidth, opts.FanartHeight)
					}
				}
			}
		case "extrafanart":
			if len(mv.ExtraFanart) == 0 {
				stepErr = fmt.Errorf("no extrafanart URLs available")
			} else if dl := s.effectiveArtworkDownloader(ic.cfg); dl != nil {
				extras, errs := dl.DownloadExtraFanart(ctx, mv.ExtraFanart, max(1, art.MaxExtrafanart), 400, 200)
				if len(extras) == 0 && len(errs) > 0 {
					stepErr = errs[0]
				}
				for _, ex := range extras {
					rel := "extrafanart/" + ex.Name
					del, _, fErr := s.deliverFile(ctx, ic, art, rel, ex.Data, state.OverwritePolicy)
					if fErr != nil {
						stepErr = fErr
						break
					}
					s.recordArtworkDelivery(ctx, ic, del, rel, ex.Data, "extrafanart", ex.Name, ex.SourceURL, "", ic.item.Provider, ex.Width, ex.Height)
				}
			} else {
				stepErr = fmt.Errorf("extrafanart downloader unavailable")
			}
		case "trailer":
			trailerFetcher := s.effectiveTrailerFetcher(ic.cfg)
			if strings.TrimSpace(mv.TrailerURL) == "" || trailerFetcher == nil {
				stepErr = fmt.Errorf("no trailer URL available")
			} else {
				data, ext, derr := trailerFetcher.DownloadTrailer(ctx, mv.TrailerURL, 0)
				if derr != nil {
					stepErr = derr
				} else {
					if ext == "" {
						ext = ".mp4"
					}
					rel := "trailer" + ext
					del, warns, fErr := s.deliverFile(ctx, ic, art, rel, data, state.OverwritePolicy)
					if fErr != nil {
						stepErr = fErr
					} else if len(del) == 0 {
						stepErr = fmt.Errorf("%s", firstNonEmpty(strings.Join(warns, "; "), "trailer delivery skipped"))
					} else {
						s.recordArtworkDelivery(ctx, ic, del, rel, data, "trailer", "trailer", mv.TrailerURL, "", ic.item.Provider, 0, 0)
					}
				}
			}
		case "nfo":
			existingAssets, _ := s.db.ListMediaAssets(ctx, ic.item.ID)
			hasKind := func(k string) bool {
				if state.Steps[k] == "done" {
					return true
				}
				for _, a := range existingAssets {
					if strings.EqualFold(a.Kind, k) && strings.EqualFold(a.Status, "present") {
						return true
					}
				}
				return false
			}
			var incomingDoc *nfo.Document
			if hasScrapedMovie {
				incomingDoc = movieToNFODoc(mv, hasKind("poster"), hasKind("thumb"), hasKind("fanart"), hasKind("trailer"))
			} else {
				incomingDoc = itemToNFODoc(ic.item)
				if hasKind("poster") {
					incomingDoc.Poster = "poster.jpg"
					incomingDoc.Thumb = "poster.jpg"
				}
				if hasKind("thumb") {
					incomingDoc.Thumb = "thumb.jpg"
				}
				if hasKind("fanart") {
					incomingDoc.Fanart = []string{"fanart.jpg"}
				}
				if hasKind("trailer") {
					incomingDoc.Trailer = "trailer.mp4"
				}
			}
			existingDoc := s.loadExistingNFODoc(ctx, ic)
			merged := nfo.MergeLocked(existingDoc, incomingDoc, ic.item.LockedFields)
			xmlBytes, merr := nfo.Render(merged)
			if merr != nil {
				stepErr = merr
			} else {
				delRes, nerr := s.persistAndDeliverNFO(ctx, ic, xmlBytes, state.OverwritePolicy)
				if nerr != nil {
					stepErr = nerr
				} else if delRes != nil && len(delRes.WrittenTargets) == 0 {
					nfoFileName := s.nfoFileNameForItem(ctx, ic)
					stepErr = fmt.Errorf("%s", firstNonEmpty(strings.Join(delRes.Warnings, "; "), nfoFileName+" delivery skipped"))
				}
			}
		case "subtitle":
			langs := slices.Clone(ic.cfg.Subtitle.PreferredLangs)
			canAutoTranslate := ic.cfg.Subtitle.AutoTranslate && ic.cfg.Translator.Enabled
			if canAutoTranslate {
				langs = ensureFallbackForeignLangs(langs)
			}
			cands, _, serr := s.SearchOnlineSubtitles(ctx, ic.item.ID, SubtitleSearchQuery{
				Number: firstNonEmpty(ic.item.Number, mv.Number),
				Title:  firstNonEmpty(ic.item.OriginalTitle, ic.item.Title, mv.Title),
				Langs:  langs,
				Year:   ic.item.Year,
			})
			if serr != nil {
				stepErr = serr
			} else if len(cands) == 0 {
				stepErr = subtitle.ErrEmpty
			} else {
				trModeDef := firstNonEmpty(ic.cfg.Subtitle.TranslateMode, subtitle.TranslateModeZhHans)
				ordered := rankMatchedSubtitleCandidates(cands, true, trModeDef)
				if !canAutoTranslate {
					for i := range ordered {
						ordered[i].translateMode = subtitle.TranslateModeNone
					}
				}
				limit := len(ordered)
				if limit > maxSubtitleCandidateAttempts {
					limit = maxSubtitleCandidateAttempts
				}
				var lastErr error
				succeeded := false
				for i := 0; i < limit; i++ {
					if ctx.Err() != nil {
						lastErr = ctx.Err()
						break
					}
					_, derr := s.DownloadSubtitle(ctx, ic.item.ID, ordered[i].result, SubtitleDownloadOptions{
						OverwritePolicy: state.OverwritePolicy,
						TranslateMode:   ordered[i].translateMode,
					})
					if derr == nil {
						succeeded = true
						break
					}
					lastErr = derr
					if errors.Is(derr, storage.ErrAlreadyExists) || ctx.Err() != nil {
						break
					}
				}
				if !succeeded {
					stepErr = lastErr
				}
			}
		}

		if stepErr != nil {
			state.Steps[kind] = "failed"
			state.Errors[kind] = stepErr.Error()
			if kind != "nfo" {
				existingAssets, _ := s.db.ListMediaAssets(ctx, ic.item.ID)
				alreadyPresent := false
				for _, a := range existingAssets {
					if strings.EqualFold(a.Kind, kind) && strings.EqualFold(a.Status, "present") {
						alreadyPresent = true
						break
					}
				}
				if !alreadyPresent {
					s.recordAssetWithMeta(ctx, ic.item.ID, kind, kind, "", "", "", "", "failed", ic.item.Provider, stepErr.Error(), 0, 0, 0, 0, "")
				}
			}
			if isFatal(stepErr) {
				break
			}
		} else {
			state.Steps[kind] = "done"
			delete(state.Errors, kind)
		}
	}

	var failedSteps, errMsgs []string
	doneCount := 0
	for _, k := range state.Kinds {
		if state.Steps[k] == "done" || state.Steps[k] == "skipped" {
			doneCount++
		} else {
			failedSteps = append(failedSteps, k)
			if msg := state.Errors[k]; msg != "" {
				errMsgs = append(errMsgs, k+": "+msg)
			}
		}
	}

	status := "done"
	lastStep := "complete"
	if len(failedSteps) > 0 {
		if doneCount > 0 {
			status = "partial_assets"
		} else {
			status = "failed"
		}
		lastStep = failedSteps[0]
	}
	tracesRaw := ""
	if len(traces) > 0 {
		if b, err := json.Marshal(traces); err == nil {
			tracesRaw = string(b)
		}
	}
	s.persistJobState(ctx, job.ID, status, lastStep, strings.Join(failedSteps, ","), strings.Join(errMsgs, "; "), tracesRaw, state)
}

func formatArtworkMissingErr(kind string, canScrape bool, remoteWarnings []string, localErr error) error {
	const maxErrRunes = 240
	hasLocalCause := localErr != nil && !errors.Is(localErr, ErrNotFound)
	if !canScrape {
		base := "非刮削分类且本地尚无可用封面图，请先抽帧或上传封面"
		if hasLocalCause {
			return fmt.Errorf("%s", truncateRunes(base+" ("+strings.TrimSpace(localErr.Error())+")", maxErrRunes))
		}
		return fmt.Errorf("%s", base)
	}

	prefix := fmt.Sprintf("no %s image URL or download failed", kind)
	reasons := make([]string, 0, 2)
	seen := make(map[string]bool, 2)
	addReason := func(raw string) {
		if len(reasons) >= 2 {
			return
		}
		s := strings.TrimSpace(raw)
		if s == "" {
			return
		}
		dedup := s
		for _, p := range []string{"download poster ", "download fanart "} {
			if strings.HasPrefix(dedup, p) {
				dedup = strings.TrimSpace(strings.TrimPrefix(dedup, p))
				break
			}
		}
		key := strings.ToLower(dedup)
		if seen[key] {
			return
		}
		seen[key] = true
		reasons = append(reasons, s)
	}
	for _, w := range remoteWarnings {
		addReason(w)
	}
	if hasLocalCause {
		addReason(localErr.Error())
	}
	if len(reasons) == 0 {
		return fmt.Errorf("%s", prefix)
	}
	return fmt.Errorf("%s", truncateRunes(prefix+": "+strings.Join(reasons, "; "), maxErrRunes))
}

func truncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	if maxRunes <= 3 {
		return string(runes[:maxRunes])
	}
	return string(runes[:maxRunes-3]) + "..."
}

func (s *Service) persistJobState(ctx context.Context, jobID int64, status, step, failedStep, errMsg, tracesJSON string, state *jobStepState) {
	resRaw, _ := json.Marshal(state)
	_ = s.db.UpdateScrapeJobProgress(ctx, jobID, status, step, failedStep, errMsg, tracesJSON, string(resRaw))
}

// shouldScrapeMetadataForItem reports whether an item belongs to a scrape pipeline or
// carries an explicit catalog number eligible for online metadata scraping.
func shouldScrapeMetadataForItem(cfg config.AppConfig, it *db.MediaItem) bool {
	if it == nil {
		return false
	}
	hasNumber := strings.TrimSpace(it.Number) != "" || strings.TrimSpace(it.OriginalNumber) != ""
	if cat, ok := cfg.CategoryByID(it.CategoryID); ok {
		switch strings.ToLower(strings.TrimSpace(cat.Pipeline)) {
		case config.PipelineScrape:
			return true
		case config.PipelineClean:
			return hasNumber
		}
	}
	if strings.EqualFold(strings.TrimSpace(it.CategoryID), "jav") {
		return true
	}
	return hasNumber
}

func needsMetadataScrape(it *db.MediaItem, state *jobStepState) bool {
	if it == nil {
		return false
	}
	if state.Movie != nil && (state.Movie.PosterURL != "" || state.Movie.CoverURL != "" || state.Movie.Title != "") {
		return false
	}
	for _, k := range state.Kinds {
		switch k {
		case "poster", "thumb", "fanart", "extrafanart", "trailer":
			return true
		}
	}
	return it.Title == "" || it.Provider == ""
}

func normalizeBackfillKinds(in []string) []string {
	allowed := []string{"nfo", "poster", "thumb", "fanart", "extrafanart", "trailer", "subtitle"}
	if len(in) == 0 {
		return []string{"nfo", "poster", "thumb", "fanart"}
	}
	set := map[string]bool{}
	var out []string
	for _, k := range in {
		lk := strings.ToLower(strings.TrimSpace(k))
		if slices.Contains(allowed, lk) && !set[lk] {
			set[lk] = true
			out = append(out, lk)
		}
	}
	if len(out) == 0 {
		return []string{"nfo", "poster", "thumb", "fanart"}
	}
	return out
}

func (s *Service) selectBackfillItems(ctx context.Context, opts BackfillOptions, kinds []string) ([]db.MediaItem, error) {
	if len(opts.ItemIDs) > 0 {
		out := make([]db.MediaItem, 0, len(opts.ItemIDs))
		for _, id := range opts.ItemIDs {
			it, err := s.getItem(ctx, id)
			if err != nil {
				return nil, err
			}
			out = append(out, *it)
		}
		return out, nil
	}
	limit := opts.Limit
	if limit <= 0 {
		limit = 200
	}
	pageSize := min(limit, 500)
	filtered := make([]db.MediaItem, 0, pageSize)
	page := 1
	for len(filtered) < limit {
		items, total, err := s.db.QueryMediaItems(ctx, db.MediaFilter{
			RootID:            opts.RootID,
			CategoryID:        opts.CategoryID,
			MissingAssetKinds: kinds,
			Page:              page,
			PageSize:          pageSize,
		})
		if err != nil {
			return nil, err
		}
		if len(items) == 0 {
			break
		}
		filtered = append(filtered, items...)
		if page*pageSize >= total || len(items) < pageSize {
			break
		}
		page++
	}
	if len(filtered) > limit {
		filtered = filtered[:limit]
	}
	return filtered, nil
}

func (s *Service) missingKindsForItem(ctx context.Context, itemID int64, kinds []string) []string {
	assets, err := s.db.ListMediaAssets(ctx, itemID)
	if err != nil {
		return slices.Clone(kinds)
	}
	present := map[string]bool{}
	for _, a := range assets {
		if strings.EqualFold(a.Status, "present") {
			present[strings.ToLower(a.Kind)] = true
		}
	}
	var missing []string
	for _, k := range kinds {
		if !present[k] {
			missing = append(missing, k)
		}
	}
	return missing
}
