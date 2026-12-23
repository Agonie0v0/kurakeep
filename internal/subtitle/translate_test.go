package subtitle

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	"golang.org/x/text/encoding/simplifiedchinese"
)

type funcTranslator func(ctx context.Context, text string) (string, error)

func (f funcTranslator) Translate(ctx context.Context, text string) (string, error) {
	return f(ctx, text)
}

func makeTagAwareTranslator(dict map[string]string, calls *atomic.Int32) TextTranslator {
	return funcTranslator(func(ctx context.Context, text string) (string, error) {
		if calls != nil {
			calls.Add(1)
		}
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if !strings.HasPrefix(strings.TrimSpace(text), "[#1]") {
			if v, ok := dict[text]; ok {
				return v, nil
			}
			return "译:" + text, nil
		}
		locs := reBatchTag.FindAllStringSubmatchIndex(text, -1)
		var out strings.Builder
		for i, loc := range locs {
			num := text[loc[2]:loc[3]]
			start := loc[1]
			end := len(text)
			if i+1 < len(locs) {
				end = locs[i+1][0]
			}
			val := strings.TrimSpace(strings.TrimSuffix(text[start:end], "\n"))
			tr, ok := dict[val]
			if !ok {
				tr = "译:" + val
			}
			if i > 0 {
				out.WriteByte('\n')
			}
			fmt.Fprintf(&out, "[#%s] %s", num, tr)
		}
		return out.String(), nil
	})
}

func TestTranslateSubtitleSRT(t *testing.T) {
	srtJa := "1\r\n00:00:01,000 --> 00:00:03,000\r\nこんにちは\r\nお元気ですか\r\n\r\n2\r\n00:00:04,500 --> 00:00:06,200\r\nありがとう\r\n"
	dict := map[string]string{
		"こんにちは\nお元気ですか": "你好\n你还好吗",
		"ありがとう":        "谢谢",
	}
	var calls atomic.Int32
	tr := makeTagAwareTranslator(dict, &calls)

	// 1. 简体单语
	out, lang, err := TranslateSubtitle(context.Background(), []byte(srtJa), tr, TranslateOptions{Mode: TranslateModeZhHans})
	if err != nil {
		t.Fatalf("SRT zh-Hans: %v", err)
	}
	if lang != "zh-Hans" {
		t.Errorf("lang=%q want zh-Hans", lang)
	}
	want := "1\n00:00:01,000 --> 00:00:03,000\n你好\n你还好吗\n\n2\n00:00:04,500 --> 00:00:06,200\n谢谢\n"
	if string(out) != want {
		t.Errorf("SRT zh-Hans mismatch:\ngot:\n%q\nwant:\n%q", string(out), want)
	}
	if calls.Load() != 1 {
		t.Errorf("expected 1 batched call, got %d", calls.Load())
	}

	// 2. 双语（译文在上，原文在下，返回 zh-Hans+ja）
	biOut, biLang, err := TranslateSubtitle(context.Background(), []byte(srtJa), tr, TranslateOptions{Mode: TranslateModeBilingual})
	if err != nil {
		t.Fatalf("SRT bilingual: %v", err)
	}
	if biLang != "zh-Hans+ja" {
		t.Errorf("bilingual lang=%q want zh-Hans+ja", biLang)
	}
	wantBi := "1\n00:00:01,000 --> 00:00:03,000\n你好\n你还好吗\nこんにちは\nお元気ですか\n\n2\n00:00:04,500 --> 00:00:06,200\n谢谢\nありがとう\n"
	if string(biOut) != wantBi {
		t.Errorf("SRT bilingual mismatch:\ngot:\n%q\nwant:\n%q", string(biOut), wantBi)
	}

	// 3. 繁体 + GBK 编码输入自动输出 UTF-8
	gbkBytes, err := simplifiedchinese.GBK.NewEncoder().Bytes([]byte("1\n00:00:01,000 --> 00:00:02,000\n你好世界\n"))
	if err != nil {
		t.Fatal(err)
	}
	hantOut, hantLang, err := TranslateSubtitle(context.Background(), gbkBytes, tr, TranslateOptions{Mode: TranslateModeZhHant})
	if err != nil || hantLang != "zh-Hant" || !strings.Contains(string(hantOut), "00:00:01,000 --> 00:00:02,000") {
		t.Errorf("SRT zh-Hant gbk: err=%v lang=%q out=%q", err, hantLang, string(hantOut))
	}
}

func TestTranslateSubtitleVTT(t *testing.T) {
	vtt := "WEBVTT\n\nSTYLE\n::cue { color: white; }\n\nNOTE this comment must stay intact\n\ncue-1\n00:01.000 --> 00:03.500 align:middle line:90%\nHello world\n\n00:04.000 --> 00:06.000\nGood morning\n"
	tr := makeTagAwareTranslator(map[string]string{
		"Hello world":  "你好世界",
		"Good morning": "早上好",
	}, nil)

	out, lang, err := TranslateSubtitle(context.Background(), []byte(vtt), tr, TranslateOptions{Mode: TranslateModeBilingual})
	if err != nil {
		t.Fatalf("VTT translate: %v", err)
	}
	if lang != "zh-Hans+en" {
		t.Errorf("vtt bilingual lang=%q want zh-Hans+en", lang)
	}
	s := string(out)
	for _, must := range []string{
		"WEBVTT",
		"STYLE\n::cue { color: white; }",
		"NOTE this comment must stay intact",
		"cue-1\n00:01.000 --> 00:03.500 align:middle line:90%\n你好世界\nHello world",
		"00:04.000 --> 00:06.000\n早上好\nGood morning",
	} {
		if !strings.Contains(s, must) {
			t.Errorf("VTT output missing %q:\n%s", must, s)
		}
	}
}

func TestTranslateSubtitleASS(t *testing.T) {
	ass := strings.Join([]string{
		"[Script Info]",
		"Title: Test",
		"",
		"[Events]",
		"Format: Layer, Start, End, Style, Name, MarginL, MarginR, MarginV, Effect, Text",
		"Comment: 0,0:00:00.00,0:00:01.00,Default,,0,0,0,,do not translate",
		`Dialogue: 0,0:00:01.00,0:00:03.00,Default,,0,0,0,,{\an8\fad(100,100)}こんにちは\N世界`,
		`Dialogue: 0,0:00:03.50,0:00:05.00,Default,,0,0,0,,{\i1}ありがとう{\i0}`,
		`Dialogue: 0,0:00:05.00,0:00:06.00,Default,,0,0,0,,{\p1}m 0 0 l 100 0 100 100{\p0}`,
		"",
	}, "\n")

	tr := makeTagAwareTranslator(map[string]string{
		"こんにちは\n世界": "你好\n世界",
		"ありがとう":    "谢谢",
	}, nil)

	// 双语模式：保留前 9 个逗号字段、保留 {...} 标签、用 \N 合并译文和原文、跳过绘图行和 Comment
	out, lang, err := TranslateSubtitle(context.Background(), []byte(ass), tr, TranslateOptions{Mode: TranslateModeBilingual})
	if err != nil {
		t.Fatalf("ASS bilingual: %v", err)
	}
	if lang != "zh-Hans+ja" {
		t.Errorf("ASS lang=%q want zh-Hans+ja", lang)
	}
	s := string(out)
	for _, must := range []string{
		"Comment: 0,0:00:00.00,0:00:01.00,Default,,0,0,0,,do not translate",
		`Dialogue: 0,0:00:01.00,0:00:03.00,Default,,0,0,0,,{\an8\fad(100,100)}你好\N世界\Nこんにちは\N世界`,
		`Dialogue: 0,0:00:03.50,0:00:05.00,Default,,0,0,0,,{\i1}谢谢\Nありがとう{\i0}`,
		`Dialogue: 0,0:00:05.00,0:00:06.00,Default,,0,0,0,,{\p1}m 0 0 l 100 0 100 100{\p0}`,
	} {
		if !strings.Contains(s, must) {
			t.Errorf("ASS output missing %q:\n%s", must, s)
		}
	}

	// 兼容自定义列数的 ASS（如 5 列 Format）
	shortOut, shortLang, err := TranslateSubtitle(context.Background(), []byte(sampleASS), tr, TranslateOptions{Mode: TranslateModeZhHans})
	if err != nil || shortLang != "zh-Hans" || !strings.Contains(string(shortOut), "Dialogue: 0,0:00:01.00,0:00:02.00,Default,译:你好") {
		t.Errorf("short Format ASS failed: err=%v lang=%q out=%q", err, shortLang, string(shortOut))
	}
}

func TestTranslateSubtitleBatchFallbackAndLimits(t *testing.T) {
	var srt strings.Builder
	for i := 1; i <= 5; i++ {
		fmt.Fprintf(&srt, "%d\n00:00:%02d,000 --> 00:00:%02d,500\nLine %d\n\n", i, i, i, i)
	}

	// 模拟一个“批量时会破坏编号，但单条能正常翻译”的劣质翻译器
	var calls atomic.Int32
	brokenBatchTr := funcTranslator(func(ctx context.Context, text string) (string, error) {
		calls.Add(1)
		if strings.Contains(text, "[#2]") {
			// 破坏编号结构（合并成一行无编号）
			return "merged broken output without tags", nil
		}
		return "中文-" + strings.TrimSpace(text), nil
	})

	out, lang, err := TranslateSubtitle(context.Background(), []byte(srt.String()), brokenBatchTr, TranslateOptions{
		Mode:      TranslateModeZhHans,
		BatchSize: 5,
	})
	if err != nil {
		t.Fatalf("fallback translate failed: %v", err)
	}
	if lang != "zh-Hans" {
		t.Errorf("lang=%q", lang)
	}
	s := string(out)
	for i := 1; i <= 5; i++ {
		wantBlock := fmt.Sprintf("%d\n00:00:%02d,000 --> 00:00:%02d,500\n中文-Line %d\n", i, i, i, i)
		if !strings.Contains(s, wantBlock) {
			t.Errorf("missing cue %d after fallback:\n%s", i, s)
		}
	}
	if calls.Load() <= 5 {
		t.Errorf("expected recursive fallback calls > 5, got %d", calls.Load())
	}

	// MaxCues 超限报错
	if _, _, err := TranslateSubtitle(context.Background(), []byte(srt.String()), brokenBatchTr, TranslateOptions{MaxCues: 3}); err == nil || !strings.Contains(err.Error(), "exceeds limit") {
		t.Errorf("want cue limit error, got %v", err)
	}

	// nil translator / unsupported mode / invalid format
	if _, _, err := TranslateSubtitle(context.Background(), []byte(sampleSRT), nil, TranslateOptions{}); err == nil {
		t.Error("want error for nil translator")
	}
	if _, _, err := TranslateSubtitle(context.Background(), []byte(sampleSRT), brokenBatchTr, TranslateOptions{Mode: "fr"}); err == nil {
		t.Error("want error for unsupported mode")
	}
	if _, _, err := TranslateSubtitle(context.Background(), []byte("not a subtitle"), brokenBatchTr, TranslateOptions{}); !errors.Is(err, ErrInvalidFormat) {
		t.Errorf("want ErrInvalidFormat, got %v", err)
	}

	// Context 取消
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := TranslateSubtitle(ctx, []byte(sampleSRT), brokenBatchTr, TranslateOptions{}); !errors.Is(err, context.Canceled) {
		t.Errorf("want context.Canceled, got %v", err)
	}
}
