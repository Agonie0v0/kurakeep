package emby

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

const (
	defaultBrowseLimit = 50
	maxBrowseLimit     = 200
	maxEmbyImageBytes  = 16 << 20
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
}

// BrowseQuery specifies filtering and pagination for Emby library browsing.
type BrowseQuery struct {
	ParentID   string
	SearchTerm string
	Limit      int
	StartIndex int
}

// BrowseItem represents a normalized Emby movie/video entry.
type BrowseItem struct {
	ID              string   `json:"id"`
	Name            string   `json:"name"`
	OriginalTitle   string   `json:"original_title"`
	Type            string   `json:"type"`
	ProductionYear  int      `json:"production_year"`
	Path            string   `json:"path"`
	Size            int64    `json:"size"`
	Width           int      `json:"width"`
	Height          int      `json:"height"`
	QualityTier     string   `json:"quality_tier"`
	Actors          []string `json:"actors"`
	Tags            []string `json:"tags"`
	CommunityRating float64  `json:"community_rating"`
	UserRating      float64  `json:"user_rating"`
	Watched         bool     `json:"watched"`
	HasPrimary      bool     `json:"has_primary"`
	HasBackdrop     bool     `json:"has_backdrop"`
	DateCreated     string   `json:"date_created"`
	WebURL          string   `json:"web_url"`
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
	ID             string `json:"Id"`
	ItemID         string `json:"ItemId"`
	Name           string `json:"Name"`
	CollectionType string `json:"CollectionType"`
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
		})
	}
	return views, nil
}

func parseFirstUserID(body []byte) string {
	trimmed := strings.TrimSpace(string(body))
	if trimmed == "" {
		return ""
	}
	type userDTO struct {
		ID string `json:"Id"`
	}
	if strings.HasPrefix(trimmed, "[") {
		var users []userDTO
		if json.Unmarshal(body, &users) == nil && len(users) > 0 {
			return strings.TrimSpace(users[0].ID)
		}
		return ""
	}
	var env struct {
		Items []userDTO `json:"Items"`
	}
	if json.Unmarshal(body, &env) == nil && len(env.Items) > 0 {
		return strings.TrimSpace(env.Items[0].ID)
	}
	return ""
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

	// 2. Fallback: look up first user and query /Users/{id}/Views
	if uBody, err := c.doGetJSON(ctx, c.opts.BaseURL+"/Users?Limit=1"); err == nil {
		if uid := parseFirstUserID(uBody); uid != "" {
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
	} else if _, authErr := recordAttempt(nil, err); authErr != nil {
		return nil, authErr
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
	Name string `json:"Name"`
	Type string `json:"Type"`
}

type embyMediaStream struct {
	Type   string `json:"Type"`
	Width  int    `json:"Width"`
	Height int    `json:"Height"`
}

type embyMediaSource struct {
	Path         string            `json:"Path"`
	Size         int64             `json:"Size"`
	MediaStreams []embyMediaStream `json:"MediaStreams"`
}

type embyUserData struct {
	Rating float64 `json:"Rating"`
	Played bool    `json:"Played"`
}

type embyBrowseItemDTO struct {
	ID                string             `json:"Id"`
	ServerID          string             `json:"ServerId"`
	Name              string             `json:"Name"`
	OriginalTitle     string             `json:"OriginalTitle"`
	Type              string             `json:"Type"`
	ProductionYear    int                `json:"ProductionYear"`
	Path              string             `json:"Path"`
	Width             int                `json:"Width"`
	Height            int                `json:"Height"`
	DateCreated       string             `json:"DateCreated"`
	CommunityRating   float64            `json:"CommunityRating"`
	People            []embyBrowsePerson `json:"People"`
	Tags              []string           `json:"Tags"`
	Genres            []string           `json:"Genres"`
	MediaSources      []embyMediaSource  `json:"MediaSources"`
	UserData          *embyUserData      `json:"UserData"`
	ImageTags         map[string]string  `json:"ImageTags"`
	BackdropImageTags []string           `json:"BackdropImageTags"`
}

type embyBrowseRespDTO struct {
	Items            []embyBrowseItemDTO `json:"Items"`
	TotalRecordCount int                 `json:"TotalRecordCount"`
}

// BrowseItems queries Emby items with metadata, media source dimensions, actors, tags, and user play state.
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

	params := url.Values{}
	params.Set("Recursive", "true")
	params.Set("Fields", "Path,Genres,People,Tags,ProductionYear,DateCreated,MediaSources,UserData,CommunityRating,OriginalTitle")
	params.Set("IncludeItemTypes", "Movie,Video")
	params.Set("SortBy", "DateCreated,SortName")
	params.Set("SortOrder", "Descending")
	params.Set("Limit", strconv.Itoa(limit))
	params.Set("StartIndex", strconv.Itoa(startIndex))
	if pid := strings.TrimSpace(query.ParentID); pid != "" {
		params.Set("ParentId", pid)
	}
	if term := strings.TrimSpace(query.SearchTerm); term != "" {
		params.Set("SearchTerm", term)
	}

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

func (c *Client) mapBrowseItem(dto embyBrowseItemDTO) BrowseItem {
	itemPath := strings.TrimSpace(dto.Path)
	var size int64
	width := dto.Width
	height := dto.Height

	for _, ms := range dto.MediaSources {
		if itemPath == "" && strings.TrimSpace(ms.Path) != "" {
			itemPath = strings.TrimSpace(ms.Path)
		}
		if ms.Size > size {
			size = ms.Size
		}
		for _, stream := range ms.MediaStreams {
			if strings.EqualFold(strings.TrimSpace(stream.Type), "Video") && (stream.Width > 0 || stream.Height > 0) {
				if width == 0 || height == 0 {
					width = stream.Width
					height = stream.Height
				}
				break
			}
		}
	}

	actors := extractActors(dto.People)
	tags := mergeUniqueStrings(dto.Tags, dto.Genres)

	var userRating float64
	var watched bool
	if dto.UserData != nil {
		userRating = dto.UserData.Rating
		watched = dto.UserData.Played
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
	}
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

// FetchImage fetches item image bytes from Emby without exposing X-Emby-Token to callers.
func (c *Client) FetchImage(ctx context.Context, itemID, kind string) ([]byte, string, error) {
	cleanID, canonicalKind, err := ValidateImageParams(itemID, kind)
	if err != nil {
		return nil, "", err
	}
	if err := c.checkReady(); err != nil {
		return nil, "", err
	}

	endpoint := fmt.Sprintf("%s/Items/%s/Images/%s?maxWidth=800", c.opts.BaseURL, cleanID, canonicalKind)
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
