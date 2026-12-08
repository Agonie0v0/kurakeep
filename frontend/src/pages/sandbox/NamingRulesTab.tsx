import { useCallback, useEffect, useMemo, useState } from 'react';
import { Plus, RotateCcw, Save, Sparkles, X } from 'lucide-react';
import { useToast } from '../../components/Toast';
import {
  Badge, Button, ConfirmDialog, SectionCard, SettingGroup, SettingRow, Skeleton, Toggle,
} from '../../components/ui';
import { api } from '../../lib/api';
import type { JavConfig, WordsConfig } from '../../types/api';

const TEMPLATE_TOKENS = [
  ['{actor}', '主演员'], ['{actors}', '全演员'], ['{number}', '番号'],
  ['{title}', '标题'], ['{year}', '年份'], ['{date}', '日期'],
  ['{studio}', '片商'], ['{maker}', '制作商'], ['{series}', '系列'],
  ['{suffix}', '后缀'], ['{part}', '分片'],
] as const;

const PRESET_TEMPLATES = [
  ['演员分层', '{actor}/{number} {title}', '{number}{suffix}{part}'],
  ['年份片商', '{year}/{studio}/{number} {title}', '{number}{suffix}{part}'],
  ['独立番号', '{number}/{number} {title}', '{number}{suffix}{part}'],
] as const;

const PARAM_FIELDS = [
  { kind: 'number', key: 'max_actors', label: '最大演员数', id: 'jav-max-actors', min: 1, max: 20, fallback: 1 },
  { kind: 'text', key: 'multi_actor_label', label: '多人合演占位', id: 'jav-multi-actor' },
  { kind: 'text', key: 'unknown_actor_label', label: '无演员兜底', id: 'jav-unknown-actor' },
  { kind: 'number', key: 'max_title_len', label: '片名截断长度', id: 'jav-max-title', min: 10, max: 200, fallback: 60 },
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

function renderPreview(
  tpl: string,
  jav: JavConfig,
  opts: { hasChinese: boolean; isUncensored: boolean; hasPart: boolean },
): string {
  const title = '完全主观视角绝美演绎 4K高码珍藏版'.slice(0, Math.max(10, jav.max_title_len || 60));
  const wantC = jav.keep_chinese_suffix && opts.hasChinese;
  const wantU = jav.keep_uncensored_suffix && opts.isUncensored;
  const suffix = wantU && wantC ? '-UC' : wantU ? '-U' : wantC ? '-C' : '';
  const part = opts.hasPart && jav.keep_multi_parts ? '-CD1' : '';
  const map: Record<string, string> = {
    '{actor}': '三上悠亚', '{actors}': '三上悠亚', '{number}': 'SSIS-816',
    '{title}': title, '{year}': '2023', '{date}': '2023-08-22',
    '{studio}': 'S1', '{maker}': 'S1 NO.1 STYLE', '{series}': '极上画质',
    '{suffix}': suffix, '{part}': part,
  };
  let out = tpl;
  for (const [k, v] of Object.entries(map)) out = out.split(k).join(v);
  return out.replace(/[\\:*?"<>|]/g, '').replace(/\s{2,}/g, ' ').trim();
}

export function NamingRulesTab() {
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

  useEffect(() => { void loadRulesAndWords(); }, [loadRulesAndWords]);

  const previewCases = useMemo(() => {
    if (!jav) return null;
    return {
      dir: renderPreview(jav.dir_template, jav, { hasChinese: true, isUncensored: false, hasPart: false }),
      fileC: renderPreview(jav.file_template, jav, { hasChinese: true, isUncensored: false, hasPart: true }),
      fileU: renderPreview(jav.file_template, jav, { hasChinese: false, isUncensored: true, hasPart: false }),
      fileUC: renderPreview(jav.file_template, jav, { hasChinese: true, isUncensored: true, hasPart: true }),
    };
  }, [jav]);

  const handleSave = async () => {
    if (!jav || !words) return;
    setSaving(true);
    try {
      const [updatedCfg, updatedWords] = await Promise.all([api.updateConfig({ jav }), api.updateWords(words)]);
      setJav(updatedCfg.jav);
      setWords(updatedWords);
      toast.success('命名模板与词库已保存');
    } catch (err) {
      toast.error('保存失败', err instanceof Error ? err.message : undefined);
    } finally {
      setSaving(false);
    }
  };

  const handleResetWords = async () => {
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
  };

  if (loading || !jav || !words) {
    return (
      <div className="kk-split-2">
        <Skeleton style={{ height: 320 }} /><Skeleton style={{ height: 320 }} />
      </div>
    );
  }

  return (
    <>
      <div className="kk-split-2" role="tabpanel" id="sandbox-rules-panel-rules" aria-labelledby="sandbox-rules-tab-rules" data-testid="rules-split">
        <div className="kk-stack">
          <SectionCard
            title="日区命名模板"
            actions={
              <div className="kk-bar-group">
                {PRESET_TEMPLATES.map(([name, dir, file]) => (
                  <Button key={name} size="xs" variant="secondary" onClick={() => setJav({ ...jav, dir_template: dir, file_template: file })}>
                    <Sparkles size={12} aria-hidden="true" />{name}
                  </Button>
                ))}
              </div>
            }
          >
            <div className="kk-stack">
              {([['dir', 'dir_template', '目录模板', 'jav-dir-tpl'], ['file', 'file_template', '文件名模板', 'jav-file-tpl']] as const).map(([field, key, label, id]) => (
                <div key={key} className="kk-field">
                  <label htmlFor={id} className="kk-field-label">{label}</label>
                  <input id={id} type="text" value={jav[key]} onFocus={() => setActiveField(field)} onChange={(e) => setJav({ ...jav, [key]: e.target.value })} className="kk-input kk-mono" />
                </div>
              ))}
              <div className="rule-token-list" aria-label="插入变量">
                <Badge variant="brand">{activeField === 'dir' ? '目录' : '文件名'}</Badge>
                {TEMPLATE_TOKENS.map(([token, label]) => (
                  <button
                    key={token}
                    type="button"
                    className="rule-token-btn"
                    onClick={() => setJav(activeField === 'dir' ? { ...jav, dir_template: `${jav.dir_template}${token}` } : { ...jav, file_template: `${jav.file_template}${token}` })}
                  >
                    <code className="kk-mono">{token}</code> <span className="muted">{label}</span>
                  </button>
                ))}
              </div>
            </div>
          </SectionCard>

          <SettingGroup title="命名参数与后缀" data-testid="naming-params-group">
            {PARAM_FIELDS.map((f) => (
              <SettingRow
                key={f.key}
                label={f.label}
                htmlFor={f.id}
                control={
                  f.kind === 'number' ? (
                    <input
                      id={f.id}
                      type="number"
                      min={f.min}
                      max={f.max}
                      value={jav[f.key]}
                      onChange={(e) => setJav({ ...jav, [f.key]: Math.max(f.min, Number(e.target.value) || f.fallback) })}
                      className="kk-input kk-inline-input tabular-nums"
                    />
                  ) : (
                    <input
                      id={f.id}
                      type="text"
                      value={jav[f.key]}
                      onChange={(e) => setJav({ ...jav, [f.key]: e.target.value })}
                      className="kk-input kk-inline-input"
                    />
                  )
                }
              />
            ))}
            {TOGGLE_FIELDS.map(([key, label]) => (
              <SettingRow key={key} label={label} control={<Toggle checked={jav[key]} ariaLabel={label} onChange={(v) => setJav({ ...jav, [key]: v })} />} />
            ))}
          </SettingGroup>
        </div>

        <div className="kk-stack">
          {previewCases ? (
            <SectionCard title="Emby 实时预览">
              <div className="template-preview-box kk-stack">
                <div><strong>目录：</strong><span className="kk-mono">{previewCases.dir}/</span></div>
                <div className="kk-bar-group">
                  <Badge variant="ok">中字</Badge><code>{previewCases.fileC}.mp4</code>
                  <Badge variant="brand">无码</Badge><code>{previewCases.fileU}.mp4</code>
                  <Badge variant="coral">无码+中字</Badge><code>{previewCases.fileUC}.mp4</code>
                </div>
              </div>
            </SectionCard>
          ) : null}

          <SectionCard
            title="国产去广告词库"
            actions={
              <Button size="xs" variant="secondary" disabled={saving || resetting} onClick={() => setConfirmResetOpen(true)}>
                <RotateCcw size={13} aria-hidden="true" />恢复默认
              </Button>
            }
          >
            <div className="kk-stack" data-testid="words-editors">
              {WORD_LISTS.map(({ key, title }) => (
                <WordListEditor key={key} title={title} items={words[key]} onChange={(next) => setWords({ ...words, [key]: next })} />
              ))}
            </div>
          </SectionCard>

          <div className="kk-bar" data-testid="rules-save-bar">
            <div className="kk-bar-spacer" />
            <div className="kk-bar-group">
              <Button size="sm" variant="secondary" disabled={saving} onClick={() => void loadRulesAndWords()}>
                <RotateCcw size={14} aria-hidden="true" />放弃修改
              </Button>
              <Button size="sm" variant="primary" loading={saving} onClick={() => void handleSave()}>
                <Save size={14} aria-hidden="true" />保存
              </Button>
            </div>
          </div>
        </div>
      </div>

      <ConfirmDialog
        open={confirmResetOpen}
        title="恢复默认国产三词库"
        description="确定将广告引流词、技术规格词与括号丢弃词重置为默认值？"
        tone="warning"
        confirmLabel="恢复默认"
        busyLabel="正在恢复…"
        busy={resetting}
        onCancel={() => setConfirmResetOpen(false)}
        onConfirm={() => void handleResetWords()}
      />
    </>
  );
}

function WordListEditor({ title, items, onChange }: { title: string; items: string[]; onChange: (next: string[]) => void }) {
  const [input, setInput] = useState('');

  const addWords = () => {
    const tokens = input.split(/[\n,，]+/).map((s) => s.trim()).filter(Boolean);
    if (tokens.length === 0) return;
    onChange(Array.from(new Set([...items, ...tokens])));
    setInput('');
  };

  return (
    <div className="kk-card-subtle kk-section-body kk-stack">
      <div className="kk-bar">
        <strong>{title}</strong>
        <Badge variant="neutral" className="tabular-nums">{items.length} 词</Badge>
      </div>
      <div className="kk-input-row">
        <input
          type="text"
          value={input}
          onChange={(e) => setInput(e.target.value)}
          onKeyDown={(e) => { if (e.key === 'Enter') { e.preventDefault(); addWords(); } }}
          placeholder="输入词条，逗号分隔..."
          aria-label={title}
          className="kk-input"
        />
        <Button size="xs" variant="secondary" onClick={addWords}>
          <Plus size={13} aria-hidden="true" />添加
        </Button>
      </div>
      <div className="rule-chip-list">
        {items.map((word) => (
          <span key={word} className="rule-chip">
            <span>{word}</span>
            <button type="button" onClick={() => onChange(items.filter((w) => w !== word))} aria-label={`删除 ${word}`} className="rule-chip-remove">
              <X size={11} aria-hidden="true" />
            </button>
          </span>
        ))}
      </div>
    </div>
  );
}
