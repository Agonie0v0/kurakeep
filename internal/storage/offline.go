package storage

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/base32"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"net/url"
	"strconv"
	"strings"
)

// MaxTorrentSize limits accepted .torrent payload size to 16 MiB.
const MaxTorrentSize = 16 << 20

const maxBencodeDepth = 64

// Offline status text values.
const (
	OfflineStatusRunning = "running"
	OfflineStatusDone    = "done"
	OfflineStatusFailed  = "failed"
)

// Offline clear scope values.
const (
	OfflineScopeDone    = "done"
	OfflineScopeAll     = "all"
	OfflineScopeFailed  = "failed"
	OfflineScopeRunning = "running"
)

// OfflineTask describes a single remote cloud offline download task.
// 115 and CloudDrive2 do not provide real-time download speed or peer counts,
// so speed and peers fields are intentionally excluded.
type OfflineTask struct {
	InfoHash       string  `json:"info_hash"`
	Name           string  `json:"name"`
	Size           int64   `json:"size"`
	Status         int     `json:"status"`
	StatusText     string  `json:"status_text"`
	Percent        float64 `json:"percent"`
	URL            string  `json:"url"`
	FileID         string  `json:"file_id"`
	DirID          string  `json:"dir_id"`
	AddTime        int64   `json:"add_time"`
	UpdateTime     int64   `json:"update_time"`
	CloudName      string  `json:"cloud_name,omitempty"`
	CloudAccountID string  `json:"cloud_account_id,omitempty"`
	ParentID       string  `json:"parent_id,omitempty"`
	SavePath       string  `json:"save_path,omitempty"`
}

// OfflineQuota holds offline download quota counters.
type OfflineQuota struct {
	Total int `json:"total"`
	Used  int `json:"used"`
	Left  int `json:"left"`
}

// OfflineRetryParams specifies parameters for retrying a failed offline download task.
type OfflineRetryParams struct {
	CloudName      string `json:"cloud_name"`
	CloudAccountID string `json:"cloud_account_id"`
	InfoHash       string `json:"info_hash"`
	URL            string `json:"url"`
	ParentID       string `json:"parent_id"`
	SavePath       string `json:"save_path"`
}

// OfflineListResult holds listed offline download tasks and account quota info.
type OfflineListResult struct {
	SnapshotPartial bool          `json:"-"` // Article snapshot hit its page budget; absence does not prove completion.
	Tasks           []OfflineTask `json:"tasks"`
	QuotaTotal      int           `json:"quota_total"`
	QuotaRemain     int           `json:"quota_remain"`
	Quota           *OfflineQuota `json:"quota,omitempty"`
	Backend         string        `json:"backend"`
}

// OfflineSnapshotLister checks the required inbox's account beyond the first
// page for ingestion. Other paths only need the regular one-page snapshot.
type OfflineSnapshotLister interface {
	ListOfflineSnapshot(ctx context.Context, requiredPath string, otherPaths []string) (OfflineListResult, error)
}

const offlineSnapshotPages = 5

type offlinePage struct {
	index, pages, total int
	tasks               []OfflineTask
}

// Fetch sequentially through each backend's normal request gate. Stop on
// inconsistent pagination instead of mistaking a partial history for a complete one.
func readOfflineSnapshot(ctx context.Context, backend string, fetch func(int) (offlinePage, error)) (OfflineListResult, error) {
	res := OfflineListResult{Backend: backend}
	seen := make(map[string]struct{})
	var pages, total int
	for page := 1; page <= offlineSnapshotPages; page++ {
		if err := checkContextCanceled(ctx); err != nil {
			return OfflineListResult{}, err
		}
		p, err := fetch(page)
		if err != nil {
			return OfflineListResult{}, err
		}
		if p.index != 0 && p.index != page {
			return OfflineListResult{}, fmt.Errorf("%s 离线任务请求第 %d 页，返回第 %d 页", backend, page, p.index)
		}
		pages, total = max(pages, p.pages), max(total, p.total)
		before := len(seen)
		for _, task := range p.tasks {
			seen[offlineTaskDedupKey(task)] = struct{}{}
		}
		if len(seen) == before && (page > 1 || pages > 1 || total > 0) {
			return OfflineListResult{}, fmt.Errorf("%s 离线任务第 %d 页数据为空或重复", backend, page)
		}
		// Keep all observations. A running task must take precedence even when
		// the same hash is also present in the completed history.
		res.Tasks = append(res.Tasks, p.tasks...)
		if page >= pages && len(seen) >= total {
			return res, nil
		}
	}
	res.SnapshotPartial = true
	return res, nil
}

// OfflineClient is an optional storage Client capability for cloud offline download management.
type OfflineClient interface {
	ListOfflineTasks(ctx context.Context) (OfflineListResult, error)
	AddOfflineURLs(ctx context.Context, urls []string, targetDirRef string) (hashes []string, err error)
	DeleteOfflineTasks(ctx context.Context, hashes []string, deleteFiles bool) error
	ClearOfflineTasks(ctx context.Context, scope string) error
}

// OfflinePathLister is an optional extension allowing callers to supply configured candidate paths when listing offline tasks.
type OfflinePathLister interface {
	ListOfflineTasksInPaths(ctx context.Context, candidatePaths []string) (OfflineListResult, error)
}

// OfflineForcePathLister is an optional extension allowing callers to force-refresh remote offline task caches.
type OfflineForcePathLister interface {
	OfflinePathLister
	ListOfflineTasksInPathsWithForce(ctx context.Context, candidatePaths []string, forceRefresh bool) (OfflineListResult, error)
}

// OfflineRetryClient is an optional extension for retrying failed offline download tasks.
type OfflineRetryClient interface {
	RestartOfflineTask(ctx context.Context, params OfflineRetryParams) error
}

// NormalizeOfflineScope validates and normalizes an offline clear scope string.
func NormalizeOfflineScope(scope string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(scope)) {
	case OfflineScopeDone:
		return OfflineScopeDone, nil
	case OfflineScopeAll:
		return OfflineScopeAll, nil
	case OfflineScopeFailed:
		return OfflineScopeFailed, nil
	case OfflineScopeRunning:
		return OfflineScopeRunning, nil
	default:
		return "", fmt.Errorf("不支持的离线清理范围 scope: %q（可选 done|failed|running|all）", scope)
	}
}

// ExtractMagnetInfoHash extracts a lowercase 40-char hex BTIH hash from a magnet URI if present.
func ExtractMagnetInfoHash(rawURL string) string {
	trimmed := strings.TrimSpace(rawURL)
	if len(trimmed) < 8 || !strings.EqualFold(trimmed[:7], "magnet:") {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return ""
	}
	for _, xt := range u.Query()["xt"] {
		const prefix = "urn:btih:"
		if len(xt) <= len(prefix) || !strings.EqualFold(xt[:len(prefix)], prefix) {
			continue
		}
		rawHash := strings.TrimSpace(xt[len(prefix):])
		if len(rawHash) == 40 {
			if decoded, err := hex.DecodeString(rawHash); err == nil && len(decoded) == 20 {
				return hex.EncodeToString(decoded)
			}
		}
		if len(rawHash) == 32 {
			if decoded, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(strings.ToUpper(rawHash)); err == nil && len(decoded) == 20 {
				return hex.EncodeToString(decoded)
			}
		}
	}
	return ""
}

// TorrentToMagnet parses a .torrent bencode payload, computes the SHA-1 info_hash
// over the exact raw byte span of the top-level "info" dictionary, and constructs
// a magnet:?xt=urn:btih:<hash>&dn=<name> URI.
func TorrentToMagnet(data []byte) (magnetURL, name, infoHash string, err error) {
	if len(data) == 0 {
		return "", "", "", errors.New("种子文件为空")
	}
	if len(data) > MaxTorrentSize {
		return "", "", "", fmt.Errorf("种子文件超过 %d 字节大小限制", MaxTorrentSize)
	}

	p := &bencodeParser{data: data}
	topVal, err := p.parseValue(0)
	if err != nil {
		return "", "", "", fmt.Errorf("非法 bencode 种子数据: %w", err)
	}
	if p.pos != len(data) {
		return "", "", "", errors.New("非法 bencode 种子数据: 存在多余尾部字节")
	}
	if topVal.kind != bencodeDict {
		return "", "", "", errors.New("非法种子文件: 根节点必须为 bencode 字典")
	}

	infoEntry, ok := topVal.dict["info"]
	if !ok {
		return "", "", "", errors.New("非法种子文件: 缺少 info 字典")
	}
	if infoEntry.kind != bencodeDict {
		return "", "", "", errors.New("非法种子文件: info 字段必须为字典")
	}

	name, err = extractTorrentName(infoEntry.dict)
	if err != nil {
		return "", "", "", err
	}
	if err := validateTorrentInfo(infoEntry.dict); err != nil {
		return "", "", "", err
	}

	sum := sha1.Sum(data[infoEntry.start:infoEntry.end])
	infoHash = hex.EncodeToString(sum[:])

	var mb strings.Builder
	mb.WriteString("magnet:?xt=urn:btih:")
	mb.WriteString(infoHash)
	mb.WriteString("&dn=")
	mb.WriteString(encodeMagnetDN(name))
	for _, tr := range extractTorrentTrackers(topVal.dict) {
		mb.WriteString("&tr=")
		mb.WriteString(url.QueryEscape(tr))
	}
	magnetURL = mb.String()
	return magnetURL, name, infoHash, nil
}

func extractTorrentTrackers(root map[string]bencodeValue) []string {
	var trackers []string
	seen := make(map[string]struct{})
	addTracker := func(raw []byte) {
		if len(raw) == 0 || bytes.IndexByte(raw, 0) >= 0 {
			return
		}
		s := strings.TrimSpace(string(raw))
		if s == "" || strings.ContainsAny(s, "\r\n\t ") {
			return
		}
		u, err := url.Parse(s)
		if err != nil || u.Scheme == "" {
			return
		}
		if _, exists := seen[s]; exists {
			return
		}
		seen[s] = struct{}{}
		trackers = append(trackers, s)
	}

	if ann, ok := root["announce"]; ok && ann.kind == bencodeBytes {
		addTracker(ann.bytes)
	}
	if annList, ok := root["announce-list"]; ok && annList.kind == bencodeList {
		for _, tier := range annList.list {
			switch tier.kind {
			case bencodeList:
				for _, item := range tier.list {
					if item.kind == bencodeBytes {
						addTracker(item.bytes)
					}
				}
			case bencodeBytes:
				addTracker(tier.bytes)
			}
		}
	}
	return trackers
}

func extractTorrentName(info map[string]bencodeValue) (string, error) {
	for _, key := range []string{"name.utf-8", "name"} {
		v, ok := info[key]
		if !ok {
			continue
		}
		if v.kind != bencodeBytes {
			return "", fmt.Errorf("非法种子文件: info.%s 必须为字符串", key)
		}
		if bytes.IndexByte(v.bytes, 0) >= 0 {
			return "", fmt.Errorf("非法种子文件: info.%s 包含非法空字节", key)
		}
		if s := strings.TrimSpace(string(v.bytes)); s != "" {
			return s, nil
		}
	}
	return "", errors.New("非法种子文件: info 缺少有效的 name 字段")
}

func validateTorrentInfo(info map[string]bencodeValue) error {
	lengthVal, hasLength := info["length"]
	filesVal, hasFiles := info["files"]
	if hasLength && hasFiles {
		return errors.New("非法种子文件: info 不能同时包含 length 与 files")
	}
	if hasLength {
		if lengthVal.kind != bencodeInt || lengthVal.intVal < 0 {
			return errors.New("非法种子文件: info.length 必须为非负整数")
		}
	}
	if hasFiles {
		if filesVal.kind != bencodeList || len(filesVal.list) == 0 {
			return errors.New("非法种子文件: info.files 必须为非空列表")
		}
		for idx, item := range filesVal.list {
			if item.kind != bencodeDict {
				return fmt.Errorf("非法种子文件: info.files[%d] 必须为字典", idx)
			}
			fLen, ok := item.dict["length"]
			if !ok || fLen.kind != bencodeInt || fLen.intVal < 0 {
				return fmt.Errorf("非法种子文件: info.files[%d] 缺少有效的 length", idx)
			}
			pathVal, ok := item.dict["path.utf-8"]
			if !ok {
				pathVal, ok = item.dict["path"]
			}
			if !ok || pathVal.kind != bencodeList || len(pathVal.list) == 0 {
				return fmt.Errorf("非法种子文件: info.files[%d] 缺少有效的 path 列表", idx)
			}
			for _, seg := range pathVal.list {
				if seg.kind != bencodeBytes || len(seg.bytes) == 0 || bytes.IndexByte(seg.bytes, 0) >= 0 {
					return fmt.Errorf("非法种子文件: info.files[%d].path 包含无效路径段", idx)
				}
			}
		}
	}
	return nil
}

func encodeMagnetDN(name string) string {
	return strings.ReplaceAll(url.QueryEscape(name), "+", "%20")
}

type bencodeKind uint8

const (
	bencodeBytes bencodeKind = iota + 1
	bencodeInt
	bencodeList
	bencodeDict
)

type bencodeValue struct {
	kind   bencodeKind
	start  int
	end    int
	bytes  []byte
	intVal int64
	list   []bencodeValue
	dict   map[string]bencodeValue
}

type bencodeParser struct {
	data []byte
	pos  int
}

func (p *bencodeParser) parseValue(depth int) (bencodeValue, error) {
	if depth > maxBencodeDepth {
		return bencodeValue{}, errors.New("嵌套深度超过限制")
	}
	if p.pos >= len(p.data) {
		return bencodeValue{}, errors.New("意外的数据结束")
	}

	start := p.pos
	switch b := p.data[p.pos]; {
	case b == 'i':
		return p.parseInt(start)
	case b == 'l':
		return p.parseList(start, depth)
	case b == 'd':
		return p.parseDict(start, depth)
	case b >= '0' && b <= '9':
		return p.parseBytes(start)
	default:
		return bencodeValue{}, fmt.Errorf("偏移 %d 存在无效标识字节 0x%02x", p.pos, b)
	}
}

func (p *bencodeParser) parseInt(start int) (bencodeValue, error) {
	p.pos++ // skip 'i'
	endIdx := bytes.IndexByte(p.data[p.pos:], 'e')
	if endIdx < 0 {
		return bencodeValue{}, errors.New("整数缺少结束符 'e'")
	}
	raw := p.data[p.pos : p.pos+endIdx]
	if len(raw) == 0 {
		return bencodeValue{}, errors.New("整数内容为空")
	}
	if raw[0] == '-' {
		if len(raw) == 1 || raw[1] == '0' {
			return bencodeValue{}, errors.New("非法的负整数格式")
		}
	} else if len(raw) > 1 && raw[0] == '0' {
		return bencodeValue{}, errors.New("整数存在非法前导零")
	}
	for i, c := range raw {
		if i == 0 && c == '-' {
			continue
		}
		if c < '0' || c > '9' {
			return bencodeValue{}, errors.New("整数包含非数字字符")
		}
	}
	val, err := strconv.ParseInt(string(raw), 10, 64)
	if err != nil {
		return bencodeValue{}, fmt.Errorf("整数解析失败: %w", err)
	}
	p.pos += endIdx + 1 // include 'e'
	return bencodeValue{kind: bencodeInt, start: start, end: p.pos, intVal: val}, nil
}

func (p *bencodeParser) parseBytes(start int) (bencodeValue, error) {
	colonRel := bytes.IndexByte(p.data[p.pos:], ':')
	if colonRel <= 0 {
		return bencodeValue{}, errors.New("字符串缺少长度分隔符 ':'")
	}
	lenRaw := p.data[p.pos : p.pos+colonRel]
	if len(lenRaw) > 1 && lenRaw[0] == '0' {
		return bencodeValue{}, errors.New("字符串长度存在非法前导零")
	}
	for _, c := range lenRaw {
		if c < '0' || c > '9' {
			return bencodeValue{}, errors.New("字符串长度包含非数字字符")
		}
	}
	n, err := strconv.Atoi(string(lenRaw))
	if err != nil || n < 0 {
		return bencodeValue{}, errors.New("字符串长度无效或溢出")
	}
	p.pos += colonRel + 1
	if n > len(p.data)-p.pos {
		return bencodeValue{}, errors.New("字符串内容超出数据边界")
	}
	content := p.data[p.pos : p.pos+n]
	p.pos += n
	return bencodeValue{kind: bencodeBytes, start: start, end: p.pos, bytes: content}, nil
}

func (p *bencodeParser) parseList(start, depth int) (bencodeValue, error) {
	p.pos++ // skip 'l'
	var items []bencodeValue
	for {
		if p.pos >= len(p.data) {
			return bencodeValue{}, errors.New("列表缺少结束符 'e'")
		}
		if p.data[p.pos] == 'e' {
			p.pos++
			return bencodeValue{kind: bencodeList, start: start, end: p.pos, list: items}, nil
		}
		v, err := p.parseValue(depth + 1)
		if err != nil {
			return bencodeValue{}, err
		}
		items = append(items, v)
	}
}

func (p *bencodeParser) parseDict(start, depth int) (bencodeValue, error) {
	p.pos++ // skip 'd'
	dict := make(map[string]bencodeValue)
	for {
		if p.pos >= len(p.data) {
			return bencodeValue{}, errors.New("字典缺少结束符 'e'")
		}
		if p.data[p.pos] == 'e' {
			p.pos++
			return bencodeValue{kind: bencodeDict, start: start, end: p.pos, dict: dict}, nil
		}
		if p.data[p.pos] < '0' || p.data[p.pos] > '9' {
			return bencodeValue{}, errors.New("字典键必须为字符串")
		}
		keyVal, err := p.parseBytes(p.pos)
		if err != nil {
			return bencodeValue{}, err
		}
		key := string(keyVal.bytes)
		if _, dup := dict[key]; dup {
			return bencodeValue{}, fmt.Errorf("字典存在重复键 %q", key)
		}
		val, err := p.parseValue(depth + 1)
		if err != nil {
			return bencodeValue{}, err
		}
		dict[key] = val
	}
}

func checkContextCanceled(ctx context.Context) error {
	if ctx != nil && ctx.Err() != nil {
		return &StopRunError{Message: "任务已取消", Err: ctx.Err()}
	}
	return nil
}

func cleanNonEmptyStrings(items []string) []string {
	out := make([]string, 0, len(items))
	for _, s := range items {
		if trimmed := strings.TrimSpace(s); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func clampPercent(p float64) float64 {
	if math.IsNaN(p) || math.IsInf(p, 0) || p < 0 {
		return 0
	}
	if p > 100 {
		return 100
	}
	return p
}
