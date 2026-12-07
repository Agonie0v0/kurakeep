import { useCallback, useEffect, useMemo, useState } from 'react';
import {
  Plus,
  RotateCcw,
  Save,
  SlidersHorizontal,
  Sparkles,
  X,
} from 'lucide-react';
import { useToast } from '../components/Toast';
import {
  Badge,
  Button,
  Card,
  Skeleton,
  ToggleSwitch,
} from '../components/ui';
import { api } from '../lib/api';
import type { JavConfig, WordsConfig } from '../types/api';

const TEMPLATE_TOKENS = [
  { token: '{actor}', label: '主演员' },
  { token: '{actors}', label: '全部演员' },
  { token: '{number}', label: '番号' },
  { token: '{title}', label: '标题' },
  { token: '{year}', label: '年份' },
  { token: '{date}', label: '发行日' },
  { token: '{studio}', label: '片商' },
  { token: '{maker}', label: '制作商' },
  { token: '{series}', label: '系列' },
  { token: '{suffix}', label: '后缀(-C/-U/-UC)' },
  { token: '{part}', label: '分片(-CD1)' },
];

const PRESET_TEMPLATES = [
  {
    name: 'Emby 标准演员分层',
    dir: '{actor}/{number} {title}',
    file: '{number}{suffix}{part}',
  },
  {
    name: '年份 + 片商归档',
    dir: '{year}/{studio}/{number} {title}',
    file: '{number}{suffix}{part}',
  },
  {
    name: '独立番号文件夹',
    dir: '{number}/{number} {title}',
    file: '{number}{suffix}{part}',
  },
];

function renderTemplatePreview(
  tpl: string,
  jav: JavConfig,
  sampleActors: string[],
): string {
  const actorText =
    sampleActors.length === 0
      ? jav.unknown_actor_label || '未知女优'
      : sampleActors.length > (jav.max_actors || 3)
        ? jav.multi_actor_label || '多人'
        : sampleActors[0] ?? '未知女优';

  const actorsAll =
    sampleActors.length === 0
      ? jav.unknown_actor_label || '未知女优'
      : sampleActors.length > (jav.max_actors || 3)
        ? jav.multi_actor_label || '多人'
        : sampleActors.join(' ');

  const rawTitle = '完全主观视角绝美演绎 4K高码珍藏版';
  const maxLen = Math.max(10, jav.max_title_len || 60);
  const title = rawTitle.slice(0, maxLen);

  let suffix = '';
  if (jav.keep_uncensored_suffix && jav.keep_chinese_suffix) suffix = '-UC';
  else if (jav.keep_uncensored_suffix) suffix = '-U';
  else if (jav.keep_chinese_suffix) suffix = '-C';

  const part = jav.keep_multi_parts ? '-CD1' : '';

  const map: Record<string, string> = {
    '{actor}': actorText,
    '{actors}': actorsAll,
    '{number}': 'SSIS-816',
    '{title}': title,
    '{year}': '2023',
    '{date}': '2023-08-22',
    '{studio}': 'S1',
    '{maker}': 'S1 NO.1 STYLE',
    '{series}': '极上画质',
    '{suffix}': suffix,
    '{part}': part,
  };

  let out = tpl;
  for (const [k, v] of Object.entries(map)) {
    out = out.split(k).join(v);
  }
  return out.replace(/[\\:*?"<>|]/g, '').replace(/\s{2,}/g, ' ').trim();
}

export function RulesPage() {
  const toast = useToast();
  const [loading, setLoading] = useState(true);
  const [jav, setJav] = useState<JavConfig | null>(null);
  const [words, setWords] = useState<WordsConfig | null>(null);
  const [activeTemplateField, setActiveTemplateField] = useState<'dir' | 'file'>('dir');
  const [savingJav, setSavingJav] = useState(false);
  const [savingWords, setSavingWords] = useState(false);
  const [confirmReset, setConfirmReset] = useState(false);

  const loadAll = useCallback(async () => {
    setLoading(true);
    try {
      const [cfg, w] = await Promise.all([api.getConfig(), api.getWords()]);
      setJav(cfg.jav);
      setWords(w);
    } catch (err) {
      toast.error('加载规则与词表失败', err instanceof Error ? err.message : undefined);
    } finally {
      setLoading(false);
    }
  }, [toast]);

  useEffect(() => {
    void loadAll();
  }, [loadAll]);

  const previewDir = useMemo(
    () => (jav ? renderTemplatePreview(jav.dir_template, jav, ['三上悠亚']) : ''),
    [jav],
  );
  const previewFile = useMemo(
    () => (jav ? renderTemplatePreview(jav.file_template, jav, ['三上悠亚']) : ''),
    [jav],
  );

  const insertToken = (token: string) => {
    if (!jav) return;
    if (activeTemplateField === 'dir') {
      setJav({ ...jav, dir_template: `${jav.dir_template}${token}` });
    } else {
      setJav({ ...jav, file_template: `${jav.file_template}${token}` });
    }
  };

  const handleSaveJav = async () => {
    if (!jav) return;
    setSavingJav(true);
    try {
      const updated = await api.updateConfig({ jav });
      setJav(updated.jav);
      toast.success('日区模板与分片规则已保存');
    } catch (err) {
      toast.error('保存模板规则失败', err instanceof Error ? err.message : undefined);
    } finally {
      setSavingJav(false);
    }
  };

  const handleSaveWords = async () => {
    if (!words) return;
    setSavingWords(true);
    try {
      const updated = await api.updateWords(words);
      setWords(updated);
      toast.success('国产洗名词表已保存');
    } catch (err) {
      toast.error('保存词表失败', err instanceof Error ? err.message : undefined);
    } finally {
      setSavingWords(false);
    }
  };

  const handleResetWords = async () => {
    setSavingWords(true);
    try {
      const reset = await api.resetWords();
      setWords(reset);
      setConfirmReset(false);
      toast.success('已恢复默认国产三词表');
    } catch (err) {
      toast.error('恢复默认词表失败', err instanceof Error ? err.message : undefined);
    } finally {
      setSavingWords(false);
    }
  };

  if (loading || !jav || !words) {
    return (
      <div className="space-y-5">
        <Skeleton className="h-64 w-full" />
        <Skeleton className="h-64 w-full" />
      </div>
    );
  }

  return (
    <div className="space-y-6">
      <div>
        <h1 className="text-xl font-semibold tracking-tight text-[var(--text-primary)]">
          模板、分片与词表
        </h1>
        <p className="mt-0.5 text-xs text-[var(--text-secondary)]">
          可视化编排日区入库目录/文件命名模板，并管理国产标题清洗的三组核心词库
        </p>
      </div>

      {/* JAV Template & Switches */}
      <Card
        title={
          <span className="flex items-center gap-2">
            <SlidersHorizontal className="h-4 w-4 text-[var(--coral)]" />
            日区命名模板与分片策略
          </span>
        }
        actions={
          <Button
            size="sm"
            variant="primary"
            loading={savingJav}
            onClick={() => void handleSaveJav()}
          >
            <Save className="h-3.5 w-3.5" />
            保存模板配置
          </Button>
        }
      >
        <div className="space-y-5">
          {/* Presets */}
          <div className="flex flex-wrap items-center gap-2">
            <span className="text-xs font-medium text-[var(--text-secondary)]">
              预设模板：
            </span>
            {PRESET_TEMPLATES.map((preset) => (
              <Button
                key={preset.name}
                size="xs"
                variant="secondary"
                onClick={() =>
                  setJav({
                    ...jav,
                    dir_template: preset.dir,
                    file_template: preset.file,
                  })
                }
              >
                <Sparkles className="h-3 w-3 text-[var(--brand)]" />
                {preset.name}
              </Button>
            ))}
          </div>

          {/* Clickable variable capsules */}
          <div className="kk-card-subtle p-3.5">
            <p className="mb-2 text-xs text-[var(--text-secondary)]">
              点击变量胶囊插入到当前聚焦模板（当前目标：
              <strong className="text-[var(--brand)]">
                {activeTemplateField === 'dir' ? '目录模板' : '文件名模板'}
              </strong>
              ）：
            </p>
            <div className="flex flex-wrap gap-1.5">
              {TEMPLATE_TOKENS.map((item) => (
                <button
                  key={item.token}
                  type="button"
                  onClick={() => insertToken(item.token)}
                  className="inline-flex items-center gap-1 rounded-full border border-[var(--border-strong)] bg-[var(--bg-surface)] px-2.5 py-1 text-xs transition-colors hover:border-[var(--brand)] hover:bg-[var(--brand-soft)] hover:text-[var(--brand)]"
                >
                  <code className="font-mono font-semibold">{item.token}</code>
                  <span className="text-[11px] text-[var(--text-muted)]">{item.label}</span>
                </button>
              ))}
            </div>
          </div>

          {/* Template Inputs */}
          <div className="grid gap-4 md:grid-cols-2">
            <div>
              <label
                htmlFor="jav-dir-tpl"
                className="mb-1.5 block text-xs font-medium text-[var(--text-secondary)]"
              >
                目录模板 <code className="font-mono">dir_template</code>
              </label>
              <input
                id="jav-dir-tpl"
                type="text"
                value={jav.dir_template}
                onFocus={() => setActiveTemplateField('dir')}
                onChange={(e) => setJav({ ...jav, dir_template: e.target.value })}
                className="kk-input h-9 w-full px-3 font-mono text-xs"
              />
            </div>

            <div>
              <label
                htmlFor="jav-file-tpl"
                className="mb-1.5 block text-xs font-medium text-[var(--text-secondary)]"
              >
                文件名模板（不含扩展名） <code className="font-mono">file_template</code>
              </label>
              <input
                id="jav-file-tpl"
                type="text"
                value={jav.file_template}
                onFocus={() => setActiveTemplateField('file')}
                onChange={(e) => setJav({ ...jav, file_template: e.target.value })}
                className="kk-input h-9 w-full px-3 font-mono text-xs"
              />
            </div>
          </div>

          {/* Live Rendered Preview */}
          <div className="rounded-lg border border-[var(--brand-soft-border)] bg-[var(--brand-soft)] p-3.5">
            <p className="text-[11px] font-semibold text-[var(--brand)]">
              实时渲染示例预览
            </p>
            <p className="mt-1 break-all font-mono text-xs text-[var(--text-primary)]">
              {previewDir}/{previewFile}.mp4
            </p>
          </div>

          {/* Numeric / Label Parameters */}
          <div className="grid gap-4 sm:grid-cols-2 lg:grid-cols-4">
            <div>
              <label className="mb-1 block text-xs font-medium text-[var(--text-secondary)]">
                最大演员数阈值
              </label>
              <input
                type="number"
                min={1}
                max={20}
                value={jav.max_actors}
                onChange={(e) =>
                  setJav({ ...jav, max_actors: Number(e.target.value) || 1 })
                }
                className="kk-input h-9 w-full px-3 tabular-nums text-sm"
              />
            </div>
            <div>
              <label className="mb-1 block text-xs font-medium text-[var(--text-secondary)]">
                多人合演占位词
              </label>
              <input
                type="text"
                value={jav.multi_actor_label}
                onChange={(e) =>
                  setJav({ ...jav, multi_actor_label: e.target.value })
                }
                className="kk-input h-9 w-full px-3 text-sm"
              />
            </div>
            <div>
              <label className="mb-1 block text-xs font-medium text-[var(--text-secondary)]">
                无演员兜底目录名
              </label>
              <input
                type="text"
                value={jav.unknown_actor_label}
                onChange={(e) =>
                  setJav({ ...jav, unknown_actor_label: e.target.value })
                }
                className="kk-input h-9 w-full px-3 text-sm"
              />
            </div>
            <div>
              <label className="mb-1 block text-xs font-medium text-[var(--text-secondary)]">
                片名最大截断长度
              </label>
              <input
                type="number"
                min={10}
                max={200}
                value={jav.max_title_len}
                onChange={(e) =>
                  setJav({ ...jav, max_title_len: Number(e.target.value) || 60 })
                }
                className="kk-input h-9 w-full px-3 tabular-nums text-sm"
              />
            </div>
          </div>

          {/* Toggles */}
          <div className="grid gap-4 border-t border-[var(--border-subtle)] pt-4 md:grid-cols-2">
            <ToggleSwitch
              checked={jav.keep_multi_parts}
              onChange={(v) => setJav({ ...jav, keep_multi_parts: v })}
              label="保留多盘分片标记 (-CD1 / -CD2)"
              description="自动合并同目录分片并规范后缀，避免拆散"
            />
            <ToggleSwitch
              checked={jav.keep_subtitles}
              onChange={(v) => setJav({ ...jav, keep_subtitles: v })}
              label="保留外挂字幕文件 (.srt / .ass)"
              description="随主视频同步重命名并保留语言后缀"
            />
            <ToggleSwitch
              checked={jav.keep_chinese_suffix}
              onChange={(v) => setJav({ ...jav, keep_chinese_suffix: v })}
              label="保留中文字幕后缀 (-C)"
              description="识别中字标识时在文件名追加 -C"
            />
            <ToggleSwitch
              checked={jav.keep_uncensored_suffix}
              onChange={(v) => setJav({ ...jav, keep_uncensored_suffix: v })}
              label="保留无码破解后缀 (-U / -UC)"
              description="仅无码追加 -U，无码且含中字追加 -UC"
            />
          </div>
        </div>
      </Card>

      {/* CN Three Word Lists */}
      <Card
        title="国产洗名三词表"
        subtitle="支持批量逗号/换行粘贴添加或点击标签删除，保存后立即作用于清洗管线"
        actions={
          <div className="flex flex-wrap items-center gap-2">
            {confirmReset ? (
              <div className="flex items-center gap-1.5 rounded-lg border border-[var(--danger-soft-border)] bg-[var(--danger-soft)] px-2.5 py-1">
                <span className="text-xs text-[var(--danger)]">确认重置为内置默认词表？</span>
                <Button
                  size="xs"
                  variant="danger"
                  loading={savingWords}
                  onClick={() => void handleResetWords()}
                >
                  确认恢复
                </Button>
                <Button
                  size="xs"
                  variant="ghost"
                  onClick={() => setConfirmReset(false)}
                >
                  取消
                </Button>
              </div>
            ) : (
              <Button
                size="sm"
                variant="secondary"
                disabled={savingWords}
                onClick={() => setConfirmReset(true)}
              >
                <RotateCcw className="h-3.5 w-3.5" />
                恢复默认
              </Button>
            )}
            <Button
              size="sm"
              variant="primary"
              loading={savingWords}
              onClick={() => void handleSaveWords()}
            >
              <Save className="h-3.5 w-3.5" />
              保存词表
            </Button>
          </div>
        }
      >
        <div className="grid gap-5 lg:grid-cols-3">
          <WordListEditor
            title="广告引流词 (ad_words)"
            description="命中即从国产标题中剥离的引流/博彩词"
            items={words.ad_words}
            badgeVariant="coral"
            onChange={(next) => setWords({ ...words, ad_words: next })}
          />
          <WordListEditor
            title="括号丢弃提示词 (bracket_hints)"
            description="[...] / 【...】 括号内含此词时整段丢弃"
            items={words.bracket_hints}
            badgeVariant="warn"
            onChange={(next) => setWords({ ...words, bracket_hints: next })}
          />
          <WordListEditor
            title="技术规格词 (tech_tokens)"
            description="剥离分辨率、编码与压制标记，如 1080p / x265"
            items={words.tech_tokens}
            badgeVariant="brand"
            onChange={(next) => setWords({ ...words, tech_tokens: next })}
          />
        </div>
      </Card>
    </div>
  );
}

function WordListEditor({
  title,
  description,
  items,
  badgeVariant,
  onChange,
}: {
  title: string;
  description: string;
  items: string[];
  badgeVariant: 'brand' | 'coral' | 'warn';
  onChange: (next: string[]) => void;
}) {
  const [input, setInput] = useState('');

  const addWords = () => {
    const tokens = input
      .split(/[\n,，]+/)
      .map((s) => s.trim())
      .filter(Boolean);
    if (tokens.length === 0) return;
    const set = new Set(items);
    for (const t of tokens) set.add(t);
    onChange(Array.from(set));
    setInput('');
  };

  const removeWord = (target: string) => {
    onChange(items.filter((w) => w !== target));
  };

  return (
    <div className="kk-card-subtle flex flex-col p-3.5">
      <div className="mb-2 flex items-center justify-between gap-2">
        <h3 className="text-xs font-semibold text-[var(--text-primary)]">{title}</h3>
        <Badge variant="neutral" className="tabular-nums">
          {items.length} 词
        </Badge>
      </div>
      <p className="mb-3 text-[11px] text-[var(--text-secondary)]">{description}</p>

      <div className="mb-3 flex gap-1.5">
        <input
          type="text"
          value={input}
          onChange={(e) => setInput(e.target.value)}
          onKeyDown={(e) => {
            if (e.key === 'Enter') {
              e.preventDefault();
              addWords();
            }
          }}
          placeholder="输入词条（支持逗号分隔）"
          className="kk-input h-8 min-w-0 flex-1 px-2.5 text-xs"
        />
        <Button size="xs" variant="secondary" onClick={addWords}>
          <Plus className="h-3.5 w-3.5" />
          添加
        </Button>
      </div>

      <div className="flex max-h-60 flex-wrap content-start gap-1.5 overflow-y-auto">
        {items.map((word) => (
          <span
            key={word}
            className={`inline-flex items-center gap-1 rounded-full border px-2 py-0.5 text-[11px] ${
              badgeVariant === 'coral'
                ? 'border-[var(--coral-soft-border)] bg-[var(--coral-soft)] text-[var(--coral)]'
                : badgeVariant === 'warn'
                  ? 'border-[var(--warn-soft-border)] bg-[var(--warn-soft)] text-[var(--warn)]'
                  : 'border-[var(--brand-soft-border)] bg-[var(--brand-soft)] text-[var(--brand)]'
            }`}
          >
            <span>{word}</span>
            <button
              type="button"
              onClick={() => removeWord(word)}
              aria-label={`删除 ${word}`}
              className="rounded-full p-0.5 hover:bg-[var(--bg-hover)]"
            >
              <X className="h-2.5 w-2.5" />
            </button>
          </span>
        ))}
      </div>
    </div>
  );
}
