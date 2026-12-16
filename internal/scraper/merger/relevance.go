package merger

import (
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"

	"github.com/Agonie0v0/kurakeep/internal/metadata"
)

const (
	MinFreeTextRelevance    = 0.25
	StrongFreeTextRelevance = 0.75
)

func normFreeText(s string) string {
	s = norm.NFKC.String(s)
	var b strings.Builder
	b.Grow(len(s))
	lastSpace := true
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
			lastSpace = false
		} else if !lastSpace {
			b.WriteByte(' ')
			lastSpace = true
		}
	}
	return strings.TrimSpace(b.String())
}

func uniqueTokens(normStr string) []string {
	if normStr == "" {
		return nil
	}
	fields := strings.Fields(normStr)
	out := make([]string, 0, len(fields))
	seen := make(map[string]struct{}, len(fields))
	for _, f := range fields {
		if _, ok := seen[f]; !ok {
			seen[f] = struct{}{}
			out = append(out, f)
		}
	}
	return out
}

func tokenOverlapStats(queryToks, candToks []string) (cov, jaccard float64, overlap int) {
	if len(queryToks) == 0 || len(candToks) == 0 {
		return 0, 0, 0
	}
	set := make(map[string]struct{}, len(candToks))
	for _, t := range candToks {
		set[t] = struct{}{}
	}
	for _, t := range queryToks {
		if _, ok := set[t]; ok {
			overlap++
		}
	}
	if overlap == 0 {
		return 0, 0, 0
	}
	cov = float64(overlap) / float64(len(queryToks))
	union := len(queryToks) + len(candToks) - overlap
	if union > 0 {
		jaccard = float64(overlap) / float64(union)
	}
	return cov, jaccard, overlap
}

func containsTokenPhrase(haystack, needle string) bool {
	if haystack == "" || needle == "" {
		return false
	}
	if haystack == needle {
		return true
	}
	return strings.Contains(" "+haystack+" ", " "+needle+" ")
}

type numericID struct {
	label string
	num   string
}

var (
	cjkPartRe    = regexp.MustCompile(`第\s*0*(\d+)\s*[部集话話卷巻回期篇]`)
	dateTripleRe = regexp.MustCompile(`(?:^|[^\p{L}\p{N}])(?:19|20)?(\d{2})[-./\s]+(\d{1,2})[-./\s]+(\d{1,2})(?:$|[^\p{L}\p{N}])`)
)

func canonPartLabel(s string) string {
	switch s {
	case "part", "pt":
		return "part"
	case "vol", "volume":
		return "vol"
	case "ep", "episode":
		return "ep"
	case "scene":
		return "scene"
	case "disc", "disk":
		return "disc"
	case "season":
		return "season"
	default:
		return ""
	}
}

func trimLeadingZeros(s string) string {
	out := strings.TrimLeft(s, "0")
	if out == "" {
		return "0"
	}
	return out
}

func isASCIIDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func extractNumericIDs(raw string) []numericID {
	s := norm.NFKC.String(strings.ToLower(raw))
	var toks []string
	var cur strings.Builder
	flush := func() {
		if cur.Len() > 0 {
			toks = append(toks, cur.String())
			cur.Reset()
		}
	}
	for _, r := range s {
		switch {
		case r == '#':
			flush()
			toks = append(toks, "#")
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			cur.WriteRune(r)
		default:
			flush()
		}
	}
	flush()

	var ids []numericID
	for i := 0; i < len(toks); i++ {
		tok := toks[i]
		if tok == "#" {
			if i+1 < len(toks) && isASCIIDigits(toks[i+1]) {
				lbl := "#"
				if i > 0 {
					if mapped := canonPartLabel(toks[i-1]); mapped != "" {
						lbl = mapped
					}
				}
				ids = append(ids, numericID{label: lbl, num: trimLeadingZeros(toks[i+1])})
				i++
			}
			continue
		}
		if isASCIIDigits(tok) {
			lbl := ""
			if i > 0 {
				lbl = canonPartLabel(toks[i-1])
			}
			ids = append(ids, numericID{label: lbl, num: trimLeadingZeros(tok)})
			continue
		}
		splitIdx := -1
		for k := 0; k < len(tok); k++ {
			if tok[k] >= '0' && tok[k] <= '9' {
				splitIdx = k
				break
			}
			if tok[k] < 'a' || tok[k] > 'z' {
				splitIdx = -1
				break
			}
		}
		if splitIdx > 0 && isASCIIDigits(tok[splitIdx:]) {
			if lbl := canonPartLabel(tok[:splitIdx]); lbl != "" {
				ids = append(ids, numericID{label: lbl, num: trimLeadingZeros(tok[splitIdx:])})
			}
		}
	}
	for _, m := range cjkPartRe.FindAllStringSubmatch(s, -1) {
		ids = append(ids, numericID{label: "part", num: trimLeadingZeros(m[1])})
	}
	return ids
}

func numericSetsEqual(a, b map[string]struct{}) bool {
	if len(a) != len(b) {
		return false
	}
	for k := range a {
		if _, ok := b[k]; !ok {
			return false
		}
	}
	return true
}

func numericIdentifiersConflict(queryText string, cand metadata.SearchCandidate) bool {
	qIDs := extractNumericIDs(queryText)
	tIDs := extractNumericIDs(cand.Title)
	if len(qIDs) == 0 || len(tIDs) == 0 {
		return false
	}
	qLabeled := map[string]struct{}{}
	tLabeled := map[string]struct{}{}
	qAll := map[string]struct{}{}
	tAll := map[string]struct{}{}
	for _, id := range qIDs {
		qAll[id.num] = struct{}{}
		if id.label != "" {
			qLabeled[id.label+":"+id.num] = struct{}{}
		}
	}
	hasFourDigitTitle := false
	for _, id := range tIDs {
		tAll[id.num] = struct{}{}
		if len(id.num) == 4 {
			hasFourDigitTitle = true
		}
		if id.label != "" {
			tLabeled[id.label+":"+id.num] = struct{}{}
		}
	}
	if len(qLabeled) > 0 && len(tLabeled) > 0 {
		if !numericSetsEqual(qLabeled, tLabeled) {
			return true
		}
		for n := range tAll {
			if _, ok := qAll[n]; !ok {
				return true
			}
		}
		return false
	}
	if !hasFourDigitTitle {
		qn := normFreeText(queryText)
		if m := dateTripleRe.FindStringSubmatch(qn); m != nil {
			mo, _ := strconv.Atoi(m[2])
			da, _ := strconv.Atoi(m[3])
			if mo >= 1 && mo <= 12 && da >= 1 && da <= 31 {
				dateParts := map[string]struct{}{
					trimLeadingZeros(m[1]): {},
					trimLeadingZeros(m[2]): {},
					trimLeadingZeros(m[3]): {},
				}
				if len(m[1]) == 4 {
					dateParts[trimLeadingZeros(m[1][2:])] = struct{}{}
				}
				filtered := map[string]struct{}{}
				for _, id := range qIDs {
					if id.label != "" {
						filtered[id.num] = struct{}{}
						continue
					}
					if _, isDate := dateParts[id.num]; !isDate {
						filtered[id.num] = struct{}{}
					}
				}
				if len(filtered) > 0 {
					qAll = filtered
				}
			}
		}
	}
	return !numericSetsEqual(qAll, tAll)
}

func hasExplicitPartMarker(raw string) bool {
	for _, id := range extractNumericIDs(raw) {
		if id.label != "" {
			return true
		}
	}
	return false
}

// FreeTextRelevance computes normalized [0, 1] relevance between free-text query and candidate.
func FreeTextRelevance(queryText string, cand metadata.SearchCandidate) float64 {
	if strings.TrimSpace(queryText) == "" {
		return 1.0
	}
	nq := normFreeText(queryText)
	if nq == "" {
		return 1.0
	}
	nt := normFreeText(cand.Title)
	nn := normFreeText(cand.Number)
	if nt == "" && nn == "" {
		return 0
	}
	numConflict := numericIdentifiersConflict(queryText, cand)
	if nt == nq && !numConflict {
		return 1.0
	}
	if !numConflict && nn != "" && metadata.NormalizeAlnum(queryText) == metadata.NormalizeAlnum(cand.Number) {
		return 0.95
	}

	qToks := uniqueTokens(nq)
	tToks := uniqueTokens(nt)
	tCov, tJac, _ := tokenOverlapStats(qToks, tToks)
	compactQ := strings.ReplaceAll(nq, " ", "")
	compactT := strings.ReplaceAll(nt, " ", "")
	titleSim := Similarity(compactQ, compactT)

	score := 0.0
	switch {
	case nt != "" && containsTokenPhrase(nt, nq):
		ratio := float64(len([]rune(nq))) / float64(max(1, len([]rune(nt))))
		score = 0.70 + 0.25*ratio
	case nt != "" && len([]rune(nt)) >= 3 && containsTokenPhrase(nq, nt):
		score = 0.45 + 0.40*tCov
	default:
		score = 0.55*tCov + 0.30*tJac
		if len(qToks) <= 1 && len(tToks) <= 1 && titleSim > score {
			score = titleSim
		}
	}

	combined := normFreeText(cand.Title + " " + cand.Number + " " + strings.Join(cand.Actors, " "))
	cToks := uniqueTokens(combined)
	cCov, cJac, cOverlap := tokenOverlapStats(qToks, cToks)
	if cOverlap == 0 && titleSim < 0.35 {
		return 0
	}
	if combScore := 0.50*cCov + 0.25*cJac; combScore > score {
		if combScore > 0.78 {
			combScore = 0.78
		}
		score = combScore
	}
	if numConflict {
		if score > 0.45 {
			score = 0.45
		} else if score >= MinFreeTextRelevance {
			score = max(MinFreeTextRelevance, score*0.75)
		}
	} else if hasExplicitPartMarker(queryText) && len(extractNumericIDs(cand.Title)) == 0 &&
		(nn == "" || metadata.NormalizeAlnum(queryText) != metadata.NormalizeAlnum(cand.Number)) {
		if score > 0.65 {
			score = 0.65
		}
	}
	if score > 1.0 {
		score = 1.0
	}
	return score
}

func IsDecisiveFreeTextWinner(topRel, otherRel float64) bool {
	if topRel >= 0.98 && otherRel < 0.95 {
		return true
	}
	return topRel >= StrongFreeTextRelevance && (topRel-otherRel) >= 0.20
}
