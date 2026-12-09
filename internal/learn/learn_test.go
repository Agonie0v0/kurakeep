package learn

import (
	"reflect"
	"testing"
)

func TestExtractCandidatesBracketHints(t *testing.T) {
	// Extracts unseen non-date/non-digit brackets from rawName and converts Traditional -> Simplified.
	got := ExtractCandidates(
		"【極品福利社】[2024-05-01] [01] 【原创】(每日更新推荐) 玩偶姐姐 森林第一集.mp4",
		"极品福利社 原创 每日更新推荐 玩偶姐姐 森林第一集",
		"原创 玩偶姐姐 森林第一集",
	)

	wantBrackets := []string{"极品福利社", "每日更新推荐"}
	var gotBrackets []string
	for _, c := range got {
		if c.TargetList == TargetBracketHints {
			gotBrackets = append(gotBrackets, c.Token)
		}
	}
	if !reflect.DeepEqual(gotBrackets, wantBrackets) {
		t.Fatalf("bracket_hints = %v, want %v (all=%+v)", gotBrackets, wantBrackets, got)
	}

	// Length limits (<2 or >24 runes) and dates/digits ignored.
	gotFilter := ExtractCandidates(
		"[A] [12345] [20240501] [3月11日] [2024年05月] [这是一个超过二十四个汉字长度限制的超级无敌长括号宣传语内容测试] [合法站点] 标题.mp4",
		"合法站点 标题",
		"标题",
	)
	var brackets2 []string
	for _, c := range gotFilter {
		if c.TargetList == TargetBracketHints {
			brackets2 = append(brackets2, c.Token)
		}
	}
	if !reflect.DeepEqual(brackets2, []string{"合法站点"}) {
		t.Fatalf("filtered bracket_hints = %v, want [合法站点]", brackets2)
	}
}

func TestExtractCandidatesAdWords(t *testing.T) {
	cases := []struct {
		name   string
		raw    string
		auto   string
		fixed  string
		wantAd []string
	}{
		{
			name:   "leading phrase removed",
			raw:    "福利社首发 玩偶姐姐 森林第一集.mp4",
			auto:   "福利社首发 玩偶姐姐 森林第一集",
			fixed:  "玩偶姐姐 森林第一集",
			wantAd: []string{"福利社首发"},
		},
		{
			name:   "trailing phrase removed",
			raw:    "玩偶姐姐 森林第一集 精品收藏资源.mp4",
			auto:   "玩偶姐姐 森林第一集 精品收藏资源",
			fixed:  "玩偶姐姐 森林第一集",
			wantAd: []string{"精品收藏资源"},
		},
		{
			name:   "both leading and trailing phrases with separators",
			raw:    "老司机推荐 - 糖心Vlog 小猫咪 | 限时免费.mp4",
			auto:   "老司机推荐 - 糖心Vlog 小猫咪 | 限时免费",
			fixed:  "糖心Vlog 小猫咪",
			wantAd: []string{"老司机推荐", "限时免费"},
		},
		{
			name:   "multiple leading tokens split cleanly",
			raw:    "每日更新 极品推荐 小猫咪的日常.mp4",
			auto:   "每日更新 极品推荐 小猫咪的日常",
			fixed:  "小猫咪的日常",
			wantAd: []string{"每日更新", "极品推荐"},
		},
		{
			name:   "pure numeric leading token ignored",
			raw:    "12345 小猫咪的日常.mp4",
			auto:   "12345 小猫咪的日常",
			fixed:  "小猫咪的日常",
			wantAd: nil,
		},
		{
			name:   "unrelated complete rewrite yields no ad words",
			raw:    "完全旧标题.mp4",
			auto:   "完全旧标题",
			fixed:  "全新不相关标题",
			wantAd: nil,
		},
		{
			name:   "empty fixed title yields nothing",
			raw:    "[某站] 旧标题.mp4",
			auto:   "某站 旧标题",
			fixed:  "",
			wantAd: nil,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cands := ExtractCandidates(tc.raw, tc.auto, tc.fixed)
			var gotAd []string
			for _, c := range cands {
				if c.TargetList == TargetAdWords {
					gotAd = append(gotAd, c.Token)
				}
			}
			if !reflect.DeepEqual(gotAd, tc.wantAd) {
				t.Errorf("ad_words = %v, want %v (all=%+v)", gotAd, tc.wantAd, cands)
			}
		})
	}
}

func TestExtractCandidatesDeduplicates(t *testing.T) {
	cands := ExtractCandidates(
		"[福利社] [福利社] 福利社 玩偶姐姐.mp4",
		"福利社 福利社 玩偶姐姐",
		"玩偶姐姐",
	)
	counts := map[Candidate]int{}
	for _, c := range cands {
		counts[c]++
		if counts[c] > 1 {
			t.Fatalf("duplicate candidate emitted: %+v (all=%+v)", c, cands)
		}
	}
	if counts[Candidate{Token: "福利社", TargetList: TargetBracketHints}] != 1 {
		t.Errorf("expected 1 bracket_hints candidate for 福利社, got %+v", cands)
	}
	if counts[Candidate{Token: "福利社", TargetList: TargetAdWords}] != 1 {
		t.Errorf("expected 1 ad_words candidate for 福利社, got %+v", cands)
	}
}

func TestExtractAliasPair(t *testing.T) {
	cases := []struct {
		name  string
		auto  string
		fixed string
		want  *AliasCandidate
	}{
		{
			name:  "multi-token studio alias",
			auto:  "TXVlog 小猫咪的日常",
			fixed: "糖心Vlog 小猫咪的日常",
			want:  &AliasCandidate{Pattern: "TXVlog", Canonical: "糖心Vlog"},
		},
		{
			name:  "multi-token creator short-to-full expansion",
			auto:  "玩偶 森林第一集",
			fixed: "玩偶姐姐 森林第一集",
			want:  &AliasCandidate{Pattern: "玩偶", Canonical: "玩偶姐姐"},
		},
		{
			name:  "single-token CJK prefix swap",
			auto:  "糖心小猫咪的日常",
			fixed: "果冻小猫咪的日常",
			want:  &AliasCandidate{Pattern: "糖心", Canonical: "果冻"},
		},
		{
			name:  "pure deletion returns nil",
			auto:  "某站广告 小猫咪的日常",
			fixed: "小猫咪的日常",
			want:  nil,
		},
		{
			name:  "pure insertion returns nil",
			auto:  "小猫咪的日常",
			fixed: "糖心Vlog 小猫咪的日常",
			want:  nil,
		},
		{
			name:  "multiple non-contiguous changes return nil",
			auto:  "旧前缀 小猫咪 旧后缀",
			fixed: "新前缀 小猫咪 新后缀",
			want:  nil,
		},
		{
			name:  "completely unrelated rewrite returns nil",
			auto:  "旧标题 内容一",
			fixed: "新标题 内容二",
			want:  nil,
		},
		{
			name:  "pure numeric replacement returns nil",
			auto:  "小猫咪 2024",
			fixed: "小猫咪 2025",
			want:  nil,
		},
		{
			name:  "too short replacement returns nil",
			auto:  "A 小猫咪的日常",
			fixed: "B 小猫咪的日常",
			want:  nil,
		},
		{
			name:  "identical titles return nil",
			auto:  "玩偶姐姐 森林第一集",
			fixed: "玩偶姐姐 森林第一集",
			want:  nil,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ExtractAliasPair(tc.auto, tc.fixed)
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("ExtractAliasPair(%q, %q) = %+v, want %+v", tc.auto, tc.fixed, got, tc.want)
			}
		})
	}
}
