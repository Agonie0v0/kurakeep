package emby

import (
	"context"
	"errors"
	"fmt"
	"html"
	"io"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

const maxEmbyRespSnippetRunes = 180

var (
	// ErrItemNotFound indicates the requested Emby item was not found (HTTP 404).
	ErrItemNotFound = errors.New("未找到对应的 Emby 条目")
	// ErrDeleteForbidden indicates Emby rejected deleting the item due to insufficient user permissions (HTTP 401/403).
	ErrDeleteForbidden = errors.New("Emby 拒绝删除该条目，请检查 Emby API 对应用户的「允许删除媒体」权限")
	// ErrDeleteReadOnly indicates Emby failed to delete media due to a server error or read-only filesystem mount.
	ErrDeleteReadOnly = errors.New("Emby 删除媒体失败，请检查 Emby 挂载目录写权限")
	// ErrDeleteRequiresUserContext indicates Emby rejected DELETE because a global dashboard API key lacks user context (HTTP 400).
	ErrDeleteRequiresUserContext = errors.New("Emby 全局 API Key 缺少用户上下文，无法直接调用 Emby 原生删除")

	embyHTMLTagRe = regexp.MustCompile(`</?[a-zA-Z][a-zA-Z0-9]*(?:\s[^>]*)?>`)
)

func validateEmbyActionItemID(itemID, label string) (string, error) {
	id := strings.TrimSpace(itemID)
	if !validItemIDRegex.MatchString(id) {
		return "", fmt.Errorf("%w: 非法的%s", ErrInvalidImageParam, label)
	}
	return id, nil
}

// TriggerLibraryRefresh triggers a full Emby library scan when libraryID is empty,
// or refreshes a specific Emby library/folder item when libraryID is provided.
func (c *Client) TriggerLibraryRefresh(ctx context.Context, libraryID string) error {
	if err := c.checkReady(); err != nil {
		return err
	}
	trimmed := strings.TrimSpace(libraryID)
	if trimmed != "" {
		id, err := validateEmbyActionItemID(trimmed, "媒体库 ID")
		if err != nil {
			return err
		}
		endpoint := c.opts.BaseURL + "/Items/" + url.PathEscape(id) + "/Refresh?Recursive=true&MetadataRefreshMode=Default&ImageRefreshMode=Default"
		if _, err := c.doSend(ctx, http.MethodPost, endpoint, "", nil); err != nil {
			if isNotFoundStatusErr(err) {
				return ErrItemNotFound
			}
			return fmt.Errorf("触发 Emby 媒体库刷新失败: %w", err)
		}
		return nil
	}

	endpoint := c.opts.BaseURL + "/Library/Refresh"
	if _, err := c.doSend(ctx, http.MethodPost, endpoint, "", nil); err != nil {
		return fmt.Errorf("触发 Emby 全库扫描失败: %w", err)
	}
	return nil
}

// SetItemPlayed marks an Emby item as played (POST) or unplayed (DELETE) for the preferred user.
func (c *Client) SetItemPlayed(ctx context.Context, itemID string, played bool) error {
	id, err := validateEmbyActionItemID(itemID, "条目 ID")
	if err != nil {
		return err
	}
	if err := c.checkReady(); err != nil {
		return err
	}
	uid, err := c.resolvePreferredUserID(ctx)
	if err != nil {
		return err
	}
	if uid == "" {
		return errors.New("未能获取 Emby 用户信息，请检查 API Key 权限")
	}

	method := http.MethodDelete
	if played {
		method = http.MethodPost
	}
	endpoint := fmt.Sprintf("%s/Users/%s/PlayedItems/%s", c.opts.BaseURL, url.PathEscape(uid), url.PathEscape(id))
	if _, err := c.doSend(ctx, method, endpoint, "", nil); err != nil {
		if isNotFoundStatusErr(err) {
			return ErrItemNotFound
		}
		return fmt.Errorf("更新 Emby 已看状态失败: %w", err)
	}
	return nil
}

// SetItemFavorite marks an Emby item as favorite (POST) or unfavorite (DELETE) for the preferred user.
func (c *Client) SetItemFavorite(ctx context.Context, itemID string, favorite bool) error {
	id, err := validateEmbyActionItemID(itemID, "条目 ID")
	if err != nil {
		return err
	}
	if err := c.checkReady(); err != nil {
		return err
	}
	uid, err := c.resolvePreferredUserID(ctx)
	if err != nil {
		return err
	}
	if uid == "" {
		return errors.New("未能获取 Emby 用户信息，请检查 API Key 权限")
	}

	method := http.MethodDelete
	if favorite {
		method = http.MethodPost
	}
	endpoint := fmt.Sprintf("%s/Users/%s/FavoriteItems/%s", c.opts.BaseURL, url.PathEscape(uid), url.PathEscape(id))
	if _, err := c.doSend(ctx, method, endpoint, "", nil); err != nil {
		if isNotFoundStatusErr(err) {
			return ErrItemNotFound
		}
		return fmt.Errorf("更新 Emby 收藏状态失败: %w", err)
	}
	return nil
}

// NotifyMediaUpdated notifies Emby directly about a changed Emby-visible path (e.g. "Deleted", "Modified", "Created")
// via POST /Library/Media/Updated. When updateType is "Deleted", it also notifies the parent directory as "Modified".
func (c *Client) NotifyMediaUpdated(ctx context.Context, embyPath, updateType string) error {
	if err := c.checkReady(); err != nil {
		return err
	}
	trimmed := strings.TrimSpace(embyPath)
	if trimmed == "" {
		return nil
	}
	ut := strings.TrimSpace(updateType)
	if ut == "" {
		ut = "Modified"
	}
	updates := []mediaUpdateItem{{
		Path:       trimmed,
		UpdateType: ut,
	}}
	if strings.EqualFold(ut, "Deleted") {
		if parent := embyParentDir(trimmed); parent != "" {
			updates = append(updates, mediaUpdateItem{
				Path:       parent,
				UpdateType: "Modified",
			})
		}
	}
	return c.postMediaUpdates(ctx, updates)
}

func (c *Client) formatEmbyRespSnippet(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	lower := strings.ToLower(trimmed)
	for _, marker := range []string{
		"<!doctype html",
		"<html",
		"<head>",
		"<head ",
		"<body>",
		"<body ",
		"<title>",
		"<script",
		"<style",
	} {
		if strings.Contains(lower, marker) {
			return ""
		}
	}

	cleaned := embyHTMLTagRe.ReplaceAllString(trimmed, " ")
	cleaned = html.UnescapeString(cleaned)
	if c != nil {
		cleaned = c.sanitize(cleaned)
	}
	cleaned = strings.Join(strings.Fields(cleaned), " ")
	if cleaned == "" {
		return ""
	}
	runes := []rune(cleaned)
	if len(runes) > maxEmbyRespSnippetRunes {
		return string(runes[:maxEmbyRespSnippetRunes-3]) + "..."
	}
	return cleaned
}

func looksLikeReadOnlyDeleteError(body string) bool {
	lower := strings.ToLower(strings.TrimSpace(body))
	if lower == "" {
		return false
	}
	for _, kw := range []string{
		"read-only",
		"readonly",
		"read only",
		"erofs",
		"permission denied",
		"access denied",
		"unauthorizedaccess",
		"not writable",
		"is denied",
	} {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	return false
}

func looksLikeUserContextDeleteError(status int, body string) bool {
	if status != http.StatusBadRequest {
		return false
	}
	lower := strings.ToLower(html.UnescapeString(strings.TrimSpace(body)))
	if lower == "" {
		return false
	}
	for _, kw := range []string{
		"parameter 'user'",
		"value cannot be null",
		"requires authentication as user",
		"not authorized",
		"not allowed",
		"cannot delete",
		"cannot be deleted",
	} {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	return false
}

func (c *Client) classifyDeleteRespError(status int, rawBody string) (err error, priority int) {
	snippet := c.formatEmbyRespSnippet(rawBody)
	switch {
	case looksLikeReadOnlyDeleteError(rawBody):
		if snippet != "" {
			return fmt.Errorf("%w: Emby 挂载目录为只读或无写权限 (HTTP %d): %s", ErrDeleteReadOnly, status, snippet), 4
		}
		return fmt.Errorf("%w: Emby 挂载目录为只读或无写权限 (HTTP %d)", ErrDeleteReadOnly, status), 4
	case looksLikeUserContextDeleteError(status, rawBody):
		if snippet != "" {
			return fmt.Errorf("%w: %s", ErrDeleteRequiresUserContext, snippet), 3
		}
		return ErrDeleteRequiresUserContext, 3
	case status >= http.StatusInternalServerError:
		if snippet != "" {
			return fmt.Errorf("%w (HTTP %d): %s", ErrDeleteReadOnly, status, snippet), 4
		}
		return fmt.Errorf("%w (HTTP %d)", ErrDeleteReadOnly, status), 4
	default:
		if snippet != "" {
			prio := 1
			if status == http.StatusBadRequest {
				prio = 2
			}
			return fmt.Errorf("Emby 删除条目失败 (HTTP %d): %s", status, snippet), prio
		}
		prio := 0
		if status == http.StatusBadRequest {
			prio = 1
		}
		return fmt.Errorf("Emby 删除条目失败 (HTTP %d)", status), prio
	}
}

// DeleteItem deletes an Emby item natively, trying compatible Emby delete endpoints in sequence
// when the primary DELETE /Items/{id} returns HTTP 400 or 405.
func (c *Client) DeleteItem(ctx context.Context, itemID string) error {
	id, err := validateEmbyActionItemID(itemID, "条目 ID")
	if err != nil {
		return err
	}
	if err := c.checkReady(); err != nil {
		return err
	}

	type deleteAttempt struct {
		method   string
		endpoint string
	}
	attempts := []deleteAttempt{
		{method: http.MethodDelete, endpoint: c.opts.BaseURL + "/Items/" + url.PathEscape(id)},
		{method: http.MethodDelete, endpoint: c.opts.BaseURL + "/Items?Ids=" + url.QueryEscape(id)},
		{method: http.MethodPost, endpoint: c.opts.BaseURL + "/Items/Delete?Ids=" + url.QueryEscape(id)},
	}

	var (
		bestErr  error
		bestPrio = -1
	)

	for idx, att := range attempts {
		req, reqErr := http.NewRequestWithContext(ctx, att.method, att.endpoint, nil)
		if reqErr != nil {
			return fmt.Errorf("构造 Emby 删除请求失败: %s", c.sanitizeError(reqErr))
		}
		req.Header.Set("X-Emby-Token", c.opts.APIKey)
		req.Header.Set("Accept", "application/json")

		resp, doErr := c.httpClient.Do(req)
		if doErr != nil {
			return fmt.Errorf("连接 Emby 失败: %s", c.sanitizeError(doErr))
		}
		respBody, readErr := io.ReadAll(io.LimitReader(resp.Body, maxResponseBodyBytes))
		_ = resp.Body.Close()
		if readErr != nil {
			return fmt.Errorf("读取 Emby 响应失败: %s", c.sanitize(readErr.Error()))
		}

		status := resp.StatusCode
		bodyStr := string(respBody)

		switch {
		case status >= 200 && status < 300:
			return nil
		case status == http.StatusUnauthorized || status == http.StatusForbidden:
			return ErrDeleteForbidden
		case status == http.StatusNotFound:
			if idx == 0 {
				return ErrItemNotFound
			}
			// Fallback endpoint route may not exist on older/custom Emby builds; continue to next fallback.
			continue
		case looksLikeReadOnlyDeleteError(bodyStr), status >= http.StatusInternalServerError:
			classified, _ := c.classifyDeleteRespError(status, bodyStr)
			return classified
		case status == http.StatusBadRequest || status == http.StatusMethodNotAllowed:
			classified, prio := c.classifyDeleteRespError(status, bodyStr)
			if bestErr == nil || prio > bestPrio {
				bestErr = classified
				bestPrio = prio
			}
			continue
		default:
			classified, _ := c.classifyDeleteRespError(status, bodyStr)
			return classified
		}
	}

	if bestErr != nil {
		return bestErr
	}
	return errors.New("Emby 删除条目失败")
}

// OpenVideoStream opens a streaming HTTP response from Emby for direct playback or transcoding.
// IMPORTANT: Uses a dedicated zero-Timeout HTTP transport/client bound only to ctx so long videos never time out at 15s!
func (c *Client) OpenVideoStream(ctx context.Context, itemID string, transcode bool, seekSec float64, rangeHeader, ifRangeHeader string) (*http.Response, error) {
	id, err := validateEmbyActionItemID(itemID, "条目 ID")
	if err != nil {
		return nil, err
	}
	if err := c.checkReady(); err != nil {
		return nil, err
	}

	var endpoint string
	if !transcode {
		endpoint = c.opts.BaseURL + "/Videos/" + url.PathEscape(id) + "/stream?static=true"
	} else {
		endpoint = c.opts.BaseURL + "/Videos/" + url.PathEscape(id) + "/stream.mp4?VideoCodec=h264&AudioCodec=aac&AudioBitrate=192000&VideoBitrate=6000000"
		if !math.IsNaN(seekSec) && !math.IsInf(seekSec, 0) && seekSec > 0 {
			ticks := int64(seekSec * 10_000_000)
			if ticks > 0 {
				endpoint += "&StartTimeTicks=" + strconv.FormatInt(ticks, 10)
			}
		}
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("构造 Emby 视频流请求失败: %s", c.sanitizeError(err))
	}
	req.Header.Set("X-Emby-Token", c.opts.APIKey)
	if !transcode {
		if rng := strings.TrimSpace(rangeHeader); rng != "" {
			req.Header.Set("Range", rng)
		}
		if ifRng := strings.TrimSpace(ifRangeHeader); ifRng != "" {
			req.Header.Set("If-Range", ifRng)
		}
	}

	streamClient := &http.Client{
		Transport:     c.httpClient.Transport,
		Timeout:       0,
		CheckRedirect: c.httpClient.CheckRedirect,
	}
	resp, err := streamClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("连接 Emby 视频流失败: %s", c.sanitizeError(err))
	}
	return resp, nil
}
