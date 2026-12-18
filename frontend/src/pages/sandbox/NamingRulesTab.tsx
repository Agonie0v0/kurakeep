import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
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
import { Button, Cluster, ConfirmDialog, InlineRow, Panel, Skeleton } from '../../components/ui';
import { api } from '../../lib/api';
import { notifyConfigUpdated, onConfigUpdated } from '../../lib/configSync';
import type { JavConfig, NavPage, RegisterDirtyGuard, WordsConfig } from '../../types/api';
import { NumberUnit } from '../settings/fields';
import '../../styles/stitch-media-sandbox.css';

const TEMPLATE_TOKENS = [
  ['{actor}', '主演'],
  ['{actors}', '全部演员'],
  ['{number}', '编号'],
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
  ['按演员', '{actor}/{number} {title}', '{number}{suffix}{part}'],
  ['按年份和片商', '{year}/{studio}/{number} {title}', '{number}{suffix}{part}'],
  ['按编号', '{number}/{number} {title}', '{number}{suffix}{part}'],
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
    label: '片名长度上限',
    id: 'jav-max-title',
    min: 10,
    max: 200,
    fallback: 60,
    unit: '字',
  },
  {
    kind: 'text',
    key: 'multi_actor_label',
    label: '多人合演时显示',
    id: 'jav-multi-actor',
  },
  {
    kind: 'text',
    key: 'unknown_actor_label',
    label: '演员未知时显示',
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
  { key: 'ad_words', title: '广告词' },
  { key: 'tech_tokens', title: '画质与编码词' },
  { key: 'bracket_hints', title: '括号内关键词' },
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
  isDirty: boolean;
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
  loadRulesAndWords: (discardDraft?: boolean) => Promise<void>;
  handleSave: () => Promise<void>;
  handleResetWords: () => Promise<void>;
}

function renderPreview(
  tpl: string,
  jav: JavConfig,
  opts: { hasChinese: boolean; isUncensored: boolean; hasPart: boolean },
): string {
  const title = '海边的夏天与那一场午后的雨'.slice(
    0,
    Math.max(10, jav.max_title_len || 60),
  );
  const wantC = jav.keep_chinese_suffix && opts.hasChinese;
  const wantU = jav.keep_uncensored_suffix && opts.isUncensored;
  const suffix = wantU && wantC ? '-UC' : wantU ? '-U' : wantC ? '-C' : '';
  const part = opts.hasPart && jav.keep_multi_parts ? '-CD1' : '';
  const map: Record<string, string> = {
    '{actor}': '林夏',
    '{actors}': '林夏',
    '{number}': 'ABC-123',
    '{title}': title,
    '{year}': '2023',
    '{date}': '2023-08-22',
    '{studio}': '光影',
    '{maker}': '光影制作',
    '{series}': '四季',
    '{suffix}': suffix,
    '{part}': part,
  };
  let out = tpl;
  for (const [k, v] of Object.entries(map)) out = out.split(k).join(v);
  return out.replace(/[\\:*?"<>|]/g, '').replace(/\s{2,}/g, ' ').trim();
}


type EditableWordsFields = Pick<
  WordsConfig,
  'ad_words' | 'tech_tokens' | 'bracket_hints' | 'normalize_simplified'
>;

function pickEditableWords(
  words: WordsConfig | null | undefined,
): EditableWordsFields | null {
  if (!words) return null;
  return {
    ad_words: words.ad_words ?? [],
    tech_tokens: words.tech_tokens ?? [],
    bracket_hints: words.bracket_hints ?? [],
    normalize_simplified: words.normalize_simplified,
  };
}

function useNamingRules(
  draftWords?: WordsConfig | null,
  onWordsDraftChange?: (words: WordsConfig | null) => void,
  registerDirtyGuard?: RegisterDirtyGuard,
): NamingRulesController {
  const toast = useToast();
  const [loading, setLoading] = useState(true);
  const [jav, setJav] = useState<JavConfig | null>(null);
  const [baselineJav, setBaselineJav] = useState<JavConfig | null>(null);
  const [words, setWordsState] = useState<WordsConfig | null>(draftWords ?? null);
  const [baselineWords, setBaselineWords] = useState<EditableWordsFields | null>(null);
  const [activeField, setActiveField] = useState<'dir' | 'file'>('dir');
  const [saving, setSaving] = useState(false);
  const [resetting, setResetting] = useState(false);
  const [confirmResetOpen, setConfirmResetOpen] = useState(false);
  const draftWordsRef = useRef(draftWords);
  draftWordsRef.current = draftWords;

  const isDirty = useMemo(() => {
    if (!jav || !words || !baselineJav || !baselineWords) return false;
    if (JSON.stringify(jav) !== JSON.stringify(baselineJav)) return true;
    return JSON.stringify(pickEditableWords(words)) !== JSON.stringify(baselineWords);
  }, [baselineJav, baselineWords, jav, words]);

  const isDirtyRef = useRef(isDirty);
  isDirtyRef.current = isDirty;
  const savingRef = useRef(saving);
  savingRef.current = saving;

  const setWords = useCallback(
    (next: WordsConfig) => {
      setWordsState(next);
      onWordsDraftChange?.(next);
    },
    [onWordsDraftChange],
  );

  const loadRulesAndWords = useCallback(
    async (discardDraft = false) => {
      setLoading(true);
      try {
        const cfg = await api.getConfig();
        setJav(cfg.jav);
        setBaselineJav(cfg.jav);
        const draft = discardDraft ? null : draftWordsRef.current;
        setWordsState({
          ...(draft ?? cfg.words),
          blocked_sources: cfg.words.blocked_sources ?? [],
        });
        setBaselineWords(pickEditableWords(cfg.words));
        if (discardDraft) onWordsDraftChange?.(null);
      } catch (err) {
        toast.error('加载规则失败', err instanceof Error ? err.message : undefined);
      } finally {
        setLoading(false);
      }
    },
    [onWordsDraftChange, toast],
  );

  useEffect(() => {
    void loadRulesAndWords();
  }, [loadRulesAndWords]);

  useEffect(() => {
    return registerDirtyGuard?.('rules:words', () => isDirtyRef.current);
  }, [registerDirtyGuard]);

  useEffect(() => {
    return onConfigUpdated((source) => {
      if (source === 'naming-rules') return;
      if (!isDirtyRef.current && !savingRef.current) {
        void loadRulesAndWords(true);
      }
    });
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
      const updatedCfg = await api.updateConfig({
        jav,
        words: {
          ad_words: words.ad_words,
          tech_tokens: words.tech_tokens,
          bracket_hints: words.bracket_hints,
          normalize_simplified: words.normalize_simplified,
        },
      });
      setJav(updatedCfg.jav);
      setBaselineJav(updatedCfg.jav);
      setWordsState(updatedCfg.words);
      setBaselineWords(pickEditableWords(updatedCfg.words));
      onWordsDraftChange?.(null);
      notifyConfigUpdated('naming-rules');
      toast.success('命名规则已保存');
    } catch (err) {
      toast.error('保存失败', err instanceof Error ? err.message : undefined);
    } finally {
      setSaving(false);
    }
  }, [jav, onWordsDraftChange, toast, words]);

  const handleResetWords = useCallback(async () => {
    setResetting(true);
    try {
      const resetRes = await api.resetWords();
      setWordsState(resetRes);
      setBaselineWords(pickEditableWords(resetRes));
      onWordsDraftChange?.(null);
      setConfirmResetOpen(false);
      notifyConfigUpdated('naming-rules');
      toast.success('已恢复默认词表');
    } catch (err) {
      toast.error('恢复失败', err instanceof Error ? err.message : undefined);
    } finally {
      setResetting(false);
    }
  }, [onWordsDraftChange, toast]);

  return {
    loading,
    isDirty,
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
          <label key={key} htmlFor={id} className="u-grid u-gap-1">
            <span className="t-label">{label}</span>
            <input
              id={id}
              type="text"
              value={jav[key]}
              onFocus={() => onActiveFieldChange(field)}
              onChange={(e) => onChangeJav({ ...jav, [key]: e.target.value })}
              className="input mono u-w-full"
            />
          </label>
        ))}
      </div>

      <Cluster gap="2" aria-label="插入变量">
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
      </Cluster>

      <div
        className="stack-sm u-border-t u-pt-4"
        data-testid="naming-params-group"
      >
        <h3 className="t-section">命名参数与后缀</h3>
        <div className="field-grid">
          {PARAM_FIELDS.map((f) => (
            <label key={f.key} htmlFor={f.id} className="u-grid u-gap-1">
              <span className="t-label">{f.label}</span>
              {f.kind === 'number' ? (
                <NumberUnit
                  id={f.id}
                  min={f.min}
                  max={f.max}
                  fallback={f.fallback}
                  value={jav[f.key]}
                  unit={f.unit}
                  onChange={(v) =>
                    onChangeJav({
                      ...jav,
                      [f.key]: Math.max(f.min, v),
                    })
                  }
                />
              ) : (
                <input
                  id={f.id}
                  type="text"
                  value={jav[f.key]}
                  onChange={(e) => onChangeJav({ ...jav, [f.key]: e.target.value })}
                  className="input u-w-full"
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
        className="emby-tree-card"
        data-testid="emby-tree-preview"
      >
        {lines.map((l, i) => (
          <InlineRow
            key={i}
            gap="2"
            className="u-min-w-0"
            style={l.depth > 0 ? { paddingLeft: `${l.depth * 1.25}rem` } : undefined}
          >
            <span className="u-inline-flex u-muted u-shrink-0">
              {l.icon}
            </span>
            <span className="trunc" title={l.text}>{l.text}</span>
            {l.tag}
          </InlineRow>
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
      title="国产标题去除词表"
      actions={
        <button type="button" className="btn btn-sm" disabled={busy} onClick={onOpenReset}>
          <RotateCcw size={13} aria-hidden="true" />
          恢复默认
        </button>
      }
    >
      <div className="set-row u-pt-0">
        <div className="t-item">繁体转简体</div>
        <button
          type="button"
          className="switch"
          role="switch"
          aria-checked={Boolean(words.normalize_simplified)}
          aria-label="繁体转简体"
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

      <div className="opt-row">
        <span className="t-label">来源黑名单 ({blockedSources.length})</span>
        {onNavigate ? (
          <button
            type="button"
            className="text-button"
            onClick={() => onNavigate('rules', 'blacklist')}
          >
            管理黑名单
          </button>
        ) : null}
      </div>
    </Panel>
  );
}

export interface NamingRulesTabProps {
  draftWords?: WordsConfig | null;
  onWordsDraftChange?: (words: WordsConfig | null) => void;
  onNavigate?: (page: NavPage, subTab?: string) => void;
  registerDirtyGuard?: RegisterDirtyGuard;
}

export function NamingRulesTab({
  draftWords,
  onWordsDraftChange,
  onNavigate,
  registerDirtyGuard,
}: NamingRulesTabProps = {}) {
  const rules = useNamingRules(draftWords, onWordsDraftChange, registerDirtyGuard);

  if (rules.loading || !rules.jav || !rules.words) {
    return (
      <div className="stitch-naming-root">
        <div className="field-grid">
          <Skeleton size="canvas" />
          <Skeleton size="canvas" />
        </div>
      </div>
    );
  }

  return (
    <div className="stitch-naming-root">
      <div
        className="field-grid u-items-start"
        role="tabpanel"
        id="rules-panel-words"
        aria-labelledby="rules-tab-words"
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

      <InlineRow
        gap="2"
        justify="end"
        wrap
        data-testid="rules-save-bar"
      >
        {onNavigate ? (
          <Button variant="secondary" onClick={() => onNavigate('rules', 'replay')}>
            历史对比
          </Button>
        ) : null}
        <Button variant="secondary" disabled={rules.saving} onClick={() => void rules.loadRulesAndWords(true)}>
          <RotateCcw size={14} aria-hidden="true" />
          放弃修改
        </Button>
        <Button variant="primary" loading={rules.saving} onClick={() => void rules.handleSave()}>
          <Save size={14} aria-hidden="true" />
          保存
        </Button>
      </InlineRow>

      <ConfirmDialog
        open={rules.confirmResetOpen}
        title="恢复默认词表？"
        description="自定义词表、繁体转简体设置和来源黑名单会立即恢复为默认值。"
        tone="warning"
        confirmLabel="恢复默认"
        busyLabel="正在恢复…"
        busy={rules.resetting}
        onCancel={() => rules.setConfirmResetOpen(false)}
        onConfirm={() => void rules.handleResetWords()}
      />
    </div>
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
    <div className="kv u-gap-2">
      <div className="opt-row">
        <span className="t-label">
          {title} ({items.length})
        </span>
      </div>
      <InlineRow gap="2">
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
          placeholder="输入词条，用逗号分隔"
          aria-label={title}
          className="input u-flex-1"
        />
        <button type="button" className="btn" onClick={addWords}>
          <Plus size={13} aria-hidden="true" />
          添加
        </button>
      </InlineRow>
      <Cluster gap="2">
        {items.map((word) => (
          <span key={word} className="badge badge-tag mono">
            <span>{word}</span>
            <button
              type="button"
              onClick={() => onChange(items.filter((w) => w !== word))}
              aria-label={`删除 ${word}`}
              className="badge-tag-close"
            >
              <X size={11} aria-hidden="true" />
            </button>
          </span>
        ))}
      </Cluster>
    </div>
  );
}

export default NamingRulesTab;
