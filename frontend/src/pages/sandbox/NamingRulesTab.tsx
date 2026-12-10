import {
  useCallback,
  useEffect,
  useMemo,
  useState,
  type ReactNode,
} from 'react';
import {
  FileCode2,
  Film,
  Folder,
  FolderOpen,
  Image as ImageIcon,
  Plus,
  RotateCcw,
  Save,
  Sparkles,
  Subtitles,
  X,
} from 'lucide-react';
import { useToast } from '../../components/Toast';
import { Button, ConfirmDialog, Panel, Skeleton } from '../../components/ui';
import { api } from '../../lib/api';
import type { JavConfig, NavPage, WordsConfig } from '../../types/api';

const TEMPLATE_TOKENS = [
  ['{actor}', '主演员'],
  ['{actors}', '全演员'],
  ['{number}', '番号'],
  ['{title}', '标题'],
  ['{year}', '年份'],
  ['{date}', '日期'],
  ['{studio}', '片商'],
  ['{maker}', '制作商'],
  ['{series}', '系列'],
  ['{suffix}', '后缀'],
  ['{part}', '分片'],
] as const;

const PRESET_TEMPLATES = [
  ['演员分层', '{actor}/{number} {title}', '{number}{suffix}{part}'],
  ['年份片商', '{year}/{studio}/{number} {title}', '{number}{suffix}{part}'],
  ['独立番号', '{number}/{number} {title}', '{number}{suffix}{part}'],
] as const;

const PARAM_FIELDS = [
  {
    kind: 'number',
    key: 'max_actors',
    label: '最大演员数',
    id: 'jav-max-actors',
    min: 1,
    max: 20,
    fallback: 1,
    unit: '人',
  },
  {
    kind: 'number',
    key: 'max_title_len',
    label: '片名截断长度',
    id: 'jav-max-title',
    min: 10,
    max: 200,
    fallback: 60,
    unit: '字',
  },
  {
    kind: 'text',
    key: 'multi_actor_label',
    label: '多人合演占位',
    id: 'jav-multi-actor',
  },
  {
    kind: 'text',
    key: 'unknown_actor_label',
    label: '无演员兜底',
    id: 'jav-unknown-actor',
  },
] as const;

const TOGGLE_FIELDS = [
  ['keep_chinese_suffix', '保留中字 (-C)'],
  ['keep_uncensored_suffix', '保留无码 (-U/-UC)'],
  ['keep_multi_parts', '保留分片 (-CD1)'],
  ['keep_subtitles', '保留字幕 (.srt/.ass)'],
] as const;

type WordArrayKey = 'ad_words' | 'tech_tokens' | 'bracket_hints';

const WORD_LISTS: ReadonlyArray<{ key: WordArrayKey; title: string }> = [
  { key: 'ad_words', title: '广告引流词' },
  { key: 'tech_tokens', title: '技术规格词' },
  { key: 'bracket_hints', title: '括号丢弃词' },
];

interface NamingPreviewCases {
  dir: string;
  dirParts: string[];
  fileC: string;
  fileU: string;
  fileUC: string;
}

interface NamingRulesController {
  loading: boolean;
  jav: JavConfig | null;
  setJav: (next: JavConfig) => void;
  words: WordsConfig | null;
  setWords: (next: WordsConfig) => void;
  activeField: 'dir' | 'file';
  setActiveField: (field: 'dir' | 'file') => void;
  saving: boolean;
  resetting: boolean;
  confirmResetOpen: boolean;
  setConfirmResetOpen: (open: boolean) => void;
  previewCases: NamingPreviewCases | null;
  loadRulesAndWords: () => Promise<void>;
  handleSave: () => Promise<void>;
  handleResetWords: () => Promise<void>;
}

function renderPreview(
  tpl: string,
  jav: JavConfig,
  opts: { hasChinese: boolean; isUncensored: boolean; hasPart: boolean },
): string {
  const title = '完全主观视角绝美演绎 4K高码珍藏版'.slice(
    0,
    Math.max(10, jav.max_title_len || 60),
  );
  const wantC = jav.keep_chinese_suffix && opts.hasChinese;
  const wantU = jav.keep_uncensored_suffix && opts.isUncensored;
  const suffix = wantU && wantC ? '-UC' : wantU ? '-U' : wantC ? '-C' : '';
  const part = opts.hasPart && jav.keep_multi_parts ? '-CD1' : '';
  const map: Record<string, string> = {
    '{actor}': '三上悠亚',
    '{actors}': '三上悠亚',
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
  for (const [k, v] of Object.entries(map)) out = out.split(k).join(v);
  return out.replace(/[\\:*?"<>|]/g, '').replace(/\s{2,}/g, ' ').trim();
}


function useNamingRules(onWordsDraftChange?: (words: WordsConfig) => void): NamingRulesController {
  const toast = useToast();
  const [loading, setLoading] = useState(true);
  const [jav, setJav] = useState<JavConfig | null>(null);
  const [words, setWordsState] = useState<WordsConfig | null>(null);
  const [activeField, setActiveField] = useState<'dir' | 'file'>('dir');
  const [saving, setSaving] = useState(false);
  const [resetting, setResetting] = useState(false);
  const [confirmResetOpen, setConfirmResetOpen] = useState(false);

  const setWords = useCallback(
    (next: WordsConfig) => {
      setWordsState(next);
      onWordsDraftChange?.(next);
    },
    [onWordsDraftChange],
  );

  const loadRulesAndWords = useCallback(async () => {
    setLoading(true);
    try {
      const [cfg, w] = await Promise.all([api.getConfig(), api.getWords()]);
      setJav(cfg.jav);
      const merged: WordsConfig = {
        ad_words: w.ad_words ?? [],
        bracket_hints: w.bracket_hints ?? [],
        tech_tokens: w.tech_tokens ?? [],
        normalize_simplified: w.normalize_simplified ?? cfg.words?.normalize_simplified ?? false,
        blocked_sources: w.blocked_sources ?? cfg.words?.blocked_sources ?? [],
      };
      setWordsState(merged);
      onWordsDraftChange?.(merged);
    } catch (err) {
      toast.error('加载规则失败', err instanceof Error ? err.message : undefined);
    } finally {
      setLoading(false);
    }
  }, [onWordsDraftChange, toast]);

  useEffect(() => {
    void loadRulesAndWords();
  }, [loadRulesAndWords]);

  const previewCases = useMemo<NamingPreviewCases | null>(() => {
    if (!jav) return null;
    const dir = renderPreview(jav.dir_template, jav, {
      hasChinese: true,
      isUncensored: false,
      hasPart: false,
    });
    const dirParts = dir
      .split('/')
      .map((s) => s.trim())
      .filter(Boolean);
    return {
      dir,
      dirParts: dirParts.length > 0 ? dirParts : ['未命名目录'],
      fileC: renderPreview(jav.file_template, jav, {
        hasChinese: true,
        isUncensored: false,
        hasPart: true,
      }),
      fileU: renderPreview(jav.file_template, jav, {
        hasChinese: false,
        isUncensored: true,
        hasPart: false,
      }),
      fileUC: renderPreview(jav.file_template, jav, {
        hasChinese: true,
        isUncensored: true,
        hasPart: true,
      }),
    };
  }, [jav]);

  const handleSave = useCallback(async () => {
    if (!jav || !words) return;
    setSaving(true);
    try {
      const [updatedCfg, updatedWords] = await Promise.all([
        api.updateConfig({ jav }),
        api.updateWords(words),
      ]);
      setJav(updatedCfg.jav);
      setWords(updatedWords);
      toast.success('命名模板与词库已保存');
    } catch (err) {
      toast.error('保存失败', err instanceof Error ? err.message : undefined);
    } finally {
      setSaving(false);
    }
  }, [jav, words, toast]);

  const handleResetWords = useCallback(async () => {
    setResetting(true);
    try {
      setWords(await api.resetWords());
      setConfirmResetOpen(false);
      toast.success('已恢复默认词库');
    } catch (err) {
      toast.error('恢复失败', err instanceof Error ? err.message : undefined);
    } finally {
      setResetting(false);
    }
  }, [toast]);

  return {
    loading,
    jav,
    setJav,
    words,
    setWords,
    activeField,
    setActiveField,
    saving,
    resetting,
    confirmResetOpen,
    setConfirmResetOpen,
    previewCases,
    loadRulesAndWords,
    handleSave,
    handleResetWords,
  };
}


interface NamingTemplateCardsProps {
  jav: JavConfig;
  activeField: 'dir' | 'file';
  onActiveFieldChange: (field: 'dir' | 'file') => void;
  onChangeJav: (next: JavConfig) => void;
}

/** 左栏：日区命名模板 + 参数 + 开关（单个 .panel，对照原型 field-grid 左列） */
function NamingTemplatePanel({
  jav,
  activeField,
  onActiveFieldChange,
  onChangeJav,
}: NamingTemplateCardsProps) {
  return (
    <Panel
      title="日区命名模板"
      actions={PRESET_TEMPLATES.map(([name, dir, file]) => (
        <button
          key={name}
          type="button"
          className="btn btn-sm"
          onClick={() =>
            onChangeJav({ ...jav, dir_template: dir, file_template: file })
          }
        >
          <Sparkles size={12} aria-hidden="true" />
          {name}
        </button>
      ))}
    >
      <div className="stack-sm">
        {(
          [
            ['dir', 'dir_template', '目录模板', 'jav-dir-tpl'],
            ['file', 'file_template', '文件名模板', 'jav-file-tpl'],
          ] as const
        ).map(([field, key, label, id]) => (
          <label key={key} htmlFor={id} className="stack-sm" style={{ gap: '0.25rem' }}>
            <span className="t-label">{label}</span>
            <input
              id={id}
              type="text"
              value={jav[key]}
              onFocus={() => onActiveFieldChange(field)}
              onChange={(e) => onChangeJav({ ...jav, [key]: e.target.value })}
              className="input mono"
              style={{ width: '100%' }}
            />
          </label>
        ))}
      </div>

      <div
        style={{ display: 'flex', flexWrap: 'wrap', gap: '0.375rem', alignItems: 'center' }}
        aria-label="插入变量"
      >
        <span className="badge b-accent">
          插入到 {activeField === 'dir' ? '目录' : '文件名'}
        </span>
        {TEMPLATE_TOKENS.map(([token, label]) => (
          <button
            key={token}
            type="button"
            className="chip"
            title={label}
            onClick={() =>
              onChangeJav(
                activeField === 'dir'
                  ? { ...jav, dir_template: `${jav.dir_template}${token}` }
                  : { ...jav, file_template: `${jav.file_template}${token}` },
              )
            }
          >
            <span className="mono">{token}</span> {label}
          </button>
        ))}
      </div>

      <div
        className="stack-sm"
        data-testid="naming-params-group"
        style={{ borderTop: '1px solid var(--line-soft)', paddingTop: '1rem' }}
      >
        <h3 className="t-section">命名参数与后缀</h3>
        <div className="field-grid">
          {PARAM_FIELDS.map((f) => (
            <label key={f.key} htmlFor={f.id} className="stack-sm" style={{ gap: '0.25rem' }}>
              <span className="t-label">
                {f.label}
                {f.kind === 'number' ? `（${f.unit}）` : ''}
              </span>
              {f.kind === 'number' ? (
                <input
                  id={f.id}
                  type="number"
                  min={f.min}
                  max={f.max}
                  value={jav[f.key]}
                  onChange={(e) =>
                    onChangeJav({
                      ...jav,
                      [f.key]: Math.max(f.min, Number(e.target.value) || f.fallback),
                    })
                  }
                  className="input tnum"
                  style={{ width: '100%' }}
                />
              ) : (
                <input
                  id={f.id}
                  type="text"
                  value={jav[f.key]}
                  onChange={(e) => onChangeJav({ ...jav, [f.key]: e.target.value })}
                  className="input"
                  style={{ width: '100%' }}
                />
              )}
            </label>
          ))}
        </div>
        <div>
          {TOGGLE_FIELDS.map(([key, label]) => (
            <div key={key} className="set-row">
              <span className="t-item">{label}</span>
              <button
                type="button"
                className="switch"
                role="switch"
                aria-checked={jav[key]}
                aria-label={label}
                onClick={() => onChangeJav({ ...jav, [key]: !jav[key] })}
              >
                <i />
              </button>
            </div>
          ))}
        </div>
      </div>
    </Panel>
  );
}

interface TreeLine {
  depth: number;
  icon: ReactNode;
  text: string;
  tag?: ReactNode;
}

function NamingPreviewPanel({
  jav,
  previewCases,
}: {
  jav: JavConfig;
  previewCases: NamingPreviewCases | null;
}) {
  if (!previewCases) return null;
  const d = previewCases.dirParts.length;
  const lines: TreeLine[] = [
    ...previewCases.dirParts.map<TreeLine>((p, i) => ({
      depth: i,
      icon: i === d - 1 ? <FolderOpen size={14} /> : <Folder size={14} />,
      text: `${p}/`,
    })),
    { depth: d, icon: <Film size={14} />, text: `${previewCases.fileC}.mp4`, tag: <span className="badge b-ok">中字</span> },
    { depth: d, icon: <Film size={14} />, text: `${previewCases.fileU}.mp4`, tag: <span className="badge b-warn">无码</span> },
    { depth: d, icon: <Film size={14} />, text: `${previewCases.fileUC}.mp4`, tag: <span className="badge b-jav">无码+中字</span> },
    { depth: d, icon: <FileCode2 size={14} />, text: `${previewCases.fileC}.strm`, tag: <span className="badge b-accent">STRM</span> },
    { depth: d, icon: <ImageIcon size={14} />, text: 'poster.jpg / fanart.jpg' },
  ];
  if (jav.keep_subtitles) {
    lines.push({
      depth: d,
      icon: <Subtitles size={14} />,
      text: `${previewCases.fileC}.zh.srt`,
      tag: <span className="badge">字幕</span>,
    });
  }
  return (
    <Panel title="Emby 目录预览">
      <div
        className="kv mono"
        data-testid="emby-tree-preview"
        style={{ fontSize: '0.8125rem', lineHeight: 1.9, gap: 0 }}
      >
        {lines.map((l, i) => (
          <div
            key={i}
            style={{
              display: 'flex',
              alignItems: 'center',
              gap: '0.5rem',
              paddingLeft: `${l.depth * 1.25}rem`,
              minWidth: 0,
            }}
          >
            <span style={{ display: 'inline-flex', color: 'var(--muted)', flexShrink: 0 }}>
              {l.icon}
            </span>
            <span className="trunc" title={l.text}>{l.text}</span>
            {l.tag}
          </div>
        ))}
      </div>
    </Panel>
  );
}

function WordsLibraryPanel({
  words,
  busy = false,
  onChangeWords,
  onOpenReset,
  onNavigate,
}: {
  words: WordsConfig;
  busy?: boolean;
  onChangeWords: (next: WordsConfig) => void;
  onOpenReset: () => void;
  onNavigate?: (page: NavPage, subTab?: string) => void;
}) {
  const blockedSources = words.blocked_sources ?? [];
  return (
    <Panel
      title="国产去广告词库"
      actions={
        <button type="button" className="btn btn-sm" disabled={busy} onClick={onOpenReset}>
          <RotateCcw size={13} aria-hidden="true" />
          恢复默认
        </button>
      }
    >
      <div className="set-row" style={{ paddingTop: 0 }}>
        <div style={{ minWidth: 0 }}>
          <div className="t-item">繁→简前置规范化</div>
          <div className="t-meta">在三词表清洗前先将繁体字转为简体，确保繁体广告词命中现有简体词表</div>
        </div>
        <button
          type="button"
          className="switch"
          role="switch"
          aria-checked={Boolean(words.normalize_simplified)}
          aria-label="繁转简前置规范化"
          onClick={() =>
            onChangeWords({
              ...words,
              normalize_simplified: !words.normalize_simplified,
            })
          }
        >
          <i />
        </button>
      </div>

      <div className="stack-sm" data-testid="words-editors">
        {WORD_LISTS.map(({ key, title }) => (
          <WordListEditor
            key={key}
            title={title}
            items={words[key] ?? []}
            onChange={(next) => onChangeWords({ ...words, [key]: next })}
          />
        ))}
      </div>

      <div className="kv" style={{ gap: '0.5rem' }}>
        <div className="opt-row">
          <span className="t-label">来源黑名单预览 ({blockedSources.length})</span>
          {onNavigate ? (
            <button
              type="button"
              className="text-button"
              onClick={() => onNavigate('inbox', 'blacklist')}
            >
              管理来源黑名单 →
            </button>
          ) : null}
        </div>
        {blockedSources.length === 0 ? (
          <span className="t-meta">暂无拉黑来源</span>
        ) : (
          <div style={{ display: 'flex', flexWrap: 'wrap', gap: '0.375rem' }}>
            {blockedSources.slice(0, 12).map((src) => (
              <span key={src} className="badge b-danger mono">
                {src}
              </span>
            ))}
            {blockedSources.length > 12 ? (
              <span className="badge">+{blockedSources.length - 12}</span>
            ) : null}
          </div>
        )}
      </div>
    </Panel>
  );
}

export interface NamingRulesTabProps {
  onWordsDraftChange?: (words: WordsConfig) => void;
  onNavigate?: (page: NavPage, subTab?: string) => void;
}

export function NamingRulesTab({
  onWordsDraftChange,
  onNavigate,
}: NamingRulesTabProps = {}) {
  const rules = useNamingRules(onWordsDraftChange);

  if (rules.loading || !rules.jav || !rules.words) {
    return (
      <div className="field-grid">
        <Skeleton style={{ height: '20rem' }} />
        <Skeleton style={{ height: '20rem' }} />
      </div>
    );
  }

  return (
    <>
      <div
        className="field-grid"
        style={{ alignItems: 'start' }}
        role="tabpanel"
        id="sandbox-rules-panel-rules"
        aria-labelledby="sandbox-rules-tab-rules"
        data-testid="rules-split"
      >
        <NamingTemplatePanel
          jav={rules.jav}
          activeField={rules.activeField}
          onActiveFieldChange={rules.setActiveField}
          onChangeJav={rules.setJav}
        />
        <div className="stack">
          <NamingPreviewPanel jav={rules.jav} previewCases={rules.previewCases} />
          <WordsLibraryPanel
            words={rules.words}
            busy={rules.saving || rules.resetting}
            onChangeWords={rules.setWords}
            onOpenReset={() => rules.setConfirmResetOpen(true)}
            onNavigate={onNavigate}
          />
        </div>
      </div>

      <div
        data-testid="rules-save-bar"
        style={{
          display: 'flex',
          justifyContent: 'flex-end',
          gap: '0.5rem',
          flexWrap: 'wrap',
        }}
      >
        {onNavigate ? (
          <Button variant="secondary" onClick={() => onNavigate('lab', 'replay')}>
            保存前回放验证 →
          </Button>
        ) : null}
        <Button variant="secondary" disabled={rules.saving} onClick={() => void rules.loadRulesAndWords()}>
          <RotateCcw size={14} aria-hidden="true" />
          放弃修改
        </Button>
        <Button variant="primary" loading={rules.saving} onClick={() => void rules.handleSave()}>
          <Save size={14} aria-hidden="true" />
          保存
        </Button>
      </div>

      <ConfirmDialog
        open={rules.confirmResetOpen}
        title="恢复默认国产三词库"
        description="确定将广告引流词、技术规格词与括号丢弃词重置为默认值？"
        tone="warning"
        confirmLabel="恢复默认"
        busyLabel="正在恢复…"
        busy={rules.resetting}
        onCancel={() => rules.setConfirmResetOpen(false)}
        onConfirm={() => void rules.handleResetWords()}
      />
    </>
  );
}

function WordListEditor({
  title,
  items,
  onChange,
}: {
  title: string;
  items: string[];
  onChange: (next: string[]) => void;
}) {
  const [input, setInput] = useState('');

  const addWords = () => {
    const tokens = input
      .split(/[\n,，]+/)
      .map((s) => s.trim())
      .filter(Boolean);
    if (tokens.length === 0) return;
    onChange(Array.from(new Set([...items, ...tokens])));
    setInput('');
  };

  return (
    <div className="kv" style={{ gap: '0.625rem' }}>
      <div className="opt-row">
        <span className="t-label">
          {title} ({items.length})
        </span>
      </div>
      <div style={{ display: 'flex', gap: '0.5rem' }}>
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
          placeholder="输入词条，逗号分隔..."
          aria-label={title}
          className="input"
          style={{ flex: 1 }}
        />
        <button type="button" className="btn btn-sm" style={{ height: '2.125rem' }} onClick={addWords}>
          <Plus size={13} aria-hidden="true" />
          添加
        </button>
      </div>
      <div style={{ display: 'flex', flexWrap: 'wrap', gap: '0.375rem' }}>
        {items.map((word) => (
          <span key={word} className="badge mono" style={{ gap: '0.25rem', paddingRight: '0.25rem' }}>
            <span>{word}</span>
            <button
              type="button"
              onClick={() => onChange(items.filter((w) => w !== word))}
              aria-label={`删除 ${word}`}
              style={{ display: 'inline-flex', color: 'var(--muted)' }}
            >
              <X size={11} aria-hidden="true" />
            </button>
          </span>
        ))}
      </div>
    </div>
  );
}

export default NamingRulesTab;
