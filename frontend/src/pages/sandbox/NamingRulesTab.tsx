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
  FileText,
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
import {
  Button,
  Cluster,
  ConfirmDialog,
  FloatingSaveBar,
  InlineRow,
  Panel,
  Skeleton,
} from '../../components/ui';
import { api } from '../../lib/api';
import { notifyConfigUpdated, onConfigUpdated } from '../../lib/configSync';
import type { JavConfig, NavPage, NfoFileMode, RegisterDirtyGuard, WordsConfig } from '../../types/api';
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
  ['{resolution}', '分辨率'],
  ['{suffix}', '后缀'],
  ['{part}', '分片'],
] as const;

const PRESET_TEMPLATES = [
  ['按演员', '{actor}/{number} {title}', '{number}{suffix}{part}'],
  ['按演员·仅番号', '{actor}/{number}', '{number}{suffix}{part}'],
  ['仅番号', '{number}', '{number}{suffix}{part}'],
  ['按年份和片商', '{year}/{studio}/{number} {title}', '{number}{suffix}{part}'],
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
  ['keep_resolution_suffix', '保留分辨率后缀 (-4K/-8K/-1080P)'],
  ['keep_multi_parts', '保留分片 (-CD1)'],
  ['keep_subtitles', '保留字幕 (.srt/.ass)'],
] as const;

const CUSTOM_SUFFIX_PRESETS = ['LTX', 'HDR', 'VR', '60FPS', 'AI'] as const;

function normalizeCustomSuffixToken(raw: string): string {
  return raw
    .trim()
    .replace(/^[-_]+/, '')
    .replace(/[\\/:*?"<>|]/g, '')
    .trim();
}

type WordArrayKey = 'ad_words' | 'tech_tokens' | 'bracket_hints';

type PendingWordInputs = Record<WordArrayKey, string>;

const EMPTY_PENDING_WORD_INPUTS: PendingWordInputs = {
  ad_words: '',
  tech_tokens: '',
  bracket_hints: '',
};

function parseWordTokens(raw: string): string[] {
  return raw
    .split(/[\n,，]+/)
    .map((s) => s.trim())
    .filter(Boolean);
}

function mergePendingWords(
  base: WordsConfig,
  pending: PendingWordInputs,
): { merged: WordsConfig; addedCount: number } {
  let addedCount = 0;
  const mergeKey = (key: WordArrayKey): string[] => {
    const existing = base[key] ?? [];
    const tokens = parseWordTokens(pending[key]);
    if (tokens.length === 0) return existing;
    const seen = new Set(existing);
    const next = [...existing];
    for (const token of tokens) {
      if (!seen.has(token)) {
        seen.add(token);
        next.push(token);
        addedCount += 1;
      }
    }
    return next;
  };
  return {
    merged: {
      ...base,
      ad_words: mergeKey('ad_words'),
      tech_tokens: mergeKey('tech_tokens'),
      bracket_hints: mergeKey('bracket_hints'),
    },
    addedCount,
  };
}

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
  isJavDirty: boolean;
  pendingWordCount: number;
  jav: JavConfig | null;
  setJav: (next: JavConfig) => void;
  nfoFileMode: NfoFileMode;
  setNfoFileMode: (next: NfoFileMode) => void;
  words: WordsConfig | null;
  setWords: (next: WordsConfig) => void;
  pendingWordInputs: PendingWordInputs;
  setPendingWordInput: (key: WordArrayKey, val: string) => void;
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
  const baseSuffix = wantU && wantC ? 'UC' : wantU ? 'U' : wantC ? 'C' : '';
  const suffixParts: string[] = [];
  if (baseSuffix) suffixParts.push(baseSuffix);
  if (jav.keep_resolution_suffix && !tpl.includes('{resolution}')) {
    suffixParts.push('4K');
  }
  for (const tok of jav.custom_suffix_tokens ?? []) {
    const clean = normalizeCustomSuffixToken(tok);
    if (
      clean &&
      !suffixParts.some((p) => p.toLowerCase() === clean.toLowerCase())
    ) {
      suffixParts.push(clean);
    }
  }
  const suffix = suffixParts.length > 0 ? `-${suffixParts.join('-')}` : '';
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
    '{resolution}': '4K',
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
  onJavDirtyChange?: (dirty: boolean) => void,
  onPendingWordCountChange?: (count: number) => void,
): NamingRulesController {
  const toast = useToast();
  const [loading, setLoading] = useState(true);
  const [jav, setJav] = useState<JavConfig | null>(null);
  const [baselineJav, setBaselineJav] = useState<JavConfig | null>(null);
  const [nfoFileMode, setNfoFileMode] = useState<NfoFileMode>('movie');
  const [baselineNfoFileMode, setBaselineNfoFileMode] = useState<NfoFileMode>('movie');
  const [words, setWordsState] = useState<WordsConfig | null>(draftWords ?? null);
  const [baselineWords, setBaselineWords] = useState<EditableWordsFields | null>(null);
  const [pendingWordInputs, setPendingWordInputs] = useState<PendingWordInputs>(
    EMPTY_PENDING_WORD_INPUTS,
  );
  const [activeField, setActiveField] = useState<'dir' | 'file'>('dir');
  const [saving, setSaving] = useState(false);
  const [resetting, setResetting] = useState(false);
  const [confirmResetOpen, setConfirmResetOpen] = useState(false);
  const draftWordsRef = useRef(draftWords);
  draftWordsRef.current = draftWords;
  const wordsRef = useRef(words);
  wordsRef.current = words;
  const baselineWordsRef = useRef(baselineWords);
  baselineWordsRef.current = baselineWords;
  const pendingWordInputsRef = useRef(pendingWordInputs);
  pendingWordInputsRef.current = pendingWordInputs;

  const isJavDirty = useMemo(() => {
    if (!jav || !baselineJav) return false;
    return (
      JSON.stringify(jav) !== JSON.stringify(baselineJav) ||
      nfoFileMode !== baselineNfoFileMode
    );
  }, [baselineJav, baselineNfoFileMode, jav, nfoFileMode]);

  const pendingWordCount = useMemo(
    () => (words ? mergePendingWords(words, pendingWordInputs).addedCount : 0),
    [pendingWordInputs, words],
  );
  const hasPendingWordTokens = pendingWordCount > 0;

  const isWordsDirty = useMemo(() => {
    if (!words || !baselineWords) return false;
    if (hasPendingWordTokens) return true;
    return JSON.stringify(pickEditableWords(words)) !== JSON.stringify(baselineWords);
  }, [baselineWords, hasPendingWordTokens, words]);

  const isDirty = isJavDirty || isWordsDirty;

  const isJavDirtyRef = useRef(isJavDirty);
  isJavDirtyRef.current = isJavDirty;
  const isWordsDirtyRef = useRef(isWordsDirty);
  isWordsDirtyRef.current = isWordsDirty;
  const isDirtyRef = useRef(isDirty);
  isDirtyRef.current = isDirty;
  const savingRef = useRef(saving);
  savingRef.current = saving;

  useEffect(() => {
    onJavDirtyChange?.(isJavDirty);
  }, [isJavDirty, onJavDirtyChange]);

  useEffect(() => {
    return () => {
      onJavDirtyChange?.(false);
    };
  }, [onJavDirtyChange]);

  useEffect(() => {
    onPendingWordCountChange?.(pendingWordCount);
  }, [onPendingWordCountChange, pendingWordCount]);

  useEffect(() => {
    return () => {
      onPendingWordCountChange?.(0);
    };
  }, [onPendingWordCountChange]);

  const publishWordsDraft = useCallback(
    (nextWords: WordsConfig, nextPending: PendingWordInputs) => {
      const { merged } = mergePendingWords(nextWords, nextPending);
      const base = baselineWordsRef.current;
      if (
        base &&
        JSON.stringify(pickEditableWords(merged)) === JSON.stringify(base)
      ) {
        onWordsDraftChange?.(null);
      } else {
        onWordsDraftChange?.(merged);
      }
    },
    [onWordsDraftChange],
  );

  const setPendingWordInput = useCallback(
    (key: WordArrayKey, val: string) => {
      const prev = pendingWordInputsRef.current;
      if (prev[key] === val) return;
      const next = { ...prev, [key]: val };
      pendingWordInputsRef.current = next;
      setPendingWordInputs(next);
      if (wordsRef.current) {
        publishWordsDraft(wordsRef.current, next);
      }
    },
    [publishWordsDraft],
  );

  const setWords = useCallback(
    (next: WordsConfig) => {
      wordsRef.current = next;
      setWordsState(next);
      publishWordsDraft(next, pendingWordInputsRef.current);
    },
    [publishWordsDraft],
  );

  const loadRulesAndWords = useCallback(
    async (discardDraft = false) => {
      setLoading(true);
      try {
        const cfg = await api.getConfig();
        setJav(cfg.jav);
        setBaselineJav(cfg.jav);
        const mode: NfoFileMode = cfg.artwork?.nfo_file_mode === 'video' ? 'video' : 'movie';
        setNfoFileMode(mode);
        setBaselineNfoFileMode(mode);
        const draft = discardDraft ? null : draftWordsRef.current;
        const nextWords: WordsConfig = {
          ...(draft ?? cfg.words),
          blocked_sources: cfg.words.blocked_sources ?? [],
        };
        wordsRef.current = nextWords;
        setWordsState(nextWords);
        const nextBase = pickEditableWords(cfg.words);
        baselineWordsRef.current = nextBase;
        setBaselineWords(nextBase);
        if (discardDraft) {
          pendingWordInputsRef.current = EMPTY_PENDING_WORD_INPUTS;
          setPendingWordInputs(EMPTY_PENDING_WORD_INPUTS);
          onWordsDraftChange?.(null);
        }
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
    if (!registerDirtyGuard) return;
    const unsubJav = registerDirtyGuard('rules:jav', () => isJavDirtyRef.current);
    const unsubWords = registerDirtyGuard('rules:words', () => isWordsDirtyRef.current);
    return () => {
      unsubJav();
      unsubWords();
    };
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
    const { merged, addedCount: mergedPendingCount } = mergePendingWords(
      words,
      pendingWordInputs,
    );

    setSaving(true);
    try {
      const updatedCfg = await api.updateConfig({
        jav,
        ...(nfoFileMode !== baselineNfoFileMode
          ? { artwork: { nfo_file_mode: nfoFileMode } }
          : {}),
        words: {
          ad_words: merged.ad_words,
          tech_tokens: merged.tech_tokens,
          bracket_hints: merged.bracket_hints,
          normalize_simplified: merged.normalize_simplified,
        },
      });
      setJav(updatedCfg.jav);
      setBaselineJav(updatedCfg.jav);
      const nextMode: NfoFileMode =
        updatedCfg.artwork?.nfo_file_mode === 'video' ? 'video' : 'movie';
      setNfoFileMode(nextMode);
      setBaselineNfoFileMode(nextMode);
      wordsRef.current = updatedCfg.words;
      setWordsState(updatedCfg.words);
      const nextBase = pickEditableWords(updatedCfg.words);
      baselineWordsRef.current = nextBase;
      setBaselineWords(nextBase);
      pendingWordInputsRef.current = EMPTY_PENDING_WORD_INPUTS;
      setPendingWordInputs(EMPTY_PENDING_WORD_INPUTS);
      onWordsDraftChange?.(null);
      notifyConfigUpdated('naming-rules');
      toast.success(
        '命名规则已保存',
        mergedPendingCount > 0
          ? `已自动合并输入框中未点击添加的 ${mergedPendingCount} 个词条`
          : undefined,
      );
    } catch (err) {
      toast.error('保存失败', err instanceof Error ? err.message : undefined);
    } finally {
      setSaving(false);
    }
  }, [baselineNfoFileMode, jav, nfoFileMode, onWordsDraftChange, pendingWordInputs, toast, words]);

  const handleResetWords = useCallback(async () => {
    setResetting(true);
    try {
      const resetRes = await api.resetWords();
      wordsRef.current = resetRes;
      setWordsState(resetRes);
      const nextBase = pickEditableWords(resetRes);
      baselineWordsRef.current = nextBase;
      setBaselineWords(nextBase);
      pendingWordInputsRef.current = EMPTY_PENDING_WORD_INPUTS;
      setPendingWordInputs(EMPTY_PENDING_WORD_INPUTS);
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
    isJavDirty,
    pendingWordCount,
    jav,
    setJav,
    nfoFileMode,
    setNfoFileMode,
    words,
    setWords,
    pendingWordInputs,
    setPendingWordInput,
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
  nfoFileMode: NfoFileMode;
  activeField: 'dir' | 'file';
  onActiveFieldChange: (field: 'dir' | 'file') => void;
  onChangeJav: (next: JavConfig) => void;
  onChangeNfoFileMode: (next: NfoFileMode) => void;
}

/** 左栏：日区命名模板 + 参数 + 开关（单个 .panel，对照原型 field-grid 左列） */
function NamingTemplatePanel({
  jav,
  nfoFileMode,
  activeField,
  onActiveFieldChange,
  onChangeJav,
  onChangeNfoFileMode,
}: NamingTemplateCardsProps) {
  const [customSuffixInput, setCustomSuffixInput] = useState('');
  const customSuffixes = jav.custom_suffix_tokens ?? [];

  const addCustomSuffixTokens = (raw: string) => {
    const incoming = raw
      .split(/[\n,，\s]+/)
      .map(normalizeCustomSuffixToken)
      .filter(Boolean);
    if (incoming.length === 0) return;
    const seen = new Set(customSuffixes.map((s) => s.toLowerCase()));
    const next = [...customSuffixes];
    for (const tok of incoming) {
      if (seen.has(tok.toLowerCase())) continue;
      seen.add(tok.toLowerCase());
      next.push(tok);
    }
    onChangeJav({ ...jav, custom_suffix_tokens: next });
  };

  const togglePresetSuffix = (preset: string) => {
    const exists = customSuffixes.some((s) => s.toLowerCase() === preset.toLowerCase());
    const next = exists
      ? customSuffixes.filter((s) => s.toLowerCase() !== preset.toLowerCase())
      : [...customSuffixes, preset];
    onChangeJav({ ...jav, custom_suffix_tokens: next });
  };

  return (
    <Panel
      title="日区命名模板"
      className="crystal-lens"
      actions={PRESET_TEMPLATES.map(([name, dir, file]) => {
        const isActive = jav.dir_template.trim() === dir;
        return (
          <button
            key={name}
            type="button"
            className={`btn btn-sm${isActive ? ' btn-primary' : ''}`}
            onClick={() =>
              onChangeJav({ ...jav, dir_template: dir, file_template: file })
            }
          >
            <Sparkles size={12} aria-hidden="true" />
            {name}
          </button>
        );
      })}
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
                aria-checked={Boolean(jav[key])}
                aria-label={label}
                onClick={() => onChangeJav({ ...jav, [key]: !jav[key] })}
              >
                <i />
              </button>
            </div>
          ))}
        </div>
        <div className="u-grid u-gap-2" data-testid="jav-custom-suffixes">
          <span className="t-label">自定义保留后缀（如 LTX）</span>
          <Cluster gap="2" aria-label="常用保留后缀快捷切换">
            {CUSTOM_SUFFIX_PRESETS.map((preset) => {
              const active = customSuffixes.some(
                (s) => s.toLowerCase() === preset.toLowerCase(),
              );
              return (
                <button
                  key={preset}
                  type="button"
                  className={`chip mono${active ? ' on' : ''}`}
                  aria-pressed={active}
                  onClick={() => togglePresetSuffix(preset)}
                >
                  -{preset}
                </button>
              );
            })}
          </Cluster>
          <div className="kk-input-row">
            <input
              id="jav-custom-suffix-input"
              type="text"
              value={customSuffixInput}
              onChange={(e) => setCustomSuffixInput(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === 'Enter') {
                  e.preventDefault();
                  addCustomSuffixTokens(customSuffixInput);
                  setCustomSuffixInput('');
                }
              }}
              placeholder="输入要保留的后缀词（支持逗号分隔，如 LTX, AI）"
              aria-label="自定义保留后缀"
              className="input mono u-w-full"
            />
            <Button
              size="sm"
              variant="secondary"
              disabled={!customSuffixInput.trim()}
              onClick={() => {
                addCustomSuffixTokens(customSuffixInput);
                setCustomSuffixInput('');
              }}
            >
              <Plus size={13} aria-hidden="true" />
              添加
            </Button>
          </div>
          {customSuffixes.length > 0 ? (
            <Cluster gap="2" aria-label="已启用自定义后缀">
              {customSuffixes.map((tok) => (
                <span key={tok} className="chip mono">
                  -{tok}
                  <button
                    type="button"
                    aria-label={`移除后缀 ${tok}`}
                    onClick={() =>
                      onChangeJav({
                        ...jav,
                        custom_suffix_tokens: customSuffixes.filter((s) => s !== tok),
                      })
                    }
                  >
                    <X size={11} aria-hidden="true" />
                  </button>
                </span>
              ))}
            </Cluster>
          ) : null}
          <span className="t-meta">
            整理重命名或规则测试时，若原文件名/目录名包含上述独立词元（不区分大小写），将自动保留对应后缀；在整理预览中手动输入如 SONE-666-C-4K-LTX 也会直接保留。
          </span>
        </div>
        <label htmlFor="jav-nfo-file-mode" className="u-grid u-gap-1">
          <span className="t-label">NFO 文件命名</span>
          <select
            id="jav-nfo-file-mode"
            className="input u-w-full"
            value={nfoFileMode}
            onChange={(e) => onChangeNfoFileMode(e.target.value as NfoFileMode)}
          >
            <option value="movie">movie.nfo（默认）</option>
            <option value="video">与视频文件同名（&lt;视频名&gt;.nfo）</option>
          </select>
          <span className="t-meta">
            单作品目录可选输出 movie.nfo 或与主视频同名的 .nfo；多作品同目录始终按视频同名拆分。
          </span>
        </label>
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
  nfoFileMode,
  previewCases,
}: {
  jav: JavConfig;
  nfoFileMode: NfoFileMode;
  previewCases: NamingPreviewCases | null;
}) {
  if (!previewCases) return null;
  const d = previewCases.dirParts.length;
  const nfoName = nfoFileMode === 'video' ? `${previewCases.fileC}.nfo` : 'movie.nfo';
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
    { depth: d, icon: <FileText size={14} />, text: nfoName, tag: <span className="badge">NFO</span> },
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
    <Panel title="Emby 目录预览" className="crystal-lens">
      <div
        className="emby-tree-card prism-code-panel"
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
  pendingWordInputs,
  onPendingWordInputChange,
  busy = false,
  onChangeWords,
  onOpenReset,
  onNavigate,
}: {
  words: WordsConfig;
  pendingWordInputs: PendingWordInputs;
  onPendingWordInputChange: (key: WordArrayKey, val: string) => void;
  busy?: boolean;
  onChangeWords: (next: WordsConfig) => void;
  onOpenReset: () => void;
  onNavigate?: (page: NavPage, subTab?: string) => void;
}) {
  const blockedSources = words.blocked_sources ?? [];
  return (
    <Panel
      title="国产标题去除词表"
      className="crystal-lens"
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
            inputValue={pendingWordInputs[key]}
            onInputChange={(val) => onPendingWordInputChange(key, val)}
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
  onJavDirtyChange?: (dirty: boolean) => void;
  onPendingWordCountChange?: (count: number) => void;
  onNavigate?: (page: NavPage, subTab?: string) => boolean | void;
  registerDirtyGuard?: RegisterDirtyGuard;
}

export function NamingRulesTab({
  draftWords,
  onWordsDraftChange,
  onJavDirtyChange,
  onPendingWordCountChange,
  onNavigate,
  registerDirtyGuard,
}: NamingRulesTabProps = {}) {
  const toast = useToast();
  const rules = useNamingRules(
    draftWords,
    onWordsDraftChange,
    registerDirtyGuard,
    onJavDirtyChange,
    onPendingWordCountChange,
  );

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
          nfoFileMode={rules.nfoFileMode}
          activeField={rules.activeField}
          onActiveFieldChange={rules.setActiveField}
          onChangeJav={rules.setJav}
          onChangeNfoFileMode={rules.setNfoFileMode}
        />
        <div className="stack">
          <NamingPreviewPanel
            jav={rules.jav}
            nfoFileMode={rules.nfoFileMode}
            previewCases={rules.previewCases}
          />
          <WordsLibraryPanel
            words={rules.words}
            pendingWordInputs={rules.pendingWordInputs}
            onPendingWordInputChange={rules.setPendingWordInput}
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
          <Button
            variant="secondary"
            onClick={() => {
              const switched = onNavigate('rules', 'replay');
              if (
                switched !== false &&
                !onPendingWordCountChange &&
                rules.pendingWordCount > 0
              ) {
                toast.info(
                  `已将输入框中 ${rules.pendingWordCount} 个未提交词条纳入回放草稿`,
                );
              }
            }}
          >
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

      <FloatingSaveBar
        open={rules.isDirty}
        label="命名规则或词表有未保存更改"
        ariaLabel="命名规则未保存更改"
      >
        <Button
          size="sm"
          variant="secondary"
          disabled={rules.saving}
          onClick={() => void rules.loadRulesAndWords(true)}
        >
          <RotateCcw size={14} aria-hidden="true" />
          放弃修改
        </Button>
        <Button
          size="sm"
          variant="primary"
          loading={rules.saving}
          onClick={() => void rules.handleSave()}
        >
          <Save size={14} aria-hidden="true" />
          保存规则
        </Button>
      </FloatingSaveBar>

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
  inputValue,
  onInputChange,
  onChange,
}: {
  title: string;
  items: string[];
  inputValue: string;
  onInputChange: (val: string) => void;
  onChange: (next: string[]) => void;
}) {
  const pendingTokens = useMemo(() => parseWordTokens(inputValue), [inputValue]);
  const newPendingCount = useMemo(() => {
    if (pendingTokens.length === 0) return 0;
    const existing = new Set(items);
    const uniqueNew = new Set<string>();
    for (const token of pendingTokens) {
      if (!existing.has(token)) uniqueNew.add(token);
    }
    return uniqueNew.size;
  }, [items, pendingTokens]);

  const addWords = () => {
    if (pendingTokens.length === 0) return;
    onChange(Array.from(new Set([...items, ...pendingTokens])));
    onInputChange('');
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
          value={inputValue}
          onChange={(e) => onInputChange(e.target.value)}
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
      {newPendingCount > 0 ? (
        <span className="t-meta u-warn">
          输入框中有 {newPendingCount} 个未添加词条（可点「添加」，直接点「保存」或切换「队列回放」时也会自动纳入）
        </span>
      ) : null}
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
