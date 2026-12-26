package actor

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/config"
	"github.com/Agonie0v0/kurakeep/internal/db"
	"github.com/Agonie0v0/kurakeep/internal/emby"
)

const (
	maxSyncErrorsRecorded = 50
	defaultAvatarMaxWidth = 800
)

var (
	// ErrBackfillRunning is returned when StartEmbyBackfill is called while another backfill is active.
	ErrBackfillRunning = errors.New("Emby 演员回填任务正在运行中")
	// ErrEmbyNotConfigured is returned when Emby integration is disabled or missing BaseURL/APIKey.
	ErrEmbyNotConfigured = errors.New("Emby 未配置或未启用")
	// ErrActorNotFound is returned when the requested actor does not exist.
	ErrActorNotFound = errors.New("演员记录不存在")
)

// SingleActorEmbySyncResult captures the outcome of syncing a single actor with Emby.
type SingleActorEmbySyncResult struct {
	OK      bool     `json:"ok"`
	Status  string   `json:"status"` // synced | not_found | failed
	Pushed  bool     `json:"pushed"`
	Message string   `json:"message"`
	Actor   db.Actor `json:"actor"`
}

// EmbyBackfillOptions controls which actors are synced and whether local metadata/avatars are pushed back.
type EmbyBackfillOptions struct {
	OnlyMissing bool     `json:"only_missing"`
	Limit       int      `json:"limit"`
	PushToEmby  bool     `json:"push_to_emby"`
	EmbyItemID  string   `json:"emby_item_id,omitempty"`
	ActorNames  []string `json:"actor_names,omitempty"`
}

// EmbySyncStatus captures progress and diagnostics of the Emby actor backfill worker.
type EmbySyncStatus struct {
	Running    bool     `json:"running"`
	Total      int      `json:"total"`
	Done       int      `json:"done"`
	Synced     int      `json:"synced"`
	NotFound   int      `json:"not_found"`
	Failed     int      `json:"failed"`
	Errors     []string `json:"errors"`
	StartedAt  int64    `json:"started_at"`
	FinishedAt int64    `json:"finished_at"`
	Current    string   `json:"current"`
}

// StartEmbyBackfill starts an asynchronous queue synchronizing actors with Emby.
// Only one backfill job may run at a time (returns ErrBackfillRunning otherwise).
func (s *Service) StartEmbyBackfill(ctx context.Context, opts EmbyBackfillOptions) (EmbySyncStatus, error) {
	if err := s.ensureDB(); err != nil {
		return EmbySyncStatus{}, err
	}

	runCtx, cancel := context.WithCancel(context.Background())
	doneCh := make(chan struct{})

	s.syncMu.Lock()
	if s.syncStatus.Running {
		snap := s.copySyncStatusLocked()
		s.syncMu.Unlock()
		cancel()
		return snap, ErrBackfillRunning
	}
	s.syncStatus = EmbySyncStatus{
		Running:   true,
		Errors:    []string{},
		StartedAt: time.Now().Unix(),
	}
	s.syncCancel = cancel
	s.syncDoneCh = doneCh
	s.syncMu.Unlock()

	failSetup := func(err error) (EmbySyncStatus, error) {
		cancel()
		s.syncMu.Lock()
		s.syncStatus.Running = false
		s.syncStatus.FinishedAt = time.Now().Unix()
		s.syncStatus.Current = ""
		s.syncCancel = nil
		s.syncDoneCh = nil
		snap := s.copySyncStatusLocked()
		s.syncMu.Unlock()
		close(doneCh)
		return snap, err
	}

	var cfg config.AppConfig
	if s.loadConfig != nil {
		loaded, err := s.loadConfig(ctx)
		if err != nil {
			return failSetup(err)
		}
		cfg = loaded
	}

	var embyClient EmbyClient
	if s.embyFactory != nil {
		embyClient = s.embyFactory(cfg)
	}
	if embyClient == nil || !embyClient.Configured() {
		return failSetup(ErrEmbyNotConfigured)
	}

	targetNormSet := make(map[string]bool)
	hintPersonIDByNorm := make(map[string]string)
	targetPersonIDs := make(map[string]bool)

	for _, rawName := range opts.ActorNames {
		if norm := db.NormalizeActorName(rawName); norm != "" {
			targetNormSet[norm] = true
		}
	}

	if itemID := strings.TrimSpace(opts.EmbyItemID); itemID != "" {
		_, _ = s.SyncFromLibrary(ctx)
		people, perr := embyClient.GetItemPeople(ctx, itemID)
		if perr != nil {
			return failSetup(perr)
		}
		existingActors, listErr := s.db.ListActors(ctx, "", "", 0, 0)
		if listErr != nil {
			return failSetup(listErr)
		}
		actorByNormOrAlias := make(map[string]db.Actor, len(existingActors)*2)
		for _, ea := range existingActors {
			if ea.NormalizedName != "" {
				actorByNormOrAlias[ea.NormalizedName] = ea
			}
			for _, al := range ea.Aliases {
				if na := db.NormalizeActorName(al); na != "" {
					if _, ok := actorByNormOrAlias[na]; !ok {
						actorByNormOrAlias[na] = ea
					}
				}
			}
		}

		for _, p := range people {
			t := strings.TrimSpace(p.Type)
			if t != "" && !strings.EqualFold(t, "Actor") {
				continue
			}
			cleanName := strings.TrimSpace(p.Name)
			norm := db.NormalizeActorName(cleanName)
			if norm == "" {
				continue
			}
			targetNormSet[norm] = true
			pid := strings.TrimSpace(p.ID)
			if pid != "" {
				hintPersonIDByNorm[norm] = pid
				targetPersonIDs[pid] = true
			}
			if existing, ok := actorByNormOrAlias[norm]; !ok {
				newActor := &db.Actor{
					Name:         cleanName,
					EmbyPersonID: pid,
				}
				if uerr := s.db.UpsertActor(ctx, newActor); uerr != nil {
					return failSetup(uerr)
				}
				actorByNormOrAlias[norm] = *newActor
			} else if existing.EmbyPersonID == "" && pid != "" {
				existing.EmbyPersonID = pid
				_ = s.db.UpsertActor(ctx, &existing)
			}
		}
	}

	actors, err := s.db.ListActors(ctx, "", "", 0, 0)
	if err != nil {
		return failSetup(err)
	}

	targeted := strings.TrimSpace(opts.EmbyItemID) != "" || len(opts.ActorNames) > 0
	if len(opts.ActorNames) > 0 {
		presentNorm := make(map[string]bool, len(actors)*2)
		for _, a := range actors {
			if a.NormalizedName != "" {
				presentNorm[a.NormalizedName] = true
			}
			for _, al := range a.Aliases {
				if na := db.NormalizeActorName(al); na != "" {
					presentNorm[na] = true
				}
			}
		}
		needReload := false
		for _, rawName := range opts.ActorNames {
			cleanName := strings.TrimSpace(rawName)
			norm := db.NormalizeActorName(cleanName)
			if norm != "" && !presentNorm[norm] {
				if uerr := s.db.UpsertActor(ctx, &db.Actor{Name: cleanName}); uerr == nil {
					presentNorm[norm] = true
					needReload = true
				}
			}
		}
		if needReload {
			if refreshed, rerr := s.db.ListActors(ctx, "", "", 0, 0); rerr == nil {
				actors = refreshed
			}
		}
	}

	queue := make([]db.Actor, 0, len(actors))
	for _, a := range actors {
		if targeted {
			matched := targetNormSet[a.NormalizedName] || (a.EmbyPersonID != "" && targetPersonIDs[a.EmbyPersonID])
			if !matched {
				for _, al := range a.Aliases {
					if targetNormSet[db.NormalizeActorName(al)] {
						matched = true
						break
					}
				}
			}
			if !matched {
				continue
			}
			if a.EmbyPersonID == "" {
				if pid := hintPersonIDByNorm[a.NormalizedName]; pid != "" {
					a.EmbyPersonID = pid
				}
			}
		}
		if opts.OnlyMissing && !opts.PushToEmby && s.isActorEmbyComplete(a) {
			continue
		}
		queue = append(queue, a)
	}
	if opts.Limit > 0 && len(queue) > opts.Limit {
		queue = queue[:opts.Limit]
	}

	if len(queue) == 0 {
		return failSetup(nil)
	}

	s.syncMu.Lock()
	if runCtx.Err() != nil {
		s.syncMu.Unlock()
		return failSetup(runCtx.Err())
	}
	s.syncStatus.Total = len(queue)
	snap := s.copySyncStatusLocked()
	s.syncMu.Unlock()

	go s.runEmbyBackfill(runCtx, cancel, doneCh, cfg, embyClient, queue, opts.PushToEmby, opts.OnlyMissing)
	return snap, nil
}

// GetEmbySyncStatus returns a race-free snapshot of the current or last backfill run.
func (s *Service) GetEmbySyncStatus() EmbySyncStatus {
	s.syncMu.Lock()
	defer s.syncMu.Unlock()
	return s.copySyncStatusLocked()
}

// CancelEmbyBackfill cancels an active backfill job if one is running.
func (s *Service) CancelEmbyBackfill() {
	s.syncMu.Lock()
	cancel := s.syncCancel
	s.syncMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// WaitEmbyBackfill blocks until the active backfill finishes or ctx is canceled.
func (s *Service) WaitEmbyBackfill(ctx context.Context) error {
	s.syncMu.Lock()
	doneCh := s.syncDoneCh
	s.syncMu.Unlock()
	if doneCh == nil {
		return nil
	}
	select {
	case <-doneCh:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *Service) copySyncStatusLocked() EmbySyncStatus {
	out := s.syncStatus
	if s.syncStatus.Errors == nil {
		out.Errors = []string{}
	} else {
		out.Errors = append([]string(nil), s.syncStatus.Errors...)
	}
	return out
}

func (s *Service) runEmbyBackfill(
	ctx context.Context,
	cancel context.CancelFunc,
	doneCh chan struct{},
	cfg config.AppConfig,
	client EmbyClient,
	queue []db.Actor,
	pushToEmby bool,
	onlyMissing bool,
) {
	defer func() {
		cancel()
		s.syncMu.Lock()
		s.syncStatus.Running = false
		s.syncStatus.Current = ""
		s.syncStatus.FinishedAt = time.Now().Unix()
		s.syncCancel = nil
		s.syncDoneCh = nil
		s.syncMu.Unlock()
		close(doneCh)
	}()

	for _, a := range queue {
		if ctx.Err() != nil {
			return
		}
		s.syncMu.Lock()
		s.syncStatus.Current = a.Name
		s.syncMu.Unlock()

		outcome, errMsg := s.syncSingleActorWithEmby(ctx, cfg, client, a, pushToEmby, onlyMissing)
		if ctx.Err() != nil && outcome == syncOutcomeCanceled {
			return
		}

		s.syncMu.Lock()
		s.syncStatus.Done++
		switch outcome {
		case syncOutcomeSynced:
			s.syncStatus.Synced++
		case syncOutcomeNotFound:
			s.syncStatus.NotFound++
		case syncOutcomeFailed:
			s.syncStatus.Failed++
			if errMsg != "" && len(s.syncStatus.Errors) < maxSyncErrorsRecorded {
				s.syncStatus.Errors = append(s.syncStatus.Errors, errMsg)
			}
		}
		s.syncMu.Unlock()
	}
}

type syncOutcome int

const (
	syncOutcomeSynced syncOutcome = iota
	syncOutcomeNotFound
	syncOutcomeFailed
	syncOutcomeCanceled
)

// SyncSingleActorWithEmby immediately matches a single actor against Emby, optionally pushes local
// avatar and metadata to Emby (or backfills missing local avatar/bio from Emby), and updates DB sync state.
func (s *Service) SyncSingleActorWithEmby(ctx context.Context, actorID int64, pushToEmby bool) (SingleActorEmbySyncResult, error) {
	if err := s.ensureDB(); err != nil {
		return SingleActorEmbySyncResult{}, err
	}
	if actorID <= 0 {
		return SingleActorEmbySyncResult{}, ErrInvalidActorID
	}
	a, err := s.db.GetActor(ctx, actorID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return SingleActorEmbySyncResult{}, ErrActorNotFound
		}
		return SingleActorEmbySyncResult{}, err
	}

	var cfg config.AppConfig
	if s.loadConfig != nil {
		loaded, err := s.loadConfig(ctx)
		if err != nil {
			return SingleActorEmbySyncResult{}, err
		}
		cfg = loaded
	}

	var embyClient EmbyClient
	if s.embyFactory != nil {
		embyClient = s.embyFactory(cfg)
	}
	if embyClient == nil || !embyClient.Configured() {
		return SingleActorEmbySyncResult{}, ErrEmbyNotConfigured
	}

	outcome, pushed, errMsg := s.syncSingleActorWithEmbyDetail(ctx, cfg, embyClient, *a, pushToEmby, false)
	if outcome == syncOutcomeCanceled {
		if ctx.Err() != nil {
			return SingleActorEmbySyncResult{}, ctx.Err()
		}
		return SingleActorEmbySyncResult{}, context.Canceled
	}

	actorRec := *a
	if refreshed, gerr := s.db.GetActor(ctx, actorID); gerr == nil && refreshed != nil {
		actorRec = *refreshed
	}

	switch outcome {
	case syncOutcomeNotFound:
		return SingleActorEmbySyncResult{
			OK:      false,
			Status:  "not_found",
			Pushed:  false,
			Message: "Emby 中未找到该演员（请确认 Emby 已扫入其参演影片且 NFO 包含该演员）",
			Actor:   actorRec,
		}, nil
	case syncOutcomeFailed:
		msg := strings.TrimSpace(errMsg)
		if msg == "" {
			msg = "Emby 同步失败"
		}
		return SingleActorEmbySyncResult{
			OK:      false,
			Status:  "failed",
			Pushed:  false,
			Message: msg,
			Actor:   actorRec,
		}, nil
	default:
		msg := "已与 Emby 同步完成"
		if pushed {
			msg = "已成功将演员资料与头像推送至 Emby"
		}
		return SingleActorEmbySyncResult{
			OK:      true,
			Status:  "synced",
			Pushed:  pushed,
			Message: msg,
			Actor:   actorRec,
		}, nil
	}
}

func (s *Service) syncSingleActorWithEmby(ctx context.Context, cfg config.AppConfig, client EmbyClient, a db.Actor, pushToEmby, onlyMissing bool) (syncOutcome, string) {
	outcome, _, errMsg := s.syncSingleActorWithEmbyDetail(ctx, cfg, client, a, pushToEmby, onlyMissing)
	return outcome, errMsg
}

func (s *Service) syncSingleActorWithEmbyDetail(ctx context.Context, cfg config.AppConfig, client EmbyClient, a db.Actor, pushToEmby, onlyMissing bool) (syncOutcome, bool, string) {
	person, err := s.lookupEmbyPerson(ctx, client, a)
	if err != nil {
		if ctx.Err() != nil {
			return syncOutcomeCanceled, false, ""
		}
		_ = s.db.UpdateActorEmbySync(context.Background(), a.ID, a.EmbyPersonID, "failed")
		return syncOutcomeFailed, false, fmt.Sprintf("%s: %v", a.Name, err)
	}
	if person == nil {
		_ = s.db.UpdateActorEmbySync(ctx, a.ID, "", "not_found")
		return syncOutcomeNotFound, false, ""
	}

	hadLocalBio := strings.TrimSpace(a.Bio) != ""
	hadLocalAvatar := s.hasLocalAvatar(a.ID, a.AvatarCache)
	extra, _ := s.getActorExtra(ctx, a.ID)

	var (
		actorUpdated     bool
		extraUpdated     bool
		pulledEmbyAvatar bool
		pushedToEmby     bool
		fetchImgErr      error
		firstErr         error
	)

	if !hadLocalBio && strings.TrimSpace(person.Overview) != "" {
		a.Bio = strings.TrimSpace(person.Overview)
		actorUpdated = true
	}
	if extra.TMDBID == "" {
		if tmdb := findTMDBProviderID(person.ProviderIDs); tmdb != "" {
			extra.TMDBID = tmdb
			extraUpdated = true
		}
	}

	if !hadLocalAvatar && person.HasPrimaryImage {
		imgData, _, imgErr := client.FetchImageWithWidth(ctx, person.ID, "Primary", defaultAvatarMaxWidth)
		if imgErr == nil && len(imgData) > 0 {
			if saveErr := s.writeActorAvatar(a.ID, imgData); saveErr != nil {
				firstErr = saveErr
			} else {
				a.AvatarCache = s.actorAvatarRelPath(a.ID)
				actorUpdated = true
				pulledEmbyAvatar = true
			}
		} else if imgErr != nil && !errors.Is(imgErr, emby.ErrImageNotFound) {
			if ctx.Err() != nil {
				return syncOutcomeCanceled, false, ""
			}
			fetchImgErr = imgErr
		}
	}

	if !hadLocalAvatar && !pulledEmbyAvatar && strings.TrimSpace(a.AvatarURL) != "" && pushToEmby {
		if imgData, dlErr := s.downloadAvatarImage(ctx, cfg, a.AvatarURL); dlErr == nil && len(imgData) > 0 {
			if saveErr := s.saveScrapedActorAvatar(ctx, &a, a.AvatarURL, imgData); saveErr == nil {
				hadLocalAvatar = true
			}
		} else if ctx.Err() != nil {
			return syncOutcomeCanceled, false, ""
		}
	}

	if actorUpdated {
		if err := s.db.UpsertActor(ctx, &a); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if extraUpdated {
		if err := s.saveActorExtra(ctx, a.ID, extra); err != nil && firstErr == nil {
			firstErr = err
		}
	}

	if pushToEmby && firstErr == nil {
		if fetchImgErr == nil || hadLocalAvatar {
			forceOverwriteImg := fetchImgErr != nil && hadLocalAvatar
			pushed, err := s.pushActorToEmby(ctx, client, a, extra, *person, hadLocalBio, hadLocalAvatar, onlyMissing, forceOverwriteImg)
			if err != nil {
				if ctx.Err() != nil {
					return syncOutcomeCanceled, false, ""
				}
				firstErr = err
			} else {
				pushedToEmby = pushed
				if forceOverwriteImg {
					fetchImgErr = nil
				}
			}
		}
	}
	if firstErr == nil && fetchImgErr != nil {
		firstErr = fetchImgErr
	}

	if firstErr != nil {
		_ = s.db.UpdateActorEmbySync(context.Background(), a.ID, person.ID, "failed")
		return syncOutcomeFailed, false, fmt.Sprintf("%s: %v", a.Name, firstErr)
	}
	if err := s.db.UpdateActorEmbySync(ctx, a.ID, person.ID, "synced"); err != nil {
		if ctx.Err() != nil {
			return syncOutcomeCanceled, false, ""
		}
		return syncOutcomeFailed, false, fmt.Sprintf("%s: %v", a.Name, err)
	}
	return syncOutcomeSynced, pushedToEmby, ""
}

func (s *Service) lookupEmbyPerson(ctx context.Context, client EmbyClient, a db.Actor) (*emby.Person, error) {
	if pid := strings.TrimSpace(a.EmbyPersonID); pid != "" {
		p, err := client.GetPerson(ctx, pid)
		if err == nil && strings.TrimSpace(p.ID) != "" {
			return &p, nil
		}
		if err != nil && !errors.Is(err, emby.ErrPersonNotFound) {
			if ctx.Err() != nil || !emby.IsServerStatusError(err) {
				return nil, err
			}
		}
	}
	p, err := client.FindPersonByName(ctx, a.Name)
	if err != nil || p != nil {
		return p, err
	}
	for _, al := range a.Aliases {
		if clean := strings.TrimSpace(al); clean != "" {
			if ap, aerr := client.FindPersonByName(ctx, clean); aerr != nil {
				return nil, aerr
			} else if ap != nil {
				return ap, nil
			}
		}
	}
	return nil, nil
}

func (s *Service) pushActorToEmby(
	ctx context.Context,
	client EmbyClient,
	a db.Actor,
	extra ActorExtra,
	person emby.Person,
	hadLocalBio bool,
	hadLocalAvatar bool,
	onlyMissing bool,
	forceImageOverwrite bool,
) (bool, error) {
	var (
		upd          emby.PersonMetadataUpdate
		needMetaPush bool
		pushed       bool
	)
	localBio := strings.TrimSpace(a.Bio)
	embyBio := strings.TrimSpace(person.Overview)
	if hadLocalBio && localBio != embyBio && (!onlyMissing || embyBio == "") {
		upd.Overview = &localBio
		needMetaPush = true
	}
	embyTMDB := strings.TrimSpace(findTMDBProviderID(person.ProviderIDs))
	if extra.TMDBID != "" && embyTMDB != extra.TMDBID && (!onlyMissing || embyTMDB == "") {
		upd.ProviderIDs = map[string]string{"Tmdb": extra.TMDBID}
		needMetaPush = true
	}
	if needMetaPush {
		if err := client.UpdatePersonMetadata(ctx, person.ID, upd); err != nil {
			return pushed, err
		}
		pushed = true
	}

	if hadLocalAvatar && (!onlyMissing || !person.HasPrimaryImage || forceImageOverwrite) {
		imgPath := s.actorAvatarAbsPath(a.ID, a.AvatarCache)
		data, err := os.ReadFile(imgPath)
		if err != nil {
			return pushed, fmt.Errorf("读取本地头像失败: %w", err)
		}
		if len(data) > 0 {
			ct := http.DetectContentType(data)
			if !strings.HasPrefix(strings.ToLower(ct), "image/") {
				ct = "image/jpeg"
			}
			if err := client.UploadPersonImage(ctx, person.ID, "Primary", data, ct); err != nil {
				return pushed, err
			}
			pushed = true
		}
	}
	return pushed, nil
}

func (s *Service) isActorEmbyComplete(a db.Actor) bool {
	return strings.TrimSpace(a.EmbyPersonID) != "" &&
		strings.EqualFold(strings.TrimSpace(a.EmbySyncStatus), "synced") &&
		strings.TrimSpace(a.Bio) != "" &&
		s.hasLocalAvatar(a.ID, a.AvatarCache)
}

func (s *Service) hasLocalAvatar(actorID int64, avatarCache string) bool {
	if strings.TrimSpace(avatarCache) == "" {
		return false
	}
	info, err := os.Stat(s.actorAvatarAbsPath(actorID, avatarCache))
	return err == nil && !info.IsDir() && info.Size() > 0
}

func (s *Service) writeActorAvatar(actorID int64, data []byte) error {
	dst := filepath.Join(s.dataDir, "actors", fmt.Sprintf("%d.jpg", actorID))
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return fmt.Errorf("创建演员头像目录失败: %w", err)
	}
	if err := os.WriteFile(dst, data, 0o644); err != nil {
		return fmt.Errorf("写入演员头像缓存失败: %w", err)
	}
	return nil
}

// ResolveAvatarPath returns the filesystem path for an actor's cached portrait.
func (s *Service) ResolveAvatarPath(actorID int64, avatarCache string) string {
	return s.actorAvatarAbsPath(actorID, avatarCache)
}

func findTMDBProviderID(providerIDs map[string]string) string {
	for k, v := range providerIDs {
		if strings.EqualFold(strings.TrimSpace(k), "tmdb") {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
