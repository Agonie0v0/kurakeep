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
  FolderTree,
  Image as ImageIcon,
  Plus,
  RotateCcw,
  Save,
  SlidersHorizontal,
  Sparkles,
  Subtitles,
  Tags,
  X,
} from 'lucide-react';
import { useToast } from '../../components/Toast';
import {
  Badge,
  Button,
  ConfirmDialog,
  IconChip,
  SectionCard,
  SettingGroup,
  Skeleton,
  Toggle,
} from '../../components/ui';
import { api } from '../../lib/api';
import type { JavConfig, WordsConfig } from '../../types/api';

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

const WORD_LISTS: ReadonlyArray<{ key: keyof WordsConfig; title: string }> = [
  { key: 'ad_words', title: '广告引流词' },
  { key: 'tech_tokens', title: '技术规格词' },
  { key: 'bracket_hints', title: '括号丢弃词' },
];

export interface NamingPreviewCases {
  dir: string;
  dirParts: string[];
  fileC: string;
  fileU: string;
  fileUC: string;
}

export interface NamingRulesController {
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

function renderDirTree(dirs: string[], leaves: ReactNode): ReactNode {
  const [head, ...rest] = dirs;
  if (!head) return leaves;
  const isLeafDir = rest.length === 0;
  return (
    <>
      <div className="emby-tree-node">
        {isLeafDir ? (
          <FolderOpen size={15} aria-hidden="true" />
        ) : (
          <Folder size={15} aria-hidden="true" />
        )}
        <strong className="kk-mono kk-truncate">{head}/</strong>
      </div>
      <div className="emby-tree-indent">
        {isLeafDir ? leaves : renderDirTree(rest, leaves)}
      </div>
    </>
  );
}

export function useNamingRules(): NamingRulesController {
  const toast = useToast();
  const [loading, setLoading] = useState(true);
  const [jav, setJav] = useState<JavConfig | null>(null);
  const [words, setWords] = useState<WordsConfig | null>(null);
  const [activeField, setActiveField] = useState<'dir' | 'file'>('dir');
  const [saving, setSaving] = useState(false);
  const [resetting, setResetting] = useState(false);
  const [confirmResetOpen, setConfirmResetOpen] = useState(false);

  const loadRulesAndWords = useCallback(async () => {
    setLoading(true);
    try {
      const [cfg, w] = await Promise.all([api.getConfig(), api.getWords()]);
      setJav(cfg.jav);
      setWords(w);
    } catch (err) {
      toast.error('加载规则失败', err instanceof Error ? err.message : undefined);
    } finally {
      setLoading(false);
    }
  }, [toast]);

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

export interface NamingTemplateCardsProps {
  loading?: boolean;
  jav: JavConfig | null;
  activeField: 'dir' | 'file';
  onActiveFieldChange: (field: 'dir' | 'file') => void;
  onChangeJav: (next: JavConfig) => void;
}

export function NamingTemplateCards({
  loading = false,
  jav,
  activeField,
  onActiveFieldChange,
  onChangeJav,
}: NamingTemplateCardsProps) {
  if (loading || !jav) {
    return (
      <>
        <Skeleton style={{ height: 220 }} />
        <Skeleton style={{ height: 220 }} />
      </>
    );
  }

  return (
    <>
      <SectionCard
        title={
          <span className="kk-bar-group">
            <IconChip icon={<FileCode2 size={15} />} tone="brand" size="sm" />
            <span>日区命名模板</span>
          </span>
        }
        actions={
          <div className="kk-bar-group">
            {PRESET_TEMPLATES.map(([name, dir, file]) => (
              <Button
                key={name}
                size="xs"
                variant="secondary"
                onClick={() =>
                  onChangeJav({ ...jav, dir_template: dir, file_template: file })
                }
              >
                <Sparkles size={12} aria-hidden="true" />
                {name}
              </Button>
            ))}
          </div>
        }
      >
        <div className="kk-stack">
          <div className="settings-bento-grid" style={{ padding: 0 }}>
            {(
              [
                ['dir', 'dir_template', '目录模板', 'jav-dir-tpl'],
                ['file', 'file_template', '文件名模板', 'jav-file-tpl'],
              ] as const
            ).map(([field, key, label, id]) => (
              <div key={key} className="settings-field">
                <label htmlFor={id} className="settings-field-label">
                  {label}
                </label>
                <input
                  id={id}
                  type="text"
                  value={jav[key]}
                  onFocus={() => onActiveFieldChange(field)}
                  onChange={(e) =>
                    onChangeJav({ ...jav, [key]: e.target.value })
                  }
                  className="kk-input kk-mono"
                />
              </div>
            ))}
          </div>

          <div className="rule-token-list" aria-label="插入变量">
            <Badge variant="brand">
              {activeField === 'dir' ? '目录' : '文件名'}
            </Badge>
            {TEMPLATE_TOKENS.map(([token, label]) => (
              <button
                key={token}
                type="button"
                className="rule-token-btn"
                onClick={() =>
                  onChangeJav(
                    activeField === 'dir'
                      ? { ...jav, dir_template: `${jav.dir_template}${token}` }
                      : {
                          ...jav,
                          file_template: `${jav.file_template}${token}`,
                        },
                  )
                }
              >
                <code className="kk-mono">{token}</code>{' '}
                <span className="muted">{label}</span>
              </button>
            ))}
          </div>
        </div>
      </SectionCard>

      <SettingGroup
        title="命名参数与后缀"
        icon={<SlidersHorizontal size={15} />}
        tone="violet"
        data-testid="naming-params-group"
      >
        <div className="settings-bento-grid">
          {PARAM_FIELDS.map((f) => (
            <div key={f.key} className="settings-field">
              <label htmlFor={f.id} className="settings-field-label">
                {f.label}
              </label>
              {f.kind === 'number' ? (
                <div className="settings-unit-wrap">
                  <input
                    id={f.id}
                    type="number"
                    min={f.min}
                    max={f.max}
                    value={jav[f.key]}
                    onChange={(e) =>
                      onChangeJav({
                        ...jav,
                        [f.key]: Math.max(
                          f.min,
                          Number(e.target.value) || f.fallback,
                        ),
                      })
                    }
                    className="kk-input tabular-nums"
                  />
                  <span className="settings-unit-suffix">{f.unit}</span>
                </div>
              ) : (
                <input
                  id={f.id}
                  type="text"
                  value={jav[f.key]}
                  onChange={(e) =>
                    onChangeJav({ ...jav, [f.key]: e.target.value })
                  }
                  className="kk-input"
                />
              )}
            </div>
          ))}
        </div>

        <div className="settings-bento-grid">
          {TOGGLE_FIELDS.map(([key, label]) => (
            <div key={key} className="settings-switch-card">
              <Toggle
                checked={jav[key]}
                label={label}
                ariaLabel={label}
                onChange={(v) => onChangeJav({ ...jav, [key]: v })}
              />
            </div>
          ))}
        </div>
      </SettingGroup>
    </>
  );
}

export interface NamingPreviewCardProps {
  loading?: boolean;
  jav: JavConfig | null;
  previewCases: NamingPreviewCases | null;
}

export function NamingPreviewCard({
  loading = false,
  jav,
  previewCases,
}: NamingPreviewCardProps) {
  if (loading || !jav) {
    return <Skeleton style={{ height: 200 }} />;
  }
  if (!previewCases) return null;

  return (
    <SectionCard
      title={
        <span className="kk-bar-group">
          <IconChip icon={<FolderTree size={15} />} tone="ok" size="sm" />
          <span>Emby 目录预览</span>
        </span>
      }
    >
      <div className="emby-tree-card" data-testid="emby-tree-preview">
        {renderDirTree(
          previewCases.dirParts,
          <>
            <div className="emby-tree-node">
              <Film size={14} aria-hidden="true" />
              <code className="kk-mono kk-truncate">
                {previewCases.fileC}.mp4
              </code>
              <Badge variant="ok">中字</Badge>
            </div>

            <div className="emby-tree-node">
              <Film size={14} aria-hidden="true" />
              <code className="kk-mono kk-truncate">
                {previewCases.fileU}.mp4
              </code>
              <Badge variant="warn">无码</Badge>
            </div>

            <div className="emby-tree-node">
              <Film size={14} aria-hidden="true" />
              <code className="kk-mono kk-truncate">
                {previewCases.fileUC}.mp4
              </code>
              <Badge variant="coral">无码+中字</Badge>
            </div>

            <div className="emby-tree-node">
              <FileCode2 size={14} aria-hidden="true" />
              <code className="kk-mono kk-truncate">
                {previewCases.fileC}.strm
              </code>
              <Badge variant="brand">STRM</Badge>
            </div>

            <div className="emby-tree-node">
              <ImageIcon size={14} aria-hidden="true" />
              <code className="kk-mono">fanart.jpg</code>
              <Badge variant="neutral">海报</Badge>
            </div>

            {jav.keep_subtitles ? (
              <div className="emby-tree-node">
                <Subtitles size={14} aria-hidden="true" />
                <code className="kk-mono kk-truncate">
                  {previewCases.fileC}.zh.srt
                </code>
                <Badge variant="info">字幕</Badge>
              </div>
            ) : null}
          </>,
        )}
      </div>
    </SectionCard>
  );
}

export interface WordsLibraryCardProps {
  loading?: boolean;
  words: WordsConfig | null;
  busy?: boolean;
  onChangeWords: (next: WordsConfig) => void;
  onOpenReset: () => void;
}

export function WordsLibraryCard({
  loading = false,
  words,
  busy = false,
  onChangeWords,
  onOpenReset,
}: WordsLibraryCardProps) {
  if (loading || !words) {
    return <Skeleton style={{ height: 240 }} />;
  }

  return (
    <SectionCard
      title={
        <span className="kk-bar-group">
          <IconChip icon={<Tags size={15} />} tone="warn" size="sm" />
          <span>国产去广告词库</span>
        </span>
      }
      actions={
        <Button
          size="xs"
          variant="secondary"
          disabled={busy}
          onClick={onOpenReset}
        >
          <RotateCcw size={13} aria-hidden="true" />
          恢复默认
        </Button>
      }
    >
      <div className="kk-stack" data-testid="words-editors">
        {WORD_LISTS.map(({ key, title }) => (
          <WordListEditor
            key={key}
            title={title}
            items={words[key]}
            onChange={(next) => onChangeWords({ ...words, [key]: next })}
          />
        ))}
      </div>
    </SectionCard>
  );
}

export interface NamingSaveBarProps {
  visible?: boolean;
  saving: boolean;
  disabled?: boolean;
  onDiscard: () => void;
  onSave: () => void;
}

export function NamingSaveBar({
  visible = true,
  saving,
  disabled = false,
  onDiscard,
  onSave,
}: NamingSaveBarProps) {
  if (!visible) return null;

  return (
    <div className="kk-bar" data-testid="rules-save-bar">
      <div className="kk-bar-spacer" />
      <div className="kk-bar-group">
        <Button
          size="sm"
          variant="secondary"
          disabled={saving || disabled}
          onClick={onDiscard}
        >
          <RotateCcw size={14} aria-hidden="true" />
          放弃修改
        </Button>
        <Button
          size="sm"
          variant="primary"
          loading={saving}
          disabled={disabled}
          onClick={onSave}
        >
          <Save size={14} aria-hidden="true" />
          保存
        </Button>
      </div>
    </div>
  );
}

export interface NamingResetDialogProps {
  open: boolean;
  resetting: boolean;
  onCancel: () => void;
  onConfirm: () => void;
}

export function NamingResetDialog({
  open,
  resetting,
  onCancel,
  onConfirm,
}: NamingResetDialogProps) {
  return (
    <ConfirmDialog
      open={open}
      title="恢复默认国产三词库"
      description="确定将广告引流词、技术规格词与括号丢弃词重置为默认值？"
      tone="warning"
      confirmLabel="恢复默认"
      busyLabel="正在恢复…"
      busy={resetting}
      onCancel={onCancel}
      onConfirm={onConfirm}
    />
  );
}

export function NamingRulesTab() {
  const rules = useNamingRules();

  if (rules.loading || !rules.jav || !rules.words) {
    return (
      <div className="kk-split-2">
        <Skeleton style={{ height: 320 }} />
        <Skeleton style={{ height: 320 }} />
      </div>
    );
  }

  return (
    <>
      <div
        className="kk-split-2"
        role="tabpanel"
        id="sandbox-rules-panel-rules"
        aria-labelledby="sandbox-rules-tab-rules"
        data-testid="rules-split"
      >
        <div className="kk-stack">
          <NamingTemplateCards
            jav={rules.jav}
            activeField={rules.activeField}
            onActiveFieldChange={rules.setActiveField}
            onChangeJav={rules.setJav}
          />
        </div>

        <div className="kk-stack">
          <NamingPreviewCard
            jav={rules.jav}
            previewCases={rules.previewCases}
          />
          <WordsLibraryCard
            words={rules.words}
            busy={rules.saving || rules.resetting}
            onChangeWords={rules.setWords}
            onOpenReset={() => rules.setConfirmResetOpen(true)}
          />
          <NamingSaveBar
            saving={rules.saving}
            onDiscard={() => void rules.loadRulesAndWords()}
            onSave={() => void rules.handleSave()}
          />
        </div>
      </div>

      <NamingResetDialog
        open={rules.confirmResetOpen}
        resetting={rules.resetting}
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
    <div className="kk-card-subtle kk-section-body kk-stack">
      <div className="kk-bar">
        <strong>{title}</strong>
        <Badge variant="neutral" className="tabular-nums">
          {items.length} 词
        </Badge>
      </div>
      <div className="kk-input-row">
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
          className="kk-input"
        />
        <Button size="xs" variant="secondary" onClick={addWords}>
          <Plus size={13} aria-hidden="true" />
          添加
        </Button>
      </div>
      <div className="rule-chip-list">
        {items.map((word) => (
          <span key={word} className="rule-chip">
            <span>{word}</span>
            <button
              type="button"
              onClick={() => onChange(items.filter((w) => w !== word))}
              aria-label={`删除 ${word}`}
              className="rule-chip-remove"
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
