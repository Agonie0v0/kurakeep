package metadata

import (
	"slices"
	"strings"
	"unicode"
)

// NormalizeAlnum upper-cases s and strips everything that is not a letter or digit.
func NormalizeAlnum(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(unicode.ToUpper(r))
		}
	}
	return b.String()
}

// CanonicalAlnum is NormalizeAlnum plus:
//   - FC2PPV -> FC2
//   - numeric amateur studio prefix removal (200GANA1234 -> GANA1234)
//   - leading zero stripping between an alpha prefix and its digits (ABC012 -> ABC12)
func CanonicalAlnum(s string) string {
	norm := NormalizeAlnum(s)
	if strings.HasPrefix(norm, "FC2PPV") {
		return "FC2" + strings.TrimPrefix(norm, "FC2PPV")
	}
	if m := amateurAlnumRe.FindStringSubmatch(norm); m != nil {
		norm = m[1]
	}
	i := 0
	for i < len(norm) && norm[i] >= 'A' && norm[i] <= 'Z' {
		i++
	}
	if i > 0 && i < len(norm) {
		digits := strings.TrimLeft(norm[i:], "0")
		if digits == "" {
			digits = "0"
		}
		return norm[:i] + digits
	}
	return norm
}

// SameNumber requires an exact or canonical match (tier >= 2).
func SameNumber(candidateNumber, targetNumber string) bool {
	return NumberMatchTier(candidateNumber, targetNumber) >= 2
}

// NumberMatchTier scores how well candidateNumber matches targetNumber:
// 3 exact (case-insensitive), 2 canonical equal, 1 substring only (never auto-accept), 0 no match.
func NumberMatchTier(candidateNumber, targetNumber string) int {
	cTrim := strings.TrimSpace(candidateNumber)
	tTrim := strings.TrimSpace(targetNumber)
	if cTrim == "" || tTrim == "" {
		return 0
	}
	if strings.EqualFold(cTrim, tTrim) {
		return 3
	}
	cNorm := NormalizeAlnum(cTrim)
	tNorm := NormalizeAlnum(tTrim)
	if cNorm == "" || tNorm == "" {
		return 0
	}
	if cNorm == tNorm || CanonicalAlnum(cTrim) == CanonicalAlnum(tTrim) {
		return 2
	}
	if strings.Contains(cNorm, tNorm) || strings.Contains(tNorm, cNorm) {
		return 1
	}
	return 0
}

// BestTier returns the best NumberMatchTier of target against the number and every alias.
func BestTier(candidateNumber string, target NumberIdentity) int {
	best := NumberMatchTier(candidateNumber, target.Original)
	for _, a := range target.QueryAliases {
		if t := NumberMatchTier(candidateNumber, a); t > best {
			best = t
		}
	}
	if t := NumberMatchTier(candidateNumber, target.Canonical); t > best {
		best = t
	}
	return best
}

// numberKind enumerates number families recognised by splitNumber.
type numberKind int

const (
	kindUnknown numberKind = iota
	kindStandard
	kindAmateur
	kindFC2
	kindHeyzo
	kindDateCode
	kindTokyoHot
)

type numberParts struct {
	kind    numberKind
	studio  string // numeric prefix for amateur numbers (e.g. 200)
	letters string // alpha prefix
	digits  string // digits as written
	suffix  string // trailing letter on standard numbers
}

func splitNumber(raw string) numberParts {
	s := strings.ToUpper(strings.TrimSpace(raw))
	if s == "" {
		return numberParts{}
	}
	if m := fc2NumRe.FindStringSubmatch(s); m != nil {
		return numberParts{kind: kindFC2, letters: "FC2", digits: m[1]}
	}
	if m := heyzoNumRe.FindStringSubmatch(s); m != nil {
		return numberParts{kind: kindHeyzo, letters: "HEYZO", digits: m[1]}
	}
	if m := dateCodeNumRe.FindStringSubmatch(s); m != nil {
		return numberParts{kind: kindDateCode, digits: m[1] + "-" + m[2], letters: m[1], suffix: m[2]}
	}
	if m := tokyoHotNumRe.FindStringSubmatch(s); m != nil {
		return numberParts{kind: kindTokyoHot, letters: m[1], digits: m[2]}
	}
	if m := amateurNumRe.FindStringSubmatch(s); m != nil {
		return numberParts{kind: kindAmateur, studio: m[1], letters: m[2], digits: m[3]}
	}
	if m := standardNumRe.FindStringSubmatch(s); m != nil {
		return numberParts{kind: kindStandard, letters: m[1], digits: m[2], suffix: m[3]}
	}
	if m := hybridNumRe.FindStringSubmatch(s); m != nil {
		return numberParts{kind: kindStandard, letters: m[1], digits: m[2], suffix: m[3]}
	}
	return numberParts{}
}

func padDigits(digits string, width int) string {
	d := strings.TrimLeft(digits, "0")
	if d == "" {
		d = "0"
	}
	for len(d) < width {
		d = "0" + d
	}
	return d
}

// CanonicalNumber renders the canonical display form of a number:
// ABC-12 -> ABC-012, ssis001 -> SSIS-001, FC2 1234567 -> FC2-PPV-1234567, 200gana1234 -> 200GANA-1234.
// Unknown shapes are returned upper-cased and trimmed.
func CanonicalNumber(raw string) string {
	p := splitNumber(raw)
	switch p.kind {
	case kindFC2:
		return "FC2-PPV-" + p.digits
	case kindHeyzo:
		return "HEYZO-" + padDigits(p.digits, 4)
	case kindDateCode:
		return p.letters + "-" + p.suffix
	case kindTokyoHot:
		return strings.ToLower(p.letters) + p.digits
	case kindAmateur:
		return p.studio + p.letters + "-" + p.digits
	case kindStandard:
		return p.letters + "-" + padDigits(p.digits, 3) + p.suffix
	}
	return strings.ToUpper(strings.TrimSpace(raw))
}

// ExtractQueryAliases returns the original number followed by every alternative
// spelling worth querying providers with, de-duplicated (case-insensitive) in priority order.
//
//	200GANA-1234     -> 200GANA-1234, GANA-1234, GANA1234
//	ABC-12           -> ABC-12, ABC-012
//	FC2-PPV-1234567  -> FC2-PPV-1234567, FC2-1234567, 1234567
func ExtractQueryAliases(number string) []string {
	raw := strings.TrimSpace(number)
	if raw == "" {
		return nil
	}
	var out []string
	add := func(vals ...string) {
		for _, v := range vals {
			v = strings.TrimSpace(v)
			if v == "" {
				continue
			}
			dup := false
			for _, e := range out {
				if strings.EqualFold(e, v) {
					dup = true
					break
				}
			}
			if !dup {
				out = append(out, v)
			}
		}
	}
	add(raw)
	p := splitNumber(raw)
	switch p.kind {
	case kindFC2:
		add("FC2-PPV-"+p.digits, "FC2-"+p.digits, "FC2PPV-"+p.digits, p.digits)
	case kindHeyzo:
		add("HEYZO-"+padDigits(p.digits, 4), "HEYZO-"+padDigits(p.digits, 3), p.digits)
	case kindDateCode:
		add(p.letters+"-"+p.suffix, p.letters+"_"+p.suffix)
	case kindTokyoHot:
		add(strings.ToLower(p.letters)+p.digits, strings.ToUpper(p.letters)+p.digits)
	case kindAmateur:
		add(p.studio+p.letters+"-"+p.digits, p.letters+"-"+p.digits, p.letters+p.digits, p.studio+p.letters+p.digits)
	case kindStandard:
		trimmed := strings.TrimLeft(p.digits, "0")
		if trimmed == "" {
			trimmed = "0"
		}
		add(p.letters + "-" + padDigits(p.digits, 3) + p.suffix)
		add(p.letters + "-" + p.digits + p.suffix)
		if len(trimmed) >= 2 {
			add(p.letters + "-" + trimmed + p.suffix)
		}
	}
	return out
}

// ProductID derives the DMM/FANZA style content id (ssis00001) of a standard number.
// For other families it returns the lower-cased alphanumeric form.
func ProductID(number string) string {
	p := splitNumber(number)
	switch p.kind {
	case kindStandard:
		return strings.ToLower(p.letters) + padDigits(p.digits, 5) + strings.ToLower(p.suffix)
	case kindAmateur:
		return strings.ToLower(p.studio + p.letters + padDigits(p.digits, 3))
	}
	return strings.ToLower(NormalizeAlnum(number))
}

// UniqueStrings returns a copy of vals with empties and duplicates (case-insensitive) removed, order preserved.
func UniqueStrings(vals []string) []string {
	out := make([]string, 0, len(vals))
	seen := make(map[string]struct{}, len(vals))
	for _, v := range vals {
		v = strings.TrimSpace(v)
		if v == "" {
			continue
		}
		k := strings.ToLower(v)
		if _, ok := seen[k]; ok {
			continue
		}
		seen[k] = struct{}{}
		out = append(out, v)
	}
	return slices.Clip(out)
}

// NumberKind classifies a number: "fc2", "heyzo", "datecode", "tokyohot", "amateur", "standard" or "" (free text).
func NumberKind(number string) string {
	switch splitNumber(number).kind {
	case kindFC2:
		return "fc2"
	case kindHeyzo:
		return "heyzo"
	case kindDateCode:
		return "datecode"
	case kindTokyoHot:
		return "tokyohot"
	case kindAmateur:
		return "amateur"
	case kindStandard:
		return "standard"
	}
	return ""
}

// IsStructuredNumber reports whether number looks like a catalogue number (as opposed to free text).
func IsStructuredNumber(number string) bool { return NumberKind(number) != "" }
