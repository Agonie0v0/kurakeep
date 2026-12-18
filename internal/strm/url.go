package strm

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"path"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Agonie0v0/kurakeep/internal/config"
)

const playbackSigByteLen = 16

// ContentInput holds the inputs needed to build the contents of a .strm file.
type ContentInput struct {
	Backend       string
	CloudFilePath string
	FileID        string
	PickCode      string
	FileName      string
}

// GenerateSignSecret generates a cryptographically random 32-byte (64-hex) HMAC secret.
func GenerateSignSecret() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("生成签名密钥失败: %w", err)
	}
	return hex.EncodeToString(buf), nil
}

// ComputeSignature computes the truncated 16-byte (32-hex) HMAC-SHA256 signature for a playback URL.
// Returns "" if secret is empty.
func ComputeSignature(secret, backend, ref, fileName string) string {
	sec := strings.TrimSpace(secret)
	if sec == "" {
		return ""
	}
	sum := computeSignatureBytes(sec, backend, ref, fileName)
	return hex.EncodeToString(sum)
}

// VerifySignature verifies sig against the expected HMAC-SHA256 signature in constant time.
func VerifySignature(secret, backend, ref, fileName, sig string) bool {
	sec := strings.TrimSpace(secret)
	if sec == "" {
		return false
	}
	got, err := hex.DecodeString(strings.TrimSpace(sig))
	if err != nil || len(got) != playbackSigByteLen {
		return false
	}
	expected := computeSignatureBytes(sec, backend, ref, fileName)
	return hmac.Equal(got, expected)
}

func computeSignatureBytes(secret, backend, ref, fileName string) []byte {
	payload := strings.Join([]string{
		strings.ToLower(strings.TrimSpace(backend)),
		ref,
		fileName,
	}, "\n")
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(payload))
	return mac.Sum(nil)[:playbackSigByteLen]
}

// EncodePlaybackRef115 encodes a 115 playback reference, preferring pickCode and falling back to "fid:<fileID>".
func EncodePlaybackRef115(pickCode, fileID string) string {
	if pc := strings.TrimSpace(pickCode); pc != "" {
		return pc
	}
	if fid := strings.TrimSpace(fileID); fid != "" {
		return "fid:" + fid
	}
	return ""
}

// DecodePlaybackRef115 decodes a 115 playback reference into either pickCode or fileID.
func DecodePlaybackRef115(ref string) (pickCode, fileID string, err error) {
	trimmed := strings.TrimSpace(ref)
	if trimmed == "" {
		return "", "", errors.New("115 播放引用不能为空")
	}
	if strings.HasPrefix(trimmed, "fid:") {
		fid := strings.TrimSpace(strings.TrimPrefix(trimmed, "fid:"))
		if fid == "" {
			return "", "", errors.New("115 文件 ID 引用无效")
		}
		return "", fid, nil
	}
	return trimmed, "", nil
}

// EncodePlaybackRefCD2 encodes a cloud path for CD2/local playback using base64.RawURLEncoding.
func EncodePlaybackRefCD2(cloudPath string) string {
	norm := strings.ReplaceAll(strings.TrimSpace(cloudPath), `\`, "/")
	if norm == "" {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString([]byte(norm))
}

// DecodePlaybackRefCD2 decodes a base64.RawURLEncoding CD2/local playback reference.
func DecodePlaybackRefCD2(ref string) (string, error) {
	trimmed := strings.TrimSpace(ref)
	if trimmed == "" {
		return "", errors.New("CD2 播放引用不能为空")
	}
	raw, err := base64.RawURLEncoding.DecodeString(trimmed)
	if err != nil {
		return "", fmt.Errorf("解码 CD2 播放引用失败: %w", err)
	}
	decoded := string(raw)
	if strings.TrimSpace(decoded) == "" {
		return "", errors.New("CD2 播放引用内容为空")
	}
	return decoded, nil
}

// EncodeURLSegment encodes a single URL path segment:
// - Spaces are always encoded as "%20" (never "+").
// - Special ASCII characters (including %, ?, &, =, +, #, /, ;, etc.) are always percent-encoded.
// - Non-ASCII characters (e.g. CJK) are percent-encoded when encodeNonASCII is true, or kept verbatim when false.
func EncodeURLSegment(seg string, encodeNonASCII bool) string {
	if seg == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(seg))
	for i := 0; i < len(seg); {
		r, size := utf8.DecodeRuneInString(seg[i:])
		if r < 0x80 && size == 1 {
			c := seg[i]
			if isURLUnreserved(c) {
				b.WriteByte(c)
			} else {
				writePercentByte(&b, c)
			}
			i++
			continue
		}
		if encodeNonASCII || r == utf8.RuneError || unicode.IsSpace(r) || unicode.IsControl(r) {
			for j := 0; j < size; j++ {
				writePercentByte(&b, seg[i+j])
			}
		} else {
			b.WriteRune(r)
		}
		i += size
	}
	return b.String()
}

// EncodeURLPath encodes each segment of a slash-separated path while preserving "/" separators.
func EncodeURLPath(rawPath string, encodeNonASCII bool) string {
	if rawPath == "" {
		return ""
	}
	normalized := strings.ReplaceAll(rawPath, `\`, "/")
	parts := strings.Split(normalized, "/")
	for i, part := range parts {
		parts[i] = EncodeURLSegment(part, encodeNonASCII)
	}
	return strings.Join(parts, "/")
}

func isURLUnreserved(c byte) bool {
	return (c >= 'A' && c <= 'Z') ||
		(c >= 'a' && c <= 'z') ||
		(c >= '0' && c <= '9') ||
		c == '-' || c == '_' || c == '.' || c == '~'
}

func writePercentByte(b *strings.Builder, c byte) {
	const hexDigits = "0123456789ABCDEF"
	b.WriteByte('%')
	b.WriteByte(hexDigits[c>>4])
	b.WriteByte(hexDigits[c&0x0F])
}

// BuildStrmContent computes the target line written into a .strm file according to cfg.Strm.ContentMode.
func BuildStrmContent(cfg config.AppConfig, in ContentInput) (string, error) {
	mode := strings.ToLower(strings.TrimSpace(cfg.Strm.ContentMode))
	if mode == "" {
		mode = config.StrmContentKuraKeep302
	}

	fileName := strings.TrimSpace(in.FileName)
	if fileName == "" && strings.TrimSpace(in.CloudFilePath) != "" {
		fileName = path.Base(strings.ReplaceAll(strings.TrimSpace(in.CloudFilePath), `\`, "/"))
		if fileName == "." || fileName == "/" {
			fileName = ""
		}
	}

	switch mode {
	case config.StrmContentKuraKeep302:
		return buildKuraKeep302Content(cfg, in, fileName)
	case config.StrmContentPathReplace:
		return buildPathReplaceContent(cfg, in)
	case config.StrmContentURLPrefix:
		return buildURLPrefixContent(cfg, in)
	default:
		return "", fmt.Errorf("不支持的 STRM 内容模式: %s", cfg.Strm.ContentMode)
	}
}

func buildKuraKeep302Content(cfg config.AppConfig, in ContentInput, fileName string) (string, error) {
	baseURL := strings.TrimRight(strings.TrimSpace(cfg.Strm.PlaybackBaseURL), "/")
	if baseURL == "" {
		return "", errors.New("未配置 STRM 播放基础地址 (playback_base_url)")
	}
	secret := strings.TrimSpace(cfg.Strm.SignSecret)
	if secret == "" {
		return "", errors.New("未配置 STRM 签名密钥 (sign_secret)，无法生成 kurakeep_302 播放地址")
	}
	if fileName == "" {
		return "", errors.New("缺少视频文件名，无法生成播放地址")
	}

	backend := strings.ToLower(strings.TrimSpace(in.Backend))
	if backend == "" {
		backend = strings.ToLower(strings.TrimSpace(cfg.Backend))
	}
	if backend == "" {
		backend = config.BackendCD2
	}

	var ref string
	switch backend {
	case config.Backend115:
		ref = EncodePlaybackRef115(in.PickCode, in.FileID)
		if ref == "" {
			return "", errors.New("115 视频缺少 pick_code 与 file_id")
		}
	case config.BackendCD2, config.BackendLocal:
		cloudPath := strings.TrimSpace(in.CloudFilePath)
		if cloudPath == "" {
			cloudPath = strings.TrimSpace(in.FileID)
		}
		ref = EncodePlaybackRefCD2(cloudPath)
		if ref == "" {
			return "", errors.New("视频缺少云端文件路径")
		}
	default:
		return "", fmt.Errorf("不支持的存储后端: %s", backend)
	}

	sig := ComputeSignature(secret, backend, ref, fileName)
	encodedName := EncodeURLSegment(fileName, cfg.Strm.URLEncode)
	return fmt.Sprintf("%s/strm/play/%s/%s/%s?sig=%s",
		baseURL,
		url.PathEscape(backend),
		url.PathEscape(ref),
		encodedName,
		sig,
	), nil
}

func buildPathReplaceContent(cfg config.AppConfig, in ContentInput) (string, error) {
	srcPath := strings.TrimSpace(in.CloudFilePath)
	if srcPath == "" {
		srcPath = strings.TrimSpace(in.FileID)
	}
	if srcPath == "" {
		return "", errors.New("缺少云端文件路径")
	}
	normSrc := normalizeCloudPath(srcPath)

	// Prefer longest boundary-aware matching PrefixRule with ContentPrefix configured.
	var (
		bestPrefix string
		bestRule   config.StrmPrefixRule
		bestSuffix string
		foundRule  bool
	)
	for _, rule := range cfg.Strm.PrefixRules {
		if strings.TrimSpace(rule.ContentPrefix) == "" {
			continue
		}
		normPrefix := normalizeCloudPath(rule.CloudPrefix)
		if normPrefix == "" {
			continue
		}
		suffix, matched := matchCloudPrefix(normSrc, normPrefix)
		if !matched {
			continue
		}
		if !foundRule || len(normPrefix) > len(bestPrefix) {
			bestPrefix = normPrefix
			bestRule = rule
			bestSuffix = suffix
			foundRule = true
		}
	}
	if foundRule {
		return joinContentTargetPrefix(bestRule.ContentPrefix, bestSuffix), nil
	}

	from := strings.TrimSpace(cfg.Strm.PathReplaceFrom)
	to := strings.TrimSpace(cfg.Strm.PathReplaceTo)
	if from != "" {
		if suffix, matched := matchCloudPrefix(normSrc, from); matched {
			if to == "" {
				return suffix, nil
			}
			return joinContentTargetPrefix(to, suffix), nil
		}
	}
	return srcPath, nil
}

func buildURLPrefixContent(cfg config.AppConfig, in ContentInput) (string, error) {
	prefix := strings.TrimRight(strings.TrimSpace(cfg.Strm.URLPrefix), "/")
	if prefix == "" {
		return "", errors.New("未配置 STRM URL 前缀 (url_prefix)")
	}
	srcPath := strings.TrimSpace(in.CloudFilePath)
	if srcPath == "" {
		srcPath = strings.TrimSpace(in.FileID)
	}
	if srcPath == "" {
		return "", errors.New("缺少云端文件路径")
	}

	rel := normalizeCloudPath(srcPath)
	if strip := strings.TrimSpace(cfg.Strm.URLStripPrefix); strip != "" {
		if suffix, matched := matchCloudPrefix(rel, strip); matched {
			rel = suffix
		}
	}
	rel = strings.TrimLeft(rel, "/")
	encodedRel := EncodeURLPath(rel, cfg.Strm.URLEncode)
	if encodedRel == "" {
		return prefix, nil
	}
	return prefix + "/" + encodedRel, nil
}

func joinContentTargetPrefix(targetPrefix, suffix string) string {
	trimmedPrefix := strings.TrimSpace(targetPrefix)
	if suffix == "" {
		return trimmedPrefix
	}
	useBackslash := strings.Contains(trimmedPrefix, `\`) && !strings.Contains(trimmedPrefix, "://")
	if useBackslash {
		base := strings.TrimRight(trimmedPrefix, `\/`)
		rel := strings.ReplaceAll(strings.TrimLeft(suffix, `\/`), "/", `\`)
		if base == "" {
			return `\` + rel
		}
		return base + `\` + rel
	}
	base := strings.TrimRight(trimmedPrefix, "/")
	rel := strings.TrimLeft(strings.ReplaceAll(suffix, `\`, "/"), "/")
	if base == "" {
		return "/" + rel
	}
	return base + "/" + rel
}
