package learn

import (
	"regexp"
	"strings"
	"unicode"

	"github.com/Agonie0v0/kurakeep/internal/cleaner"
	"golang.org/x/text/unicode/norm"
)

const (
	TargetAdWords      = "ad_words"
	TargetBracketHints = "bracket_hints"
)

// Candidate represents a locally learned noise token suggestion derived from a user correction.
type Candidate struct {
	Token      string `json:"token"`
	TargetList string `json:"target_list"`
}

// AliasCandidate represents a canonical token/phrase replacement suggestion derived from a user correction.
type AliasCandidate struct {
	Pattern   string `json:"pattern"`
	Canonical string `json:"canonical"`
}

var (
	bracketSegRe = regexp.MustCompile(`[【\[「『（(｟{]([^】\]」』）)｠}]*)[】\]」』）)｠}]`)
	phraseSepRe  = regexp.MustCompile(`[\s._\-—–·•|/\\:：;；,，、~～!！?？【】\[\]「」『』（）()｟｠{}]+`)
	spaceRunRe   = regexp.MustCompile(`\s+`)
	yearMonthRe  = regexp.MustCompile(`^(?:19|20)\d{2}\s*年\s*(?:1[0-2]|0?[1-9])\s*月?$`)
	shortDateRe  = regexp.MustCompile(`^(?:1[0-2]|0?[1-9])\s*月\s*(?:3[01]|[12]\d|0?[1-9])\s*[日号]?$`)
)

// ExtractCandidates extracts deduplicated local learning candidates from a manual title correction:
//  1. Complete bracketed segments from rawName absent from fixedTitle (2..24 runes, not pure digits/dates) -> "bracket_hints"
//  2. Whole leading/trailing phrases removed from autoTitle to form fixedTitle (2..16 runes, not pure digits/dates) -> "ad_words"
func ExtractCandidates(rawName, autoTitle, fixedTitle string) []Candidate {
	fixedNFKC := collapseSpaces(norm.NFKC.String(fixedTitle))
	fixedNorm := collapseSpaces(cleaner.ToSimplified(fixedNFKC))
	if fixedNorm == "" {
		return nil
	}
	fixedLower := strings.ToLower(fixedNorm)
	fixedRawLower := strings.ToLower(fixedNFKC)

	seen := make(map[string]struct{})
	var out []Candidate
	add := func(tok, target string) {
		tok = strings.TrimSpace(tok)
		if tok == "" {
			return
		}
		key := target + "\x00" + strings.ToLower(tok)
		if _, dup := seen[key]; dup {
			return
		}
		seen[key] = struct{}{}
		out = append(out, Candidate{
			Token:      tok,
			TargetList: target,
		})
	}

	// 1. Complete bracketed segments from rawName not present in fixedTitle -> bracket_hints
	if strings.TrimSpace(rawName) != "" {
		rawNFKC := norm.NFKC.String(rawName)
		for _, sub := range bracketSegRe.FindAllStringSubmatch(rawNFKC, -1) {
			if len(sub) < 2 {
				continue
			}
			inner := collapseSpaces(cleaner.ToSimplified(sub[1]))
			rc := len([]rune(inner))
			if rc < 2 || rc > 24 {
				continue
			}
			if isDigitsOrDate(inner) {
				continue
			}
			lowerInner := strings.ToLower(inner)
			if strings.Contains(fixedLower, lowerInner) || strings.Contains(fixedRawLower, lowerInner) {
				continue
			}
			add(inner, TargetBracketHints)
		}
	}

	// 2. Whole leading or trailing phrases removed from autoTitle to produce fixedTitle -> ad_words
	autoNorm := collapseSpaces(cleaner.ToSimplified(norm.NFKC.String(autoTitle)))
	if autoNorm != "" && !strings.EqualFold(autoNorm, fixedNorm) {
		prefix, suffix, ok := extractRemovedEdges(autoNorm, fixedNorm)
		if ok {
			emitAdPhrases := func(seg string) {
				for _, p := range splitPhrases(seg) {
					rc := len([]rune(p))
					if rc < 2 || rc > 16 {
						continue
					}
					if isDigitsOrDate(p) {
						continue
					}
					if strings.Contains(fixedLower, strings.ToLower(p)) {
						continue
					}
					add(p, TargetAdWords)
				}
			}
			emitAdPhrases(prefix)
			emitAdPhrases(suffix)
		}
	}

	return out
}

// ExtractAliasPair detects when autoTitle and fixedTitle differ by a single clean contiguous
// token/phrase replacement (not pure deletion or insertion, both sides 2..16 runes).
func ExtractAliasPair(autoTitle, fixedTitle string) *AliasCandidate {
	autoNorm := collapseSpaces(cleaner.ToSimplified(norm.NFKC.String(autoTitle)))
	fixedNorm := collapseSpaces(cleaner.ToSimplified(norm.NFKC.String(fixedTitle)))
	if autoNorm == "" || fixedNorm == "" || autoNorm == fixedNorm {
		return nil
	}

	autoTokens := strings.Fields(autoNorm)
	fixedTokens := strings.Fields(fixedNorm)

	// Multi-token path: compare at token granularity so "玩偶 森林" -> "玩偶姐姐 森林" yields 玩偶 -> 玩偶姐姐.
	if len(autoTokens) > 1 || len(fixedTokens) > 1 {
		lcp := 0
		for lcp < len(autoTokens) && lcp < len(fixedTokens) && strings.EqualFold(autoTokens[lcp], fixedTokens[lcp]) {
			lcp++
		}
		lcs := 0
		for lcp+lcs < len(autoTokens) && lcp+lcs < len(fixedTokens) &&
			strings.EqualFold(autoTokens[len(autoTokens)-1-lcs], fixedTokens[len(fixedTokens)-1-lcs]) {
			lcs++
		}
		// Require shared surrounding context so complete title rewrites do not generate noisy aliases.
		if lcp == 0 && lcs == 0 {
			return nil
		}
		autoMid := autoTokens[lcp : len(autoTokens)-lcs]
		fixedMid := fixedTokens[lcp : len(fixedTokens)-lcs]
		// Pure deletion or pure insertion is not an alias replacement.
		if len(autoMid) == 0 || len(fixedMid) == 0 {
			return nil
		}
		// Reject multiple non-contiguous edits (shared interior token inside the differing span).
		if hasSharedToken(autoMid, fixedMid) {
			return nil
		}
		pat := strings.Join(autoMid, " ")
		canon := strings.Join(fixedMid, " ")
		return validateAliasPair(pat, canon)
	}

	// Single-token (no spaces) path: compare at rune granularity.
	ar := []rune(autoNorm)
	fr := []rune(fixedNorm)
	lcp := 0
	for lcp < len(ar) && lcp < len(fr) && unicode.ToLower(ar[lcp]) == unicode.ToLower(fr[lcp]) {
		lcp++
	}
	lcs := 0
	for lcp+lcs < len(ar) && lcp+lcs < len(fr) &&
		unicode.ToLower(ar[len(ar)-1-lcs]) == unicode.ToLower(fr[len(fr)-1-lcs]) {
		lcs++
	}
	if lcp+lcs < 2 {
		return nil
	}
	patRunes := ar[lcp : len(ar)-lcs]
	canRunes := fr[lcp : len(fr)-lcs]
	if len(patRunes) == 0 || len(canRunes) == 0 {
		return nil
	}
	if hasSharedBigram(patRunes, canRunes) {
		return nil
	}
	return validateAliasPair(string(patRunes), string(canRunes))
}

func validateAliasPair(pat, canon string) *AliasCandidate {
	pat = strings.TrimSpace(pat)
	canon = strings.TrimSpace(canon)
	if pat == "" || canon == "" || pat == canon {
		return nil
	}
	pr := len([]rune(pat))
	cr := len([]rune(canon))
	if pr < 2 || pr > 16 || cr < 2 || cr > 16 {
		return nil
	}
	if isDigitsOrDate(pat) || isDigitsOrDate(canon) {
		return nil
	}
	return &AliasCandidate{
		Pattern:   pat,
		Canonical: canon,
	}
}

func extractRemovedEdges(autoNorm, fixedNorm string) (prefix string, suffix string, ok bool) {
	autoRunes := []rune(autoNorm)
	fixedRunes := []rune(fixedNorm)
	if len(fixedRunes) < 2 {
		return "", "", false
	}

	// Strategy A: Direct case-insensitive rune subsequence match.
	autoLower := lowerRunes(autoRunes)
	fixedLower := lowerRunes(fixedRunes)
	if idx := indexRuneSlice(autoLower, fixedLower); idx >= 0 {
		end := idx + len(fixedRunes)
		leftSep := idx == 0 || isSepRune(autoRunes[idx-1])
		rightSep := end == len(autoRunes) || isSepRune(autoRunes[end])

		// Protect ASCII word boundaries when unseparated.
		if !leftSep && isASCIIAlnumRune(autoRunes[idx-1]) && isASCIIAlnumRune(autoRunes[idx]) {
			leftSep = false
		} else if !rightSep && isASCIIAlnumRune(autoRunes[end-1]) && isASCIIAlnumRune(autoRunes[end]) {
			rightSep = false
		} else if (leftSep && rightSep) || len(fixedRunes) >= 4 || len(fixedRunes)*3 >= len(autoRunes) {
			return string(autoRunes[:idx]), string(autoRunes[end:]), true
		}
	}

	// Strategy B: Contiguous phrase-token subsequence match (handles separator/spacing normalization).
	autoPhrases := splitPhrases(autoNorm)
	fixedPhrases := splitPhrases(fixedNorm)
	if len(fixedPhrases) == 0 || len(autoPhrases) <= len(fixedPhrases) {
		// Also try matching compact no-space fixedNorm against a contiguous span of autoPhrases.
		if p, s, matched := matchCompactPhraseSpan(autoPhrases, fixedNorm); matched {
			return p, s, true
		}
		return "", "", false
	}

	for i := 0; i <= len(autoPhrases)-len(fixedPhrases); i++ {
		allMatch := true
		for j := 0; j < len(fixedPhrases); j++ {
			if !strings.EqualFold(autoPhrases[i+j], fixedPhrases[j]) {
				allMatch = false
				break
			}
		}
		if allMatch {
			return strings.Join(autoPhrases[:i], " "), strings.Join(autoPhrases[i+len(fixedPhrases):], " "), true
		}
	}

	if p, s, matched := matchCompactPhraseSpan(autoPhrases, fixedNorm); matched {
		return p, s, true
	}
	return "", "", false
}

func matchCompactPhraseSpan(autoPhrases []string, fixedNorm string) (string, string, bool) {
	target := compactLower(fixedNorm)
	if len([]rune(target)) < 2 || len(autoPhrases) < 2 {
		return "", "", false
	}
	for i := 0; i < len(autoPhrases); i++ {
		var b strings.Builder
		for j := i; j < len(autoPhrases); j++ {
			b.WriteString(compactLower(autoPhrases[j]))
			cur := b.String()
			if cur == target {
				if i == 0 && j == len(autoPhrases)-1 {
					return "", "", false
				}
				return strings.Join(autoPhrases[:i], " "), strings.Join(autoPhrases[j+1:], " "), true
			}
			if len(cur) >= len(target) {
				break
			}
		}
	}
	return "", "", false
}

func splitPhrases(s string) []string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	parts := phraseSepRe.Split(s, -1)
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if t := strings.TrimSpace(p); t != "" {
			out = append(out, t)
		}
	}
	return out
}

func collapseSpaces(s string) string {
	return strings.TrimSpace(spaceRunRe.ReplaceAllString(s, " "))
}

func compactLower(s string) string {
	var b strings.Builder
	for _, r := range s {
		if unicode.IsSpace(r) || isSepRune(r) {
			continue
		}
		b.WriteRune(unicode.ToLower(r))
	}
	return b.String()
}

func isDigitsOrDate(s string) bool {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return true
	}
	if yearMonthRe.MatchString(trimmed) || shortDateRe.MatchString(trimmed) {
		return true
	}
	if d, rest := cleaner.ExtractDate(trimmed); d != "" {
		rem := phraseSepRe.ReplaceAllString(rest, "")
		if rem == "" {
			return true
		}
	}
	for _, r := range trimmed {
		if unicode.IsDigit(r) || unicode.IsSpace(r) || isSepRune(r) || r == '年' || r == '月' || r == '日' || r == '号' {
			continue
		}
		return false
	}
	return true
}

func isSepRune(r rune) bool {
	switch r {
	case '.', '_', '-', '—', '–', '·', '•', '|', '/', '\\', ':', '：', ';', '；', ',', '，', '、', '~', '～', '!', '！', '?', '？',
		'【', '】', '[', ']', '「', '」', '『', '』', '（', '）', '(', ')', '｟', '｠', '{', '}':
		return true
	}
	return unicode.IsSpace(r)
}

func isASCIIAlnumRune(r rune) bool {
	return (r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')
}

func lowerRunes(in []rune) []rune {
	out := make([]rune, len(in))
	for i, r := range in {
		out[i] = unicode.ToLower(r)
	}
	return out
}

func indexRuneSlice(haystack, needle []rune) int {
	if len(needle) == 0 || len(needle) > len(haystack) {
		return -1
	}
	for i := 0; i <= len(haystack)-len(needle); i++ {
		matched := true
		for j := 0; j < len(needle); j++ {
			if haystack[i+j] != needle[j] {
				matched = false
				break
			}
		}
		if matched {
			return i
		}
	}
	return -1
}

func hasSharedToken(a, b []string) bool {
	set := make(map[string]struct{}, len(a))
	for _, t := range a {
		set[strings.ToLower(t)] = struct{}{}
	}
	for _, t := range b {
		if _, ok := set[strings.ToLower(t)]; ok {
			return true
		}
	}
	return false
}

func hasSharedBigram(a, b []rune) bool {
	if len(a) < 2 || len(b) < 2 {
		return false
	}
	la := lowerRunes(a)
	lb := lowerRunes(b)
	set := make(map[string]struct{}, len(la)-1)
	for i := 0; i+1 < len(la); i++ {
		set[string(la[i:i+2])] = struct{}{}
	}
	for i := 0; i+1 < len(lb); i++ {
		if _, ok := set[string(lb[i:i+2])]; ok {
			return true
		}
	}
	return false
}
