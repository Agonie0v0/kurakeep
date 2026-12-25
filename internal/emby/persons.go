package emby

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"golang.org/x/text/unicode/norm"
)

const (
	defaultPersonLimit     = 50
	maxPersonLimit         = 500
	maxWebhookPayloadBytes = 1 << 20
	personFieldsParam      = "Overview,ProviderIds,PrimaryImageAspectRatio"
)

// ErrPersonNotFound indicates the requested Emby person item does not exist.
var ErrPersonNotFound = errors.New("Emby 演员条目不存在")

// Person is a normalized Emby person (actor) item.
type Person struct {
	ID              string            `json:"id"`
	Name            string            `json:"name"`
	Overview        string            `json:"overview"`
	ProviderIDs     map[string]string `json:"provider_ids,omitempty"`
	HasPrimaryImage bool              `json:"has_primary_image"`
	PrimaryImageTag string            `json:"primary_image_tag,omitempty"`
	MovieCount      int               `json:"movie_count"`
}

// PersonQuery specifies search and pagination for ListPersons.
type PersonQuery struct {
	SearchTerm string
	Limit      int
	StartIndex int
	// MissingImageOnly keeps only persons without a Primary image. The filter is requested
	// server-side and enforced client-side on the returned page.
	MissingImageOnly bool
}

// PersonListResult bundles a page of persons and the server-reported total.
type PersonListResult struct {
	Items []Person `json:"items"`
	Total int      `json:"total"`
}

// PersonMetadataUpdate lists person fields to change; nil / empty fields are left untouched.
// ProviderIDs entries are merged into the existing map; an empty value removes that provider key.
type PersonMetadataUpdate struct {
	Name        *string
	Overview    *string
	ProviderIDs map[string]string
}

type embyPersonDTO struct {
	ID          string            `json:"Id"`
	Name        string            `json:"Name"`
	Overview    string            `json:"Overview"`
	ProviderIDs map[string]string `json:"ProviderIds"`
	ImageTags   map[string]string `json:"ImageTags"`
	MovieCount  int               `json:"MovieCount"`
	ChildCount  int               `json:"ChildCount"`
}

type embyPersonsEnvelope struct {
	Items            []embyPersonDTO `json:"Items"`
	TotalRecordCount int             `json:"TotalRecordCount"`
}

func mapPerson(dto embyPersonDTO) Person {
	p := Person{
		ID:         strings.TrimSpace(dto.ID),
		Name:       strings.TrimSpace(dto.Name),
		Overview:   strings.TrimSpace(dto.Overview),
		MovieCount: dto.MovieCount,
	}
	if p.MovieCount == 0 && dto.ChildCount > 0 {
		p.MovieCount = dto.ChildCount
	}
	for k, v := range dto.ProviderIDs {
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		if k == "" || v == "" {
			continue
		}
		if p.ProviderIDs == nil {
			p.ProviderIDs = make(map[string]string, len(dto.ProviderIDs))
		}
		p.ProviderIDs[k] = v
	}
	for k, v := range dto.ImageTags {
		if strings.EqualFold(strings.TrimSpace(k), "Primary") && strings.TrimSpace(v) != "" {
			p.HasPrimaryImage = true
			p.PrimaryImageTag = strings.TrimSpace(v)
			break
		}
	}
	return p
}

func isNotFoundStatusErr(err error) bool {
	var se *httpStatusError
	return errors.As(err, &se) && se.status == http.StatusNotFound
}

func isBadRequestStatusErr(err error) bool {
	var se *httpStatusError
	return errors.As(err, &se) && se.status == http.StatusBadRequest
}

// IsServerStatusError reports whether err is an Emby HTTP 5xx response error.
func IsServerStatusError(err error) bool {
	var se *httpStatusError
	return errors.As(err, &se) && se.status >= http.StatusInternalServerError && se.status <= 599
}

func validatePersonID(personID string) (string, error) {
	id := strings.TrimSpace(personID)
	if !validItemIDRegex.MatchString(id) {
		return "", fmt.Errorf("%w: 非法的演员条目 ID", ErrInvalidImageParam)
	}
	return id, nil
}

// doSend performs a non-GET request with the API key header and maps HTTP errors like doGetJSON.
func (c *Client) doSend(ctx context.Context, method, endpoint, contentType string, payload []byte) ([]byte, error) {
	var body io.Reader
	if payload != nil {
		body = bytes.NewReader(payload)
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, body)
	if err != nil {
		return nil, fmt.Errorf("构造 Emby 请求失败: %s", c.sanitizeError(err))
	}
	req.Header.Set("X-Emby-Token", c.opts.APIKey)
	req.Header.Set("Accept", "application/json")
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("连接 Emby 失败: %s", c.sanitizeError(err))
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBodyBytes))
	if err != nil {
		return nil, fmt.Errorf("读取 Emby 响应失败: %s", c.sanitize(err.Error()))
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return nil, &httpStatusError{status: resp.StatusCode, msg: "Emby 认证失败，请检查 API Key 是否正确"}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, &httpStatusError{status: resp.StatusCode, msg: fmt.Sprintf("Emby 请求失败 (HTTP %d)", resp.StatusCode)}
	}
	return respBody, nil
}

// ListPersons pages through Emby persons via GET /Persons (falling back to /Items?IncludeItemTypes=Person on 404 or 5xx).
func (c *Client) ListPersons(ctx context.Context, q PersonQuery) (PersonListResult, error) {
	if err := c.checkReady(); err != nil {
		return PersonListResult{}, err
	}
	limit := q.Limit
	if limit <= 0 {
		limit = defaultPersonLimit
	}
	if limit > maxPersonLimit {
		limit = maxPersonLimit
	}
	start := q.StartIndex
	if start < 0 {
		start = 0
	}

	params := url.Values{}
	params.Set("Fields", personFieldsParam)
	params.Set("Recursive", "true")
	params.Set("SortBy", "SortName")
	params.Set("SortOrder", "Ascending")
	params.Set("EnableImageTypes", "Primary")
	params.Set("Limit", strconv.Itoa(limit))
	params.Set("StartIndex", strconv.Itoa(start))
	if term := strings.TrimSpace(q.SearchTerm); term != "" {
		params.Set("SearchTerm", term)
	}
	if q.MissingImageOnly {
		params.Set("HasPrimaryImage", "false")
	}

	body, err := c.doGetJSON(ctx, c.opts.BaseURL+"/Persons?"+params.Encode())
	if err != nil && (isNotFoundStatusErr(err) || IsServerStatusError(err)) {
		params.Set("IncludeItemTypes", "Person")
		body, err = c.doGetJSON(ctx, c.opts.BaseURL+"/Items?"+params.Encode())
	}
	if err != nil {
		return PersonListResult{}, err
	}

	var env embyPersonsEnvelope
	if err := json.Unmarshal(body, &env); err != nil {
		return PersonListResult{}, errors.New("解析 Emby 演员列表失败")
	}
	items := make([]Person, 0, len(env.Items))
	for _, dto := range env.Items {
		p := mapPerson(dto)
		if p.ID == "" {
			continue
		}
		if q.MissingImageOnly && p.HasPrimaryImage {
			continue
		}
		items = append(items, p)
	}
	total := env.TotalRecordCount
	if total < len(items) {
		total = len(items)
	}
	return PersonListResult{Items: items, Total: total}, nil
}

// GetPerson fetches a single Emby person by item ID.
func (c *Client) GetPerson(ctx context.Context, personID string) (Person, error) {
	id, err := validatePersonID(personID)
	if err != nil {
		return Person{}, err
	}
	if err := c.checkReady(); err != nil {
		return Person{}, err
	}
	raw, err := c.fetchRawItem(ctx, id)
	if err != nil {
		return Person{}, err
	}
	b, _ := json.Marshal(raw)
	var dto embyPersonDTO
	if err := json.Unmarshal(b, &dto); err != nil {
		return Person{}, errors.New("解析 Emby 演员详情失败")
	}
	return mapPerson(dto), nil
}

func normalizePersonExactName(raw string) string {
	s := norm.NFKC.String(strings.TrimSpace(raw))
	if s == "" {
		return ""
	}
	return strings.ToLower(strings.Join(strings.Fields(s), " "))
}

// FindPersonByName looks up GET /Persons/{name}, falling back to ListPersons(SearchTerm)
// with exact normalized/case-insensitive name matching on 404/400/5xx; returns (nil, nil) if still not found.
func (c *Client) FindPersonByName(ctx context.Context, name string) (*Person, error) {
	clean := strings.TrimSpace(name)
	if clean == "" {
		return nil, errors.New("演员名称不能为空")
	}
	if err := c.checkReady(); err != nil {
		return nil, err
	}
	params := url.Values{}
	params.Set("Fields", personFieldsParam)
	body, err := c.doGetJSON(ctx, c.opts.BaseURL+"/Persons/"+url.PathEscape(clean)+"?"+params.Encode())
	if err != nil {
		if !isNotFoundStatusErr(err) && !isBadRequestStatusErr(err) && !IsServerStatusError(err) {
			return nil, err
		}
		listRes, listErr := c.ListPersons(ctx, PersonQuery{
			SearchTerm: clean,
			Limit:      20,
		})
		if listErr != nil {
			if isNotFoundStatusErr(listErr) {
				return nil, nil
			}
			return nil, listErr
		}
		want := normalizePersonExactName(clean)
		for i := range listRes.Items {
			item := listRes.Items[i]
			if item.ID == "" {
				continue
			}
			if strings.EqualFold(strings.TrimSpace(item.Name), clean) || normalizePersonExactName(item.Name) == want {
				matched := item
				return &matched, nil
			}
		}
		return nil, nil
	}
	var dto embyPersonDTO
	if err := json.Unmarshal(body, &dto); err != nil {
		return nil, errors.New("解析 Emby 演员详情失败")
	}
	p := mapPerson(dto)
	if p.ID == "" {
		return nil, nil
	}
	return &p, nil
}

// fetchRawItem returns the full item JSON object for itemID, preserving unknown fields.
func (c *Client) fetchRawItem(ctx context.Context, itemID string) (map[string]any, error) {
	uid, err := c.resolvePreferredUserID(ctx)
	if err != nil {
		return nil, err
	}
	if uid != "" {
		body, err := c.doGetJSON(ctx, c.opts.BaseURL+"/Users/"+url.PathEscape(uid)+"/Items/"+url.PathEscape(itemID))
		if err == nil {
			var item map[string]any
			if json.Unmarshal(body, &item) == nil && item != nil {
				if id, _ := item["Id"].(string); strings.TrimSpace(id) != "" {
					return item, nil
				}
			}
		} else if isAuthStatusErr(err) {
			return nil, err
		}
	}

	params := url.Values{}
	params.Set("Ids", itemID)
	params.Set("Fields", personFieldsParam)
	body, err := c.doGetJSON(ctx, c.opts.BaseURL+"/Items?"+params.Encode())
	if err == nil {
		var env struct {
			Items []map[string]any `json:"Items"`
		}
		if err := json.Unmarshal(body, &env); err != nil {
			return nil, errors.New("解析 Emby 条目详情失败")
		}
		if len(env.Items) > 0 && env.Items[0] != nil {
			return env.Items[0], nil
		}
		return nil, ErrPersonNotFound
	}
	if isAuthStatusErr(err) {
		return nil, err
	}
	if !isNotFoundStatusErr(err) && !isBadRequestStatusErr(err) && !IsServerStatusError(err) {
		return nil, err
	}

	directBody, err := c.doGetJSON(ctx, c.opts.BaseURL+"/Items/"+url.PathEscape(itemID))
	if err != nil {
		if isNotFoundStatusErr(err) || isBadRequestStatusErr(err) {
			return nil, ErrPersonNotFound
		}
		return nil, err
	}
	var item map[string]any
	if err := json.Unmarshal(directBody, &item); err != nil || item == nil {
		return nil, errors.New("解析 Emby 条目详情失败")
	}
	if id, _ := item["Id"].(string); strings.TrimSpace(id) == "" {
		return nil, ErrPersonNotFound
	}
	return item, nil
}

// UpdatePersonMetadata fetches the full person item, merges the requested fields and POSTs it back to /Items/{id}.
func (c *Client) UpdatePersonMetadata(ctx context.Context, personID string, upd PersonMetadataUpdate) error {
	id, err := validatePersonID(personID)
	if err != nil {
		return err
	}
	if err := c.checkReady(); err != nil {
		return err
	}
	if upd.Name == nil && upd.Overview == nil && len(upd.ProviderIDs) == 0 {
		return nil
	}
	if upd.Name != nil && strings.TrimSpace(*upd.Name) == "" {
		return errors.New("演员名称不能为空")
	}
	item, err := c.fetchRawItem(ctx, id)
	if err != nil {
		return err
	}
	if upd.Name != nil {
		item["Name"] = strings.TrimSpace(*upd.Name)
	}
	if upd.Overview != nil {
		item["Overview"] = strings.TrimSpace(*upd.Overview)
	}
	if len(upd.ProviderIDs) > 0 {
		merged := map[string]any{}
		if existing, ok := item["ProviderIds"].(map[string]any); ok {
			for k, v := range existing {
				merged[k] = v
			}
		}
		for k, v := range upd.ProviderIDs {
			k = strings.TrimSpace(k)
			if k == "" {
				continue
			}
			if v = strings.TrimSpace(v); v == "" {
				delete(merged, k)
				continue
			}
			merged[k] = v
		}
		item["ProviderIds"] = merged
	}
	payload, err := json.Marshal(item)
	if err != nil {
		return errors.New("序列化 Emby 演员元数据失败")
	}
	if _, err := c.doSend(ctx, http.MethodPost, c.opts.BaseURL+"/Items/"+url.PathEscape(id), "application/json", payload); err != nil {
		if isNotFoundStatusErr(err) {
			return ErrPersonNotFound
		}
		return fmt.Errorf("更新 Emby 演员元数据失败: %w", err)
	}
	return nil
}

// UploadPersonImage uploads base64-encoded image bytes to POST /Items/{id}/Images/{type}.
func (c *Client) UploadPersonImage(ctx context.Context, personID, imageType string, data []byte, contentType string) error {
	id, kind, err := ValidateImageParams(personID, imageType)
	if err != nil {
		return err
	}
	if err := c.checkReady(); err != nil {
		return err
	}
	if len(data) == 0 {
		return errors.New("上传的图片内容为空")
	}
	if len(data) > maxEmbyImageBytes {
		return errors.New("上传的图片体积超过 16MB 上限")
	}
	ct := strings.ToLower(strings.TrimSpace(contentType))
	if semi := strings.IndexByte(ct, ';'); semi >= 0 {
		ct = strings.TrimSpace(ct[:semi])
	}
	if ct == "" {
		ct = strings.ToLower(http.DetectContentType(data))
	}
	if !strings.HasPrefix(ct, "image/") {
		return errors.New("仅支持 image/* 图片格式")
	}
	encoded := []byte(base64.StdEncoding.EncodeToString(data))
	endpoint := fmt.Sprintf("%s/Items/%s/Images/%s", c.opts.BaseURL, id, kind)
	if _, err := c.doSend(ctx, http.MethodPost, endpoint, ct, encoded); err != nil {
		if isNotFoundStatusErr(err) {
			return ErrPersonNotFound
		}
		return fmt.Errorf("上传 Emby 演员图片失败: %w", err)
	}
	return nil
}

// TriggerRefreshByID asks Emby to fully refresh metadata (and optionally replace all metadata/images) for an item.
func (c *Client) TriggerRefreshByID(ctx context.Context, itemID string, replaceAllMetadata, replaceAllImages bool) error {
	id := strings.TrimSpace(itemID)
	if !validItemIDRegex.MatchString(id) {
		return fmt.Errorf("%w: 非法的条目 ID", ErrInvalidImageParam)
	}
	if err := c.checkReady(); err != nil {
		return err
	}
	params := url.Values{}
	params.Set("Recursive", "true")
	params.Set("MetadataRefreshMode", "FullRefresh")
	params.Set("ImageRefreshMode", "FullRefresh")
	params.Set("ReplaceAllMetadata", strconv.FormatBool(replaceAllMetadata))
	params.Set("ReplaceAllImages", strconv.FormatBool(replaceAllImages))
	endpoint := c.opts.BaseURL + "/Items/" + url.PathEscape(id) + "/Refresh?" + params.Encode()
	if _, err := c.doSend(ctx, http.MethodPost, endpoint, "", nil); err != nil {
		if isNotFoundStatusErr(err) {
			return errors.New("未找到对应的 Emby 条目")
		}
		return fmt.Errorf("触发 Emby 条目刷新失败: %w", err)
	}
	return nil
}

// WebhookItem describes the Emby Item payload inside an inbound webhook event.
type WebhookItem struct {
	ID       string `json:"Id"`
	Name     string `json:"Name"`
	Type     string `json:"Type"`
	Path     string `json:"Path"`
	IsFolder bool   `json:"IsFolder"`
}

// WebhookEvent represents a parsed Emby webhook payload.
type WebhookEvent struct {
	Event string       `json:"Event"`
	Title string       `json:"Title"`
	Item  *WebhookItem `json:"Item"`
}

// ParseWebhookEvent validates payload size, unmarshals the JSON webhook event,
// and trims whitespace from Event, Title, and Item string fields.
func ParseWebhookEvent(payload []byte) (*WebhookEvent, error) {
	if len(payload) == 0 {
		return nil, errors.New("Emby Webhook 内容为空")
	}
	if len(payload) > maxWebhookPayloadBytes {
		return nil, errors.New("Emby Webhook 内容超过 1MB 上限")
	}
	var ev WebhookEvent
	if err := json.Unmarshal(payload, &ev); err != nil {
		return nil, errors.New("解析 Emby Webhook 内容失败")
	}
	ev.Event = strings.TrimSpace(ev.Event)
	ev.Title = strings.TrimSpace(ev.Title)
	if ev.Item != nil {
		ev.Item.ID = strings.TrimSpace(ev.Item.ID)
		ev.Item.Name = strings.TrimSpace(ev.Item.Name)
		ev.Item.Type = strings.TrimSpace(ev.Item.Type)
		ev.Item.Path = strings.TrimSpace(ev.Item.Path)
	}
	return &ev, nil
}

// HandleWebhookItemAdded parses an Emby webhook ({"Event":"library.new","Item":{"Id":...}})
// and triggers a metadata refresh for the new item. Non-"library.new" events are ignored with ("", nil).
func (c *Client) HandleWebhookItemAdded(ctx context.Context, payload []byte) (string, error) {
	ev, err := ParseWebhookEvent(payload)
	if err != nil {
		return "", err
	}
	if !strings.EqualFold(ev.Event, "library.new") {
		return "", nil
	}
	if ev.Item == nil || ev.Item.ID == "" {
		return "", errors.New("Emby Webhook 缺少条目 ID")
	}
	itemID := ev.Item.ID
	if !validItemIDRegex.MatchString(itemID) {
		return "", fmt.Errorf("%w: 非法的条目 ID", ErrInvalidImageParam)
	}
	if err := c.TriggerRefreshByID(ctx, itemID, false, false); err != nil {
		return itemID, err
	}
	return itemID, nil
}

// GetItemPeople fetches the cast/crew People list for an Emby item via /Items?Ids=<itemID>&Fields=People.
func (c *Client) GetItemPeople(ctx context.Context, itemID string) ([]PersonRef, error) {
	id := strings.TrimSpace(itemID)
	if !validItemIDRegex.MatchString(id) {
		return nil, fmt.Errorf("%w: 非法的条目 ID", ErrInvalidImageParam)
	}
	if err := c.checkReady(); err != nil {
		return nil, err
	}
	params := url.Values{}
	params.Set("Ids", id)
	params.Set("Fields", "People")
	body, err := c.doGetJSON(ctx, c.opts.BaseURL+"/Items?"+params.Encode())
	if err != nil {
		return nil, err
	}
	var env struct {
		Items []struct {
			ID     string             `json:"Id"`
			People []embyBrowsePerson `json:"People"`
		} `json:"Items"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		return nil, errors.New("解析 Emby 条目演员列表失败")
	}
	if len(env.Items) == 0 {
		return nil, nil
	}
	return extractPeopleRefs(env.Items[0].People), nil
}
