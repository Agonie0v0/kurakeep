package emby

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
)

const (
	defaultBrowseLimit     = 50
	maxBrowseLimit         = 200
	maxEmbyImageBytes      = 16 << 20
	defaultImageMaxWidth   = 800
	maxAllowedImageWidth   = 2000
	defaultItemFieldsParam = "Path,Overview,Genres,People,Tags,Studios,ProductionYear,PremiereDate,DateCreated,RunTimeTicks,Container,MediaSources,UserData,CommunityRating,OriginalTitle,ChildCount,ParentId,IsFolder,SeriesName,ParentIndexNumber,IndexNumber"
	homeResumeFieldsParam  = "Path,MediaSources,MediaStreams,Overview,ImageTags,BackdropImageTags,UserData,RunTimeTicks,ProductionYear,OriginalTitle,DateCreated,ParentId,SeriesName,ParentIndexNumber,IndexNumber"
	homeSectionFieldsParam = "Path,MediaSources,MediaStreams,Genres,Tags,People,Overview,ImageTags,BackdropImageTags,UserData,DateCreated,ProductionYear,CommunityRating,RunTimeTicks,OriginalTitle,ParentId,SeriesName,ParentIndexNumber,IndexNumber"
	maxHomeSections        = 12
	homeSectionItemLimit   = 12
	homeResumeLimit        = 12
	homeConcurrencyLimit   = 4
)

var (
	// ErrInvalidImageParam indicates an invalid Emby itemID or image kind.
	ErrInvalidImageParam = errors.New("无效的 Emby 图片参数")
	// ErrImageNotFound indicates the requested Emby image was not found (HTTP 404 or empty).
	ErrImageNotFound = errors.New("Emby 图片不存在")

	validItemIDRegex  = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
	allowedImageKinds = map[string]string{
		"primary":  "Primary",
		"backdrop": "Backdrop",
		"thumb":    "Thumb",
	}
)

// LibraryView describes a top-level Emby library folder/view.
type LibraryView struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	CollectionType string `json:"collection_type"`
	HasPrimary     bool   `json:"has_primary,omitempty"`
	HasBackdrop    bool   `json:"has_backdrop,omitempty"`
	ItemCount      int    `json:"item_count,omitempty"`
}

// BrowseQuery specifies filtering, sorting, mode, and pagination for Emby library browsing.
type BrowseQuery struct {
	ParentID       string
	SearchTerm     string
	Limit          int
	StartIndex     int
	Mode           string // "movies" (default), "folders", or "actors"
	SortBy         string
	SortOrder      string
	Filter         string // "", "unplayed", "played", "favorite"
	Genre          string
	NameStartsWith string
	Person         string
}

// PersonRef describes a cast or crew member associated with an Emby item.
type PersonRef struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Role string `json:"role,omitempty"`
	Type string `json:"type,omitempty"`
}

// AncestorNode represents one breadcrumb ancestor folder or library view of an Emby item.
type AncestorNode struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Type string `json:"type"`
}

// ItemDetailResult wraps full metadata and breadcrumb ancestors for a single Emby item.
type ItemDetailResult struct {
	Configured bool           `json:"configured"`
	ServerURL  string         `json:"server_url"`
	Item       BrowseItem     `json:"item"`
	Ancestors  []AncestorNode `json:"ancestors"`
}

// BrowseItem represents a normalized Emby movie, video, or folder entry.
type BrowseItem struct {
	ID              string      `json:"id"`
	Name            string      `json:"name"`
	OriginalTitle   string      `json:"original_title"`
	Type            string      `json:"type"`
	ProductionYear  int         `json:"production_year"`
	Path            string      `json:"path"`
	Size            int64       `json:"size"`
	Width           int         `json:"width"`
	Height          int         `json:"height"`
	QualityTier     string      `json:"quality_tier"`
	Actors          []string    `json:"actors"`
	Tags            []string    `json:"tags"`
	CommunityRating float64     `json:"community_rating"`
	UserRating      float64     `json:"user_rating"`
	Watched         bool        `json:"watched"`
	HasPrimary      bool        `json:"has_primary"`
	HasBackdrop     bool        `json:"has_backdrop"`
	DateCreated     string      `json:"date_created"`
	WebURL          string      `json:"web_url"`
	IsFolder        bool        `json:"is_folder"`
	ChildCount      int         `json:"child_count,omitempty"`
	Overview        string      `json:"overview,omitempty"`
	RuntimeMinutes  int         `json:"runtime_minutes,omitempty"`
	Studios         []string    `json:"studios,omitempty"`
	PremiereDate    string      `json:"premiere_date,omitempty"`
	IsFavorite      bool        `json:"is_favorite"`
	PlaybackPct     float64     `json:"playback_pct,omitempty"`
	VideoCodec      string      `json:"video_codec,omitempty"`
	Container       string      `json:"container,omitempty"`
	People          []PersonRef `json:"people,omitempty"`
	ParentID        string      `json:"parent_id,omitempty"`
	SeriesName      string      `json:"series_name,omitempty"`
	SeasonNumber    int         `json:"season_number,omitempty"`
	EpisodeNumber   int         `json:"episode_number,omitempty"`
}

// HomeSection represents one Emby library shelf with its latest items.
type HomeSection struct {
	ViewID         string       `json:"view_id"`
	ViewName       string       `json:"view_name"`
	CollectionType string       `json:"collection_type,omitempty"`
	Total          int          `json:"total"`
	Items          []BrowseItem `json:"items"`
}

// HomeResult aggregates top-level views, continue-watching resume items, and per-library latest shelves.
type HomeResult struct {
	Views    []LibraryView `json:"views"`
	Resume   []BrowseItem  `json:"resume"`
	Sections []HomeSection `json:"sections"`
}

// BrowseResult bundles a page of Emby library items and the total matching count.
type BrowseResult struct {
	Items []BrowseItem `json:"items"`
	Total int          `json:"total"`
}

type httpStatusError struct {
	status int
	msg    string
}

func (e *httpStatusError) Error() string {
	return e.msg
}

func isAuthStatusErr(err error) bool {
	var se *httpStatusError
	return errors.As(err, &se) && (se.status == http.StatusUnauthorized || se.status == http.StatusForbidden)
}

// BaseURL returns the normalized Emby server base URL without secrets.
func (c *Client) BaseURL() string {
	if c == nil {
		return ""
	}
	return c.opts.BaseURL
}

func (c *Client) doGetJSON(ctx context.Context, endpoint string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("构造 Emby 请求失败: %s", c.sanitizeError(err))
	}
	req.Header.Set("X-Emby-Token", c.opts.APIKey)
	req.Header.Set("Accept", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("连接 Emby 失败: %s", c.sanitizeError(err))
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBodyBytes))
	if err != nil {
		return nil, fmt.Errorf("读取 Emby 响应失败: %s", c.sanitize(err.Error()))
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return nil, &httpStatusError{status: resp.StatusCode, msg: "Emby 认证失败，请检查 API Key 是否正确"}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, &httpStatusError{status: resp.StatusCode, msg: fmt.Sprintf("Emby 请求失败 (HTTP %d)", resp.StatusCode)}
	}
	return body, nil
}

type embyViewDTO struct {
	ID                string            `json:"Id"`
	ItemID            string            `json:"ItemId"`
	Name              string            `json:"Name"`
	CollectionType    string            `json:"CollectionType"`
	ImageTags         map[string]string `json:"ImageTags"`
	BackdropImageTags []string          `json:"BackdropImageTags"`
}

type embyViewsEnvelope struct {
	Items []embyViewDTO `json:"Items"`
}

func parseLibraryViews(body []byte) ([]LibraryView, error) {
	trimmed := strings.TrimSpace(string(body))
	if trimmed == "" {
		return []LibraryView{}, nil
	}
	var dtos []embyViewDTO
	if strings.HasPrefix(trimmed, "[") {
		if err := json.Unmarshal(body, &dtos); err != nil {
			return nil, errors.New("解析 Emby 媒体库视图失败")
		}
	} else {
		var env embyViewsEnvelope
		if err := json.Unmarshal(body, &env); err != nil {
			return nil, errors.New("解析 Emby 媒体库视图失败")
		}
		dtos = env.Items
	}

	seen := make(map[string]struct{}, len(dtos))
	views := make([]LibraryView, 0, len(dtos))
	for _, d := range dtos {
		id := strings.TrimSpace(d.ID)
		if id == "" {
			id = strings.TrimSpace(d.ItemID)
		}
		if id == "" {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		views = append(views, LibraryView{
			ID:             id,
			Name:           strings.TrimSpace(d.Name),
			CollectionType: strings.TrimSpace(d.CollectionType),
			HasPrimary:     hasImageTag(d.ImageTags, "Primary"),
			HasBackdrop:    len(d.BackdropImageTags) > 0 || hasImageTag(d.ImageTags, "Backdrop"),
		})
	}
	return views, nil
}

type embyUserPolicyDTO struct {
	IsAdministrator  bool  `json:"IsAdministrator"`
	IsDisabled       bool  `json:"IsDisabled"`
	EnableAllFolders *bool `json:"EnableAllFolders"`
}

type embyUserDTO struct {
	ID     string             `json:"Id"`
	Name   string             `json:"Name"`
	Policy *embyUserPolicyDTO `json:"Policy"`
}

func parsePreferredUserID(body []byte) string {
	trimmed := strings.TrimSpace(string(body))
	if trimmed == "" {
		return ""
	}
	var users []embyUserDTO
	if strings.HasPrefix(trimmed, "[") {
		if json.Unmarshal(body, &users) != nil {
			return ""
		}
	} else {
		var env struct {
			Items []embyUserDTO `json:"Items"`
		}
		if json.Unmarshal(body, &env) != nil {
			return ""
		}
		users = env.Items
	}

	bestID := ""
	bestTier := -1
	for _, u := range users {
		uid := strings.TrimSpace(u.ID)
		if uid == "" {
			continue
		}
		disabled := u.Policy != nil && u.Policy.IsDisabled
		isAdmin := u.Policy != nil && u.Policy.IsAdministrator
		allFolders := u.Policy == nil || u.Policy.EnableAllFolders == nil || *u.Policy.EnableAllFolders

		tier := 0
		switch {
		case !disabled && isAdmin:
			tier = 3
		case !disabled && allFolders:
			tier = 2
		case !disabled:
			tier = 1
		default:
			tier = 0
		}
		if tier > bestTier {
			bestTier = tier
			bestID = uid
			if tier == 3 {
				break
			}
		}
	}
	return bestID
}

// resolvePreferredUserID queries /Users once per Client instance and selects an enabled
// administrator user (falling back to the first unrestricted/available user).
func (c *Client) resolvePreferredUserID(ctx context.Context) (string, error) {
	c.userMu.Lock()
	if c.userResolved {
		uid := c.cachedUserID
		c.userMu.Unlock()
		return uid, nil
	}
	c.userMu.Unlock()

	body, err := c.doGetJSON(ctx, c.opts.BaseURL+"/Users")
	if err != nil {
		if isAuthStatusErr(err) {
			return "", err
		}
		var se *httpStatusError
		if errors.As(err, &se) && se.status == http.StatusNotFound {
			c.userMu.Lock()
			c.userResolved = true
			c.cachedUserID = ""
			c.userMu.Unlock()
		}
		return "", nil
	}

	uid := parsePreferredUserID(body)
	c.userMu.Lock()
	c.cachedUserID = uid
	c.userResolved = true
	c.userMu.Unlock()
	return uid, nil
}

// ListViews retrieves available top-level Emby library views with resilient endpoint fallbacks.
func (c *Client) ListViews(ctx context.Context) ([]LibraryView, error) {
	if err := c.checkReady(); err != nil {
		return nil, err
	}

	var (
		anySucceeded bool
		firstErr     error
	)
	recordAttempt := func(views []LibraryView, err error) (bool, error) {
		if err != nil {
			if isAuthStatusErr(err) {
				return false, err
			}
			if firstErr == nil {
				firstErr = err
			}
			return false, nil
		}
		anySucceeded = true
		return len(views) > 0, nil
	}

	// 1. Primary API-key-friendly endpoint
	if body, err := c.doGetJSON(ctx, c.opts.BaseURL+"/Library/MediaFolders"); err == nil {
		views, pErr := parseLibraryViews(body)
		done, authErr := recordAttempt(views, pErr)
		if authErr != nil {
			return nil, authErr
		}
		if done {
			return views, nil
		}
	} else if _, authErr := recordAttempt(nil, err); authErr != nil {
		return nil, authErr
	}

	// 2. Fallback: look up preferred admin/unrestricted user and query /Users/{id}/Views
	if uid, err := c.resolvePreferredUserID(ctx); err != nil {
		return nil, err
	} else if uid != "" {
		vBody, vErr := c.doGetJSON(ctx, c.opts.BaseURL+"/Users/"+url.PathEscape(uid)+"/Views")
		if vErr == nil {
			views, pErr := parseLibraryViews(vBody)
			done, authErr := recordAttempt(views, pErr)
			if authErr != nil {
				return nil, authErr
			}
			if done {
				return views, nil
			}
		} else if _, authErr := recordAttempt(nil, vErr); authErr != nil {
			return nil, authErr
		}
	}

	// 3. Fallback: selectable media folders / top-level collection folders
	for _, suffix := range []string{
		"/Library/SelectableMediaFolders",
		"/Items?IncludeItemTypes=CollectionFolder,Folder&Recursive=false",
	} {
		body, err := c.doGetJSON(ctx, c.opts.BaseURL+suffix)
		if err != nil {
			if _, authErr := recordAttempt(nil, err); authErr != nil {
				return nil, authErr
			}
			continue
		}
		views, pErr := parseLibraryViews(body)
		done, authErr := recordAttempt(views, pErr)
		if authErr != nil {
			return nil, authErr
		}
		if done {
			return views, nil
		}
	}

	if anySucceeded {
		return []LibraryView{}, nil
	}
	if firstErr != nil {
		return nil, firstErr
	}
	return []LibraryView{}, nil
}

type embyBrowsePerson struct {
	ID   string `json:"Id"`
	Name string `json:"Name"`
	Role string `json:"Role"`
	Type string `json:"Type"`
}

type embyStudioItem struct {
	Name string `json:"Name"`
}

func (s *embyStudioItem) UnmarshalJSON(data []byte) error {
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" || trimmed == "null" {
		*s = embyStudioItem{}
		return nil
	}
	if strings.HasPrefix(trimmed, `"`) {
		var name string
		if err := json.Unmarshal(data, &name); err != nil {
			return err
		}
		s.Name = strings.TrimSpace(name)
		return nil
	}
	var obj struct {
		Name string `json:"Name"`
	}
	if err := json.Unmarshal(data, &obj); err != nil {
		return err
	}
	s.Name = strings.TrimSpace(obj.Name)
	return nil
}

type embyMediaStream struct {
	Type   string `json:"Type"`
	Width  int    `json:"Width"`
	Height int    `json:"Height"`
	Codec  string `json:"Codec"`
}

type embyMediaSource struct {
	Path         string            `json:"Path"`
	Size         int64             `json:"Size"`
	MediaStreams []embyMediaStream `json:"MediaStreams"`
}

type embyUserData struct {
	Rating           float64 `json:"Rating"`
	Played           bool    `json:"Played"`
	IsFavorite       bool    `json:"IsFavorite"`
	PlayedPercentage float64 `json:"PlayedPercentage"`
}

type embyBrowseItemDTO struct {
	ID                string             `json:"Id"`
	ServerID          string             `json:"ServerId"`
	ParentID          string             `json:"ParentId"`
	Name              string             `json:"Name"`
	OriginalTitle     string             `json:"OriginalTitle"`
	Type              string             `json:"Type"`
	IsFolder          bool               `json:"IsFolder"`
	ChildCount        int                `json:"ChildCount"`
	MovieCount        int                `json:"MovieCount"`
	VideoCount        int                `json:"VideoCount"`
	Overview          string             `json:"Overview"`
	ProductionYear    int                `json:"ProductionYear"`
	PremiereDate      string             `json:"PremiereDate"`
	RunTimeTicks      int64              `json:"RunTimeTicks"`
	Container         string             `json:"Container"`
	Path              string             `json:"Path"`
	Width             int                `json:"Width"`
	Height            int                `json:"Height"`
	DateCreated       string             `json:"DateCreated"`
	CommunityRating   float64            `json:"CommunityRating"`
	People            []embyBrowsePerson `json:"People"`
	Tags              []string           `json:"Tags"`
	Genres            []string           `json:"Genres"`
	Studios           []embyStudioItem   `json:"Studios"`
	MediaSources      []embyMediaSource  `json:"MediaSources"`
	UserData          *embyUserData      `json:"UserData"`
	ImageTags         map[string]string  `json:"ImageTags"`
	BackdropImageTags []string           `json:"BackdropImageTags"`
	SeriesName        string             `json:"SeriesName"`
	ParentIndexNumber int                `json:"ParentIndexNumber"`
	IndexNumber       int                `json:"IndexNumber"`
}

type embyBrowseRespDTO struct {
	Items            []embyBrowseItemDTO `json:"Items"`
	TotalRecordCount int                 `json:"TotalRecordCount"`
}

var allowedSortByMap = map[string]string{
	"datecreated":     "DateCreated,SortName",
	"sortname":        "SortName",
	"premieredate":    "PremiereDate,SortName",
	"communityrating": "CommunityRating,SortName",
	"runtime":         "Runtime,SortName",
	"dateplayed":      "DatePlayed,SortName",
	"random":          "Random",
}

func resolveBrowseSortBy(raw string, foldersMode bool) string {
	key := strings.ToLower(strings.TrimSpace(raw))
	mapped, ok := allowedSortByMap[key]
	if foldersMode {
		if !ok || mapped == "" {
			return "IsFolder,SortName"
		}
		return "IsFolder," + mapped
	}
	if !ok || mapped == "" {
		return "DateCreated,SortName"
	}
	return mapped
}

func resolveBrowseSortOrder(raw, defaultOrder string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "asc", "ascending":
		return "Ascending"
	case "desc", "descending":
		return "Descending"
	default:
		return defaultOrder
	}
}

func applyBrowseFilterParams(params url.Values, query BrowseQuery) {
	if term := strings.TrimSpace(query.SearchTerm); term != "" {
		params.Set("SearchTerm", term)
	}
	switch strings.ToLower(strings.TrimSpace(query.Filter)) {
	case "unplayed":
		params.Set("Filters", "IsUnplayed")
	case "played":
		params.Set("Filters", "IsPlayed")
	case "favorite":
		params.Set("Filters", "IsFavorite")
	}
	if genre := strings.TrimSpace(query.Genre); genre != "" {
		params.Set("Genres", genre)
	}
	if person := strings.TrimSpace(query.Person); person != "" {
		params.Set("Person", person)
	}
	if starts := strings.TrimSpace(query.NameStartsWith); starts != "" {
		if starts == "#" {
			params.Set("NameLessThan", "A")
		} else {
			params.Set("NameStartsWith", starts)
		}
	}
}

// BrowseItems queries Emby items in either flat "movies" mode (default) or hierarchical "folders" mode.
func (c *Client) BrowseItems(ctx context.Context, query BrowseQuery) (BrowseResult, error) {
	if err := c.checkReady(); err != nil {
		return BrowseResult{}, err
	}

	limit := query.Limit
	if limit <= 0 {
		limit = defaultBrowseLimit
	}
	if limit > maxBrowseLimit {
		limit = maxBrowseLimit
	}
	startIndex := query.StartIndex
	if startIndex < 0 {
		startIndex = 0
	}

	mode := strings.ToLower(strings.TrimSpace(query.Mode))
	pid := strings.TrimSpace(query.ParentID)
	if mode == "actors" {
		return c.browseActors(ctx, query, limit, startIndex)
	}
	if mode == "folders" && pid == "" {
		return c.browseRootViewFolders(ctx, query, limit, startIndex)
	}

	uid, err := c.resolvePreferredUserID(ctx)
	if err != nil {
		return BrowseResult{}, err
	}

	params := url.Values{}
	params.Set("Fields", defaultItemFieldsParam)
	params.Set("Limit", strconv.Itoa(limit))
	params.Set("StartIndex", strconv.Itoa(startIndex))
	if uid != "" {
		params.Set("UserId", uid)
	}

	if mode == "folders" {
		params.Set("Recursive", "false")
		params.Set("ParentId", pid)
		params.Set("SortBy", resolveBrowseSortBy(query.SortBy, true))
		params.Set("SortOrder", resolveBrowseSortOrder(query.SortOrder, "Ascending"))
	} else {
		params.Set("Recursive", "true")
		params.Set("IncludeItemTypes", "Movie,Video,Series")
		params.Set("SortBy", resolveBrowseSortBy(query.SortBy, false))
		params.Set("SortOrder", resolveBrowseSortOrder(query.SortOrder, "Descending"))
		if pid != "" {
			params.Set("ParentId", pid)
		}
	}
	applyBrowseFilterParams(params, query)

	body, err := c.doGetJSON(ctx, c.opts.BaseURL+"/Items?"+params.Encode())
	if err != nil {
		return BrowseResult{}, err
	}

	var parsed embyBrowseRespDTO
	if err := json.Unmarshal(body, &parsed); err != nil {
		return BrowseResult{}, errors.New("解析 Emby 媒体列表失败")
	}

	items := make([]BrowseItem, 0, len(parsed.Items))
	for _, dto := range parsed.Items {
		items = append(items, c.mapBrowseItem(dto))
	}
	total := parsed.TotalRecordCount
	if total < len(items) {
		total = len(items)
	}
	return BrowseResult{
		Items: items,
		Total: total,
	}, nil
}

func (c *Client) browseActors(ctx context.Context, query BrowseQuery, limit, startIndex int) (BrowseResult, error) {
	uid, err := c.resolvePreferredUserID(ctx)
	if err != nil {
		return BrowseResult{}, err
	}

	params := url.Values{}
	params.Set("Fields", "Overview,UserData,ChildCount,PrimaryImageAspectRatio")
	params.Set("PersonTypes", "Actor")
	params.Set("Recursive", "true")
	params.Set("Limit", strconv.Itoa(limit))
	params.Set("StartIndex", strconv.Itoa(startIndex))
	if uid != "" {
		params.Set("UserId", uid)
	}
	if pid := strings.TrimSpace(query.ParentID); pid != "" {
		params.Set("ParentId", pid)
	}
	if term := strings.TrimSpace(query.SearchTerm); term != "" {
		params.Set("SearchTerm", term)
	}
	if strings.EqualFold(strings.TrimSpace(query.Filter), "favorite") {
		params.Set("Filters", "IsFavorite")
	}
	if starts := strings.TrimSpace(query.NameStartsWith); starts != "" {
		if starts == "#" {
			params.Set("NameLessThan", "A")
		} else {
			params.Set("NameStartsWith", starts)
		}
	}

	sortKey := strings.ToLower(strings.TrimSpace(query.SortBy))
	if sortKey == "" || sortKey == "datecreated" {
		params.Set("SortBy", "SortName")
		params.Set("SortOrder", resolveBrowseSortOrder(query.SortOrder, "Ascending"))
	} else {
		params.Set("SortBy", resolveBrowseSortBy(query.SortBy, false))
		params.Set("SortOrder", resolveBrowseSortOrder(query.SortOrder, "Ascending"))
	}

	body, err := c.doGetJSON(ctx, c.opts.BaseURL+"/Persons?"+params.Encode())
	if err != nil {
		var se *httpStatusError
		if errors.As(err, &se) && se.status == http.StatusNotFound {
			fallbackParams := url.Values{}
			for k, v := range params {
				if k != "PersonTypes" {
					fallbackParams[k] = v
				}
			}
			fallbackParams.Set("IncludeItemTypes", "Person")
			body, err = c.doGetJSON(ctx, c.opts.BaseURL+"/Items?"+fallbackParams.Encode())
		}
		if err != nil {
			return BrowseResult{}, err
		}
	}

	var parsed embyBrowseRespDTO
	if err := json.Unmarshal(body, &parsed); err != nil {
		return BrowseResult{}, errors.New("解析 Emby 演员列表失败")
	}

	items := make([]BrowseItem, 0, len(parsed.Items))
	for _, dto := range parsed.Items {
		if strings.TrimSpace(dto.Type) == "" {
			dto.Type = "Person"
		}
		mapped := c.mapBrowseItem(dto)
		mapped.IsFolder = false
		items = append(items, mapped)
	}
	total := parsed.TotalRecordCount
	if total < len(items) {
		total = len(items)
	}
	return BrowseResult{
		Items: items,
		Total: total,
	}, nil
}

func (c *Client) browseRootViewFolders(ctx context.Context, query BrowseQuery, limit, startIndex int) (BrowseResult, error) {
	views, err := c.ListViews(ctx)
	if err != nil {
		return BrowseResult{}, err
	}
	term := strings.ToLower(strings.TrimSpace(query.SearchTerm))
	filtered := make([]LibraryView, 0, len(views))
	for _, v := range views {
		if term != "" && !strings.Contains(strings.ToLower(v.Name), term) {
			continue
		}
		filtered = append(filtered, v)
	}

	if strings.EqualFold(strings.TrimSpace(query.SortBy), "SortName") {
		desc := strings.EqualFold(strings.TrimSpace(query.SortOrder), "Descending") ||
			strings.EqualFold(strings.TrimSpace(query.SortOrder), "desc")
		sort.SliceStable(filtered, func(i, j int) bool {
			li := strings.ToLower(filtered[i].Name)
			lj := strings.ToLower(filtered[j].Name)
			if desc {
				return li > lj
			}
			return li < lj
		})
	}

	total := len(filtered)
	if startIndex >= total {
		return BrowseResult{Items: []BrowseItem{}, Total: total}, nil
	}
	end := startIndex + limit
	if end > total {
		end = total
	}

	items := make([]BrowseItem, 0, end-startIndex)
	for _, v := range filtered[startIndex:end] {
		items = append(items, BrowseItem{
			ID:         v.ID,
			Name:       v.Name,
			Type:       "CollectionFolder",
			IsFolder:   true,
			HasPrimary: true,
			Actors:     []string{},
			Tags:       []string{},
			WebURL:     c.buildItemWebURL(v.ID, ""),
		})
	}
	return BrowseResult{
		Items: items,
		Total: total,
	}, nil
}

func isFolderItemType(itemType string) bool {
	switch strings.ToLower(strings.TrimSpace(itemType)) {
	case "folder", "collectionfolder", "boxset", "userview", "series", "season":
		return true
	default:
		return false
	}
}

func (c *Client) mapBrowseItem(dto embyBrowseItemDTO) BrowseItem {
	itemPath := strings.TrimSpace(dto.Path)
	var size int64
	width := dto.Width
	height := dto.Height
	videoCodec := ""

	for _, ms := range dto.MediaSources {
		if itemPath == "" && strings.TrimSpace(ms.Path) != "" {
			itemPath = strings.TrimSpace(ms.Path)
		}
		if ms.Size > size {
			size = ms.Size
		}
		for _, stream := range ms.MediaStreams {
			if strings.EqualFold(strings.TrimSpace(stream.Type), "Video") {
				if videoCodec == "" && strings.TrimSpace(stream.Codec) != "" {
					videoCodec = strings.ToUpper(strings.TrimSpace(stream.Codec))
				}
				if (width == 0 || height == 0) && (stream.Width > 0 || stream.Height > 0) {
					width = stream.Width
					height = stream.Height
				}
			}
		}
	}

	actors := extractActors(dto.People)
	people := extractPeopleRefs(dto.People)
	tags := mergeUniqueStrings(dto.Tags, dto.Genres)
	studios := extractStudios(dto.Studios)

	var (
		userRating  float64
		watched     bool
		isFavorite  bool
		playbackPct float64
	)
	if dto.UserData != nil {
		userRating = dto.UserData.Rating
		watched = dto.UserData.Played
		isFavorite = dto.UserData.IsFavorite
		playbackPct = dto.UserData.PlayedPercentage
	}

	var runtimeMinutes int
	if dto.RunTimeTicks > 0 {
		runtimeMinutes = int(math.Round(float64(dto.RunTimeTicks) / 600000000.0))
	}

	childCount := dto.ChildCount
	if childCount == 0 && (dto.MovieCount+dto.VideoCount) > 0 {
		childCount = dto.MovieCount + dto.VideoCount
	}

	id := strings.TrimSpace(dto.ID)
	return BrowseItem{
		ID:              id,
		Name:            strings.TrimSpace(dto.Name),
		OriginalTitle:   strings.TrimSpace(dto.OriginalTitle),
		Type:            strings.TrimSpace(dto.Type),
		ProductionYear:  dto.ProductionYear,
		Path:            itemPath,
		Size:            size,
		Width:           width,
		Height:          height,
		QualityTier:     qualityTierFromDimensions(width, height),
		Actors:          actors,
		Tags:            tags,
		CommunityRating: dto.CommunityRating,
		UserRating:      userRating,
		Watched:         watched,
		HasPrimary:      hasImageTag(dto.ImageTags, "Primary"),
		HasBackdrop:     len(dto.BackdropImageTags) > 0 || hasImageTag(dto.ImageTags, "Backdrop"),
		DateCreated:     strings.TrimSpace(dto.DateCreated),
		WebURL:          c.buildItemWebURL(id, dto.ServerID),
		IsFolder:        dto.IsFolder || isFolderItemType(dto.Type),
		ChildCount:      childCount,
		Overview:        strings.TrimSpace(dto.Overview),
		RuntimeMinutes:  runtimeMinutes,
		Studios:         studios,
		PremiereDate:    strings.TrimSpace(dto.PremiereDate),
		IsFavorite:      isFavorite,
		PlaybackPct:     playbackPct,
		VideoCodec:      videoCodec,
		Container:       strings.TrimSpace(dto.Container),
		People:          people,
		ParentID:        strings.TrimSpace(dto.ParentID),
		SeriesName:      strings.TrimSpace(dto.SeriesName),
		SeasonNumber:    dto.ParentIndexNumber,
		EpisodeNumber:   dto.IndexNumber,
	}
}

// BrowseHome aggregates library views, continue-watching items, and latest items per library shelf.
func (c *Client) BrowseHome(ctx context.Context) (*HomeResult, error) {
	if err := c.checkReady(); err != nil {
		return nil, err
	}

	uid, err := c.resolvePreferredUserID(ctx)
	if err != nil {
		return nil, err
	}

	views, err := c.ListViews(ctx)
	if err != nil {
		return nil, err
	}
	if views == nil {
		views = []LibraryView{}
	}

	sectionCount := len(views)
	if sectionCount > maxHomeSections {
		sectionCount = maxHomeSections
	}

	var (
		resume       = []BrowseItem{}
		rawSections  = make([]HomeSection, sectionCount)
		sectionTotal = make([]int, sectionCount)
		sem          = make(chan struct{}, homeConcurrencyLimit)
		wg           sync.WaitGroup
	)

	if uid != "" {
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				return
			}
			defer func() { <-sem }()

			params := url.Values{}
			params.Set("Recursive", "true")
			params.Set("Limit", strconv.Itoa(homeResumeLimit))
			params.Set("ImageTypeLimit", "1")
			params.Set("Fields", homeResumeFieldsParam)
			endpoint := fmt.Sprintf("%s/Users/%s/Items/Resume?%s", c.opts.BaseURL, url.PathEscape(uid), params.Encode())

			body, rErr := c.doGetJSON(ctx, endpoint)
			if rErr != nil {
				return
			}
			var parsed embyBrowseRespDTO
			if json.Unmarshal(body, &parsed) != nil || len(parsed.Items) == 0 {
				return
			}
			mapped := make([]BrowseItem, 0, len(parsed.Items))
			for _, dto := range parsed.Items {
				mapped = append(mapped, c.mapBrowseItem(dto))
			}
			resume = mapped
		}()
	}

	for i := 0; i < sectionCount; i++ {
		idx := i
		view := views[idx]
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				return
			}
			defer func() { <-sem }()

			params := url.Values{}
			params.Set("ParentId", view.ID)
			params.Set("Recursive", "true")
			params.Set("IncludeItemTypes", "Movie,Video,Series")
			params.Set("SortBy", "DateCreated")
			params.Set("SortOrder", "Descending")
			params.Set("Limit", strconv.Itoa(homeSectionItemLimit))
			params.Set("ImageTypeLimit", "1")
			params.Set("Fields", homeSectionFieldsParam)

			var endpoint string
			if uid != "" {
				endpoint = fmt.Sprintf("%s/Users/%s/Items?%s", c.opts.BaseURL, url.PathEscape(uid), params.Encode())
			} else {
				endpoint = c.opts.BaseURL + "/Items?" + params.Encode()
			}

			body, sErr := c.doGetJSON(ctx, endpoint)
			if sErr != nil {
				return
			}
			var parsed embyBrowseRespDTO
			if json.Unmarshal(body, &parsed) != nil {
				return
			}
			items := make([]BrowseItem, 0, len(parsed.Items))
			for _, dto := range parsed.Items {
				items = append(items, c.mapBrowseItem(dto))
			}
			total := parsed.TotalRecordCount
			if total < len(items) {
				total = len(items)
			}
			sectionTotal[idx] = total
			rawSections[idx] = HomeSection{
				ViewID:         view.ID,
				ViewName:       view.Name,
				CollectionType: view.CollectionType,
				Total:          total,
				Items:          items,
			}
		}()
	}

	wg.Wait()

	sections := make([]HomeSection, 0, sectionCount)
	for i := 0; i < sectionCount; i++ {
		views[i].ItemCount = sectionTotal[i]
		if len(rawSections[i].Items) > 0 {
			sections = append(sections, rawSections[i])
		}
	}

	return &HomeResult{
		Views:    views,
		Resume:   resume,
		Sections: sections,
	}, nil
}

// GetItemDetail fetches full metadata and breadcrumb ancestors for a single Emby item.
func (c *Client) GetItemDetail(ctx context.Context, itemID string) (ItemDetailResult, error) {
	cleanID := strings.TrimSpace(itemID)
	if !validItemIDRegex.MatchString(cleanID) {
		return ItemDetailResult{}, fmt.Errorf("%w: 非法的条目 ID", ErrInvalidImageParam)
	}
	if err := c.checkReady(); err != nil {
		return ItemDetailResult{Configured: c.Configured(), ServerURL: c.opts.BaseURL, Ancestors: []AncestorNode{}}, err
	}

	var (
		dto   embyBrowseItemDTO
		found bool
	)

	params := url.Values{}
	params.Set("Ids", cleanID)
	params.Set("Fields", defaultItemFieldsParam)
	if body, err := c.doGetJSON(ctx, c.opts.BaseURL+"/Items?"+params.Encode()); err == nil {
		var parsed embyBrowseRespDTO
		if json.Unmarshal(body, &parsed) == nil && len(parsed.Items) > 0 {
			dto = parsed.Items[0]
			found = true
		}
	} else if isAuthStatusErr(err) {
		return ItemDetailResult{Configured: c.Configured(), ServerURL: c.opts.BaseURL, Ancestors: []AncestorNode{}}, err
	}

	if !found {
		uid, uErr := c.resolvePreferredUserID(ctx)
		if uErr != nil {
			return ItemDetailResult{Configured: c.Configured(), ServerURL: c.opts.BaseURL, Ancestors: []AncestorNode{}}, uErr
		}
		if uid != "" {
			endpoint := fmt.Sprintf("%s/Users/%s/Items/%s?Fields=%s",
				c.opts.BaseURL, url.PathEscape(uid), url.PathEscape(cleanID), url.QueryEscape(defaultItemFieldsParam))
			dBody, dErr := c.doGetJSON(ctx, endpoint)
			if dErr != nil && isAuthStatusErr(dErr) {
				return ItemDetailResult{Configured: c.Configured(), ServerURL: c.opts.BaseURL, Ancestors: []AncestorNode{}}, dErr
			}
			if dErr == nil && json.Unmarshal(dBody, &dto) == nil && strings.TrimSpace(dto.ID) != "" {
				found = true
			}
		}
	}

	if !found {
		return ItemDetailResult{Configured: c.Configured(), ServerURL: c.opts.BaseURL, Ancestors: []AncestorNode{}}, errors.New("未找到对应的 Emby 条目")
	}

	ancestors := c.fetchItemAncestors(ctx, cleanID)
	return ItemDetailResult{
		Configured: c.Configured(),
		ServerURL:  c.opts.BaseURL,
		Item:       c.mapBrowseItem(dto),
		Ancestors:  ancestors,
	}, nil
}

func (c *Client) fetchItemAncestors(ctx context.Context, cleanID string) []AncestorNode {
	body, err := c.doGetJSON(ctx, fmt.Sprintf("%s/Items/%s/Ancestors", c.opts.BaseURL, url.PathEscape(cleanID)))
	if err != nil {
		return []AncestorNode{}
	}
	var dtos []struct {
		ID   string `json:"Id"`
		Name string `json:"Name"`
		Type string `json:"Type"`
	}
	if err := json.Unmarshal(body, &dtos); err != nil {
		return []AncestorNode{}
	}
	out := make([]AncestorNode, 0, len(dtos))
	for _, d := range dtos {
		id := strings.TrimSpace(d.ID)
		name := strings.TrimSpace(d.Name)
		if id == "" && name == "" {
			continue
		}
		out = append(out, AncestorNode{
			ID:   id,
			Name: name,
			Type: strings.TrimSpace(d.Type),
		})
	}
	return out
}

// ListGenres retrieves deduplicated, sorted genre names from Emby, optionally scoped to parentID.
func (c *Client) ListGenres(ctx context.Context, parentID string) ([]string, error) {
	if err := c.checkReady(); err != nil {
		return nil, err
	}
	params := url.Values{}
	params.Set("SortBy", "SortName")
	params.Set("SortOrder", "Ascending")
	params.Set("Recursive", "true")
	params.Set("IncludeItemTypes", "Movie,Video")
	if pid := strings.TrimSpace(parentID); pid != "" {
		params.Set("ParentId", pid)
	}

	body, err := c.doGetJSON(ctx, c.opts.BaseURL+"/Genres?"+params.Encode())
	if err != nil {
		return nil, err
	}

	type genreDTO struct {
		Name string `json:"Name"`
	}
	var dtos []genreDTO
	trimmed := strings.TrimSpace(string(body))
	if strings.HasPrefix(trimmed, "[") {
		if err := json.Unmarshal(body, &dtos); err != nil {
			return nil, errors.New("解析 Emby 类型列表失败")
		}
	} else if trimmed != "" {
		var env struct {
			Items []genreDTO `json:"Items"`
		}
		if err := json.Unmarshal(body, &env); err != nil {
			return nil, errors.New("解析 Emby 类型列表失败")
		}
		dtos = env.Items
	}

	seen := make(map[string]struct{}, len(dtos))
	out := make([]string, 0, len(dtos))
	for _, d := range dtos {
		name := strings.TrimSpace(d.Name)
		if name == "" {
			continue
		}
		key := strings.ToLower(name)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, name)
	}
	sort.Strings(out)
	return out, nil
}

func (c *Client) buildItemWebURL(itemID, serverID string) string {
	if itemID == "" || c.opts.BaseURL == "" {
		return ""
	}
	u := c.opts.BaseURL + "/web/index.html#!/item?id=" + url.QueryEscape(itemID)
	if sid := strings.TrimSpace(serverID); sid != "" {
		u += "&serverId=" + url.QueryEscape(sid)
	}
	return u
}

func extractPeopleRefs(people []embyBrowsePerson) []PersonRef {
	if len(people) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(people))
	var out []PersonRef
	for _, p := range people {
		name := strings.TrimSpace(p.Name)
		if name == "" {
			continue
		}
		id := strings.TrimSpace(p.ID)
		role := strings.TrimSpace(p.Role)
		typ := strings.TrimSpace(p.Type)
		key := id + "\x00" + strings.ToLower(name) + "\x00" + strings.ToLower(role) + "\x00" + strings.ToLower(typ)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, PersonRef{
			ID:   id,
			Name: name,
			Role: role,
			Type: typ,
		})
	}
	return out
}

func extractStudios(studios []embyStudioItem) []string {
	if len(studios) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(studios))
	var out []string
	for _, s := range studios {
		name := strings.TrimSpace(s.Name)
		if name == "" {
			continue
		}
		key := strings.ToLower(name)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, name)
	}
	return out
}

func extractActors(people []embyBrowsePerson) []string {
	seen := make(map[string]struct{}, len(people))
	out := make([]string, 0, len(people))
	for _, p := range people {
		t := strings.TrimSpace(p.Type)
		if t != "" && !strings.EqualFold(t, "Actor") {
			continue
		}
		name := strings.TrimSpace(p.Name)
		if name == "" {
			continue
		}
		if _, dup := seen[name]; dup {
			continue
		}
		seen[name] = struct{}{}
		out = append(out, name)
	}
	return out
}

func mergeUniqueStrings(groups ...[]string) []string {
	seen := make(map[string]struct{})
	out := make([]string, 0)
	for _, g := range groups {
		for _, raw := range g {
			val := strings.TrimSpace(raw)
			if val == "" {
				continue
			}
			if _, dup := seen[val]; dup {
				continue
			}
			seen[val] = struct{}{}
			out = append(out, val)
		}
	}
	return out
}

func hasImageTag(tags map[string]string, target string) bool {
	for k, v := range tags {
		if strings.EqualFold(strings.TrimSpace(k), target) && strings.TrimSpace(v) != "" {
			return true
		}
	}
	return false
}

func qualityTierFromDimensions(width, height int) string {
	h := height
	if width > 0 && height > 0 && width < height {
		h = width
	}
	switch {
	case h >= 2100 || width >= 3800:
		return "4K"
	case h >= 1050 || width >= 1900:
		return "1080p"
	case h >= 700 || width >= 1260:
		return "720p"
	case h > 0 || width > 0:
		return "SD"
	default:
		return ""
	}
}

// ValidateImageParams validates itemID against ^[A-Za-z0-9_-]+$ and kind against {Primary, Backdrop, Thumb}.
func ValidateImageParams(itemID, kind string) (string, string, error) {
	id := strings.TrimSpace(itemID)
	if !validItemIDRegex.MatchString(id) {
		return "", "", fmt.Errorf("%w: 非法的条目 ID", ErrInvalidImageParam)
	}
	canonicalKind, ok := allowedImageKinds[strings.ToLower(strings.TrimSpace(kind))]
	if !ok {
		return "", "", fmt.Errorf("%w: 不支持的图片类型", ErrInvalidImageParam)
	}
	return id, canonicalKind, nil
}

// FetchImage fetches item image bytes from Emby at default width (800) without exposing X-Emby-Token to callers.
func (c *Client) FetchImage(ctx context.Context, itemID, kind string) ([]byte, string, error) {
	return c.FetchImageWithWidth(ctx, itemID, kind, defaultImageMaxWidth)
}

// FetchImageWithWidth fetches item image bytes from Emby with a bounded maxWidth (default 800, max 2000).
func (c *Client) FetchImageWithWidth(ctx context.Context, itemID, kind string, maxWidth int) ([]byte, string, error) {
	cleanID, canonicalKind, err := ValidateImageParams(itemID, kind)
	if err != nil {
		return nil, "", err
	}
	if err := c.checkReady(); err != nil {
		return nil, "", err
	}

	w := maxWidth
	if w <= 0 {
		w = defaultImageMaxWidth
	} else if w > maxAllowedImageWidth {
		w = maxAllowedImageWidth
	}
	endpoint := fmt.Sprintf("%s/Items/%s/Images/%s?maxWidth=%d&quality=90", c.opts.BaseURL, cleanID, canonicalKind, w)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, "", fmt.Errorf("构造 Emby 图片请求失败: %s", c.sanitizeError(err))
	}
	req.Header.Set("X-Emby-Token", c.opts.APIKey)
	req.Header.Set("Accept", "image/*,*/*")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, "", fmt.Errorf("请求 Emby 图片失败: %s", c.sanitizeError(err))
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return nil, "", errors.New("Emby 认证失败，请检查 API Key 是否正确")
	}
	if resp.StatusCode == http.StatusNotFound {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return nil, "", ErrImageNotFound
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return nil, "", fmt.Errorf("获取 Emby 图片失败 (HTTP %d)", resp.StatusCode)
	}

	data, err := io.ReadAll(io.LimitReader(resp.Body, maxEmbyImageBytes+1))
	if err != nil {
		return nil, "", fmt.Errorf("读取 Emby 图片失败: %s", c.sanitize(err.Error()))
	}
	if len(data) > maxEmbyImageBytes {
		return nil, "", errors.New("Emby 图片体积超过 16MB 上限")
	}
	if len(data) == 0 {
		return nil, "", ErrImageNotFound
	}

	ct := strings.TrimSpace(resp.Header.Get("Content-Type"))
	if semi := strings.IndexByte(ct, ';'); semi >= 0 {
		ct = strings.TrimSpace(ct[:semi])
	}
	if !strings.HasPrefix(strings.ToLower(ct), "image/") {
		detected := http.DetectContentType(data)
		if strings.HasPrefix(strings.ToLower(detected), "image/") {
			ct = detected
		} else {
			ct = "application/octet-stream"
		}
	}
	return data, ct, nil
}
