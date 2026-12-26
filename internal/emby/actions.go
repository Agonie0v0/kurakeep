package emby

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

var (
	// ErrItemNotFound indicates the requested Emby item was not found (HTTP 404).
	ErrItemNotFound = errors.New("未找到对应的 Emby 条目")
	// ErrDeleteForbidden indicates Emby rejected deleting the item due to insufficient user permissions (HTTP 401/403).
	ErrDeleteForbidden = errors.New("Emby 拒绝删除该条目，请检查 Emby API 对应用户的「允许删除媒体」权限")
	// ErrDeleteReadOnly indicates Emby failed to delete media due to a server error or read-only filesystem mount.
	ErrDeleteReadOnly = errors.New("Emby 删除媒体失败，请检查 Emby 挂载目录写权限")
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

// DeleteItem deletes an Emby item natively via DELETE {BaseURL}/Items/{itemID}.
func (c *Client) DeleteItem(ctx context.Context, itemID string) error {
	id, err := validateEmbyActionItemID(itemID, "条目 ID")
	if err != nil {
		return err
	}
	if err := c.checkReady(); err != nil {
		return err
	}

	endpoint := c.opts.BaseURL + "/Items/" + url.PathEscape(id)
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, endpoint, nil)
	if err != nil {
		return fmt.Errorf("构造 Emby 删除请求失败: %s", c.sanitizeError(err))
	}
	req.Header.Set("X-Emby-Token", c.opts.APIKey)
	req.Header.Set("Accept", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("连接 Emby 失败: %s", c.sanitizeError(err))
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBodyBytes))
	if err != nil {
		return fmt.Errorf("读取 Emby 响应失败: %s", c.sanitize(err.Error()))
	}

	switch {
	case resp.StatusCode >= 200 && resp.StatusCode < 300:
		return nil
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return ErrDeleteForbidden
	case resp.StatusCode == http.StatusNotFound:
		return ErrItemNotFound
	case looksLikeReadOnlyDeleteError(string(respBody)):
		return fmt.Errorf("%w: Emby 挂载目录为只读或无写权限 (HTTP %d)", ErrDeleteReadOnly, resp.StatusCode)
	case resp.StatusCode >= http.StatusInternalServerError:
		return fmt.Errorf("%w (HTTP %d)", ErrDeleteReadOnly, resp.StatusCode)
	default:
		return fmt.Errorf("Emby 删除条目失败 (HTTP %d)", resp.StatusCode)
	}
}
