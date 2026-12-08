import { useCallback, useEffect, useMemo, useState } from 'react';
import {
  ArrowRight,
  FlaskConical,
  Play,
  Plus,
  RotateCcw,
  Save,
  SlidersHorizontal,
  Sparkles,
  Trash2,
  X,
} from 'lucide-react';
import { useToast } from '../components/Toast';
import { WorkspaceTabs } from '../components/WorkspaceTabs';
import {
  Badge,
  Button,
  ConfirmDialog,
  EmptyState,
  SectionCard,
  Skeleton,
  Toggle,
} from '../components/ui';
import { api } from '../lib/api';
import type {
  JavConfig,
  RouteMode,
  SandboxResultItem,
  WordsConfig,
} from '../types/api';

export type SandboxRulesTab = 'sandbox' | 'rules';

export interface SandboxRulesPageProps {
  initialTab?: SandboxRulesTab;
}

const PAGE_TABS = [
  ['sandbox', '刮削与洗名沙盒', FlaskConical],
  ['rules', '命名模板与词库', SlidersHorizontal],
] as const;

const SAMPLE_INPUTS = [
  'hhd800.com@SSIS-816-C.mp4',
  '[ThZu.Cc]IPZZ-123-UC_CD1.mkv',
  'FC2-PPV-3456789 无码流出 1080p.mp4',
  '200GANA-2890 中文字幕.mp4',
  '[91porn.com][最新地址 收藏不迷路] 2025-02-14 深圳约拍实录 1080p x265.mp4',
  '【威尼斯人 永久发布页】探花精选 2024-11-20 酒店日常 4K.mkv',
  'HEYZO-3120-A.mp4',
  'HEYZO-3120-B.mp4',
].join('\n');

const QUICK_CHIPS: ReadonlyArray<{ label: string; value: string; replace?: boolean }> = [
  { label: '全部典型样本', value: SAMPLE_INPUTS, replace: true },
  { label: '日区中字 SSIS-816-C', value: 'hhd800.com@SSIS-816-C.mp4' },
  { label: '无码+中字分片 IPZZ-123-UC_CD1', value: '[ThZu.Cc]IPZZ-123-UC_CD1.mkv' },
  { label: '纯无码 FC2-PPV', value: 'FC2-PPV-3456789 无码流出 1080p.mp4' },
  {
    label: '国产去广告洗名',
    value: '[91porn.com][最新地址 收藏不迷路] 2025-02-14 深圳约拍实录 1080p x265.mp4',
  },
];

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
] as const;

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
] as const;

function computeSampleSuffix(
  jav: JavConfig,
  hasChinese: boolean,
  isUncensored: boolean,
): string {
  const wantC = jav.keep_chinese_suffix && hasChinese;
  const wantU = jav.keep_uncensored_suffix && isUncensored;
  if (wantU && wantC) return '-UC';
  if (wantU) return '-U';
  if (wantC) return '-C';
  return '';
}

function renderTemplatePreview(
  tpl: string,
  jav: JavConfig,
  sampleActors: string[],
  options: { hasChinese: boolean; isUncensored: boolean; hasPart: boolean },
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

  const suffix = computeSampleSuffix(jav, options.hasChinese, options.isUncensored);
  const part = options.hasPart && jav.keep_multi_parts ? '-CD1' : '';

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

export function SandboxRulesPage({
  initialTab = 'sandbox',
}: SandboxRulesPageProps) {
  const toast = useToast();
  const [activeTab, setActiveTab] = useState<SandboxRulesTab>(initialTab);

  useEffect(() => {
    setActiveTab(initialTab);
  }, [initialTab]);

  // Sandbox state
  const [rawInputs, setRawInputs] = useState(SAMPLE_INPUTS);
  const [routeMode, setRouteMode] = useState<RouteMode>('mixed');
  const [liveScrape, setLiveScrape] = useState(false);
  const [running, setRunning] = useState(false);
  const [results, setResults] = useState<SandboxResultItem[]>([]);

  // Rules & Words state
  const [loadingRules, setLoadingRules] = useState(true);
  const [jav, setJav] = useState<JavConfig | null>(null);
  const [words, setWords] = useState<WordsConfig | null>(null);
  const [activeTemplateField, setActiveTemplateField] = useState<'dir' | 'file'>('dir');
  const [savingAll, setSavingAll] = useState(false);
  const [resettingWords, setResettingWords] = useState(false);
  const [confirmResetOpen, setConfirmResetOpen] = useState(false);

  const loadRulesAndWords = useCallback(async () => {
    setLoadingRules(true);
    try {
      const [cfg, w] = await Promise.all([api.getConfig(), api.getWords()]);
      setJav(cfg.jav);
      setWords(w);
    } catch (err) {
      toast.error(
        '加载规则与词库失败',
        err instanceof Error ? err.message : undefined,
      );
    } finally {
      setLoadingRules(false);
    }
  }, [toast]);

  useEffect(() => {
    void loadRulesAndWords();
  }, [loadRulesAndWords]);

  const handleRunSandbox = async () => {
    const inputs = rawInputs
      .split(/\r?\n/)
      .map((s) => s.trim())
      .filter(Boolean);
    if (inputs.length === 0) {
      toast.warning('请先输入至少一行测试路径或文件名');
      return;
    }
    setRunning(true);
    try {
      const res = await api.testSandbox({
        inputs,
        route_mode: routeMode,
        live_scrape: liveScrape,
      });
      setResults(Array.isArray(res.results) ? res.results : []);
      toast.success(
        '沙盒测试完成',
        `共解析 ${res.results?.length ?? 0} 条输入`,
      );
    } catch (err) {
      toast.error('沙盒测试失败', err instanceof Error ? err.message : undefined);
    } finally {
      setRunning(false);
    }
  };

  const applyChip = (chip: (typeof QUICK_CHIPS)[number]) => {
    if (chip.replace) {
      setRawInputs(chip.value);
      return;
    }
    setRawInputs((prev) => {
      const lines = prev
        .split(/\r?\n/)
        .map((s) => s.trim())
        .filter(Boolean);
      if (lines.includes(chip.value)) return prev;
      return [...lines, chip.value].join('\n');
    });
  };

  const previewCases = useMemo(() => {
    if (!jav) return null;
    const dir = renderTemplatePreview(jav.dir_template, jav, ['三上悠亚'], {
      hasChinese: true,
      isUncensored: false,
      hasPart: false,
    });
    const fileC = renderTemplatePreview(jav.file_template, jav, ['三上悠亚'], {
      hasChinese: true,
      isUncensored: false,
      hasPart: true,
    });
    const fileU = renderTemplatePreview(jav.file_template, jav, ['三上悠亚'], {
      hasChinese: false,
      isUncensored: true,
      hasPart: false,
    });
    const fileUC = renderTemplatePreview(jav.file_template, jav, ['三上悠亚'], {
      hasChinese: true,
      isUncensored: true,
      hasPart: true,
    });
    return { dir, fileC, fileU, fileUC };
  }, [jav]);

  const insertToken = (token: string) => {
    if (!jav) return;
    if (activeTemplateField === 'dir') {
      setJav({ ...jav, dir_template: `${jav.dir_template}${token}` });
    } else {
      setJav({ ...jav, file_template: `${jav.file_template}${token}` });
    }
  };

  const handleSaveRulesAndWords = async () => {
    if (!jav || !words) return;
    setSavingAll(true);
    try {
      const [updatedCfg, updatedWords] = await Promise.all([
        api.updateConfig({ jav }),
        api.updateWords(words),
      ]);
      setJav(updatedCfg.jav);
      setWords(updatedWords);
      toast.success('命名模板与国产词库已保存');
    } catch (err) {
      toast.error(
        '保存规则或词库失败',
        err instanceof Error ? err.message : undefined,
      );
    } finally {
      setSavingAll(false);
    }
  };

  const handleResetWords = async () => {
    setResettingWords(true);
    try {
      const reset = await api.resetWords();
      setWords(reset);
      setConfirmResetOpen(false);
      toast.success('已恢复默认国产三词库');
    } catch (err) {
      toast.error(
        '恢复默认词库失败',
        err instanceof Error ? err.message : undefined,
      );
    } finally {
      setResettingWords(false);
    }
  };

  return (
    <div className="view kk-stack">
      <div className="kk-page-head" style={{ marginBottom: 0 }}>
        <div>
          <h1 className="kk-page-title">规则与沙盒</h1>
          <p className="kk-page-sub">
            离线/联机验证番号与洗名规则，可视化配置日区命名模板与国产去广告三词库
          </p>
        </div>

        <WorkspaceTabs
          id="sandbox-rules"
          label="规则与沙盒视图"
          tabs={PAGE_TABS}
          active={activeTab}
          change={(tab) => setActiveTab(tab)}
        />
      </div>

      {activeTab === 'sandbox' ? (
        <div
          className="sandbox-grid"
          role="tabpanel"
          id="sandbox-rules-panel-sandbox"
          aria-labelledby="sandbox-rules-tab-sandbox"
        >
          <SectionCard
            title="测试输入与参数"
            subtitle="每行输入一个待测路径或文件名（不修改云盘文件）"
          >
            <div className="kk-stack" style={{ gap: 14 }}>
              <div className="kk-field">
                <div
                  style={{
                    display: 'flex',
                    alignItems: 'center',
                    justifyContent: 'space-between',
                    gap: 8,
                    flexWrap: 'wrap',
                  }}
                >
                  <label htmlFor="sandbox-inputs" className="kk-field-label">
                    待测试列表（按行分隔）
                  </label>
                  <button
                    type="button"
                    className="text-button"
                    onClick={() => setRawInputs('')}
                  >
                    <Trash2 size={13} aria-hidden="true" />
                    清空输入
                  </button>
                </div>
                <textarea
                  id="sandbox-inputs"
                  rows={9}
                  value={rawInputs}
                  onChange={(e) => setRawInputs(e.target.value)}
                  placeholder="输入文件名或路径，每行一条..."
                  className="kk-textarea kk-mono"
                  style={{ fontSize: 12 }}
                />
              </div>

              <div className="kk-field">
                <span className="kk-field-label">快捷样本填充</span>
                <div className="rule-token-list">
                  {QUICK_CHIPS.map((chip) => (
                    <button
                      key={chip.label}
                      type="button"
                      className="rule-token-btn"
                      onClick={() => applyChip(chip)}
                    >
                      {chip.label}
                    </button>
                  ))}
                </div>
              </div>

              <div className="kk-field">
                <span className="kk-field-label">路由模式</span>
                <div
                  className="kk-pill-group"
                  role="group"
                  aria-label="路由模式"
                  style={{ width: '100%' }}
                >
                  {(
                    [
                      ['mixed', '混合自动分流'],
                      ['jav', '强制日区 JAV'],
                      ['cn', '强制国产洗名'],
                    ] as const
                  ).map(([mode, label]) => (
                    <button
                      key={mode}
                      type="button"
                      aria-pressed={routeMode === mode}
                      className={`kk-pill ${routeMode === mode ? 'active' : ''}`}
                      style={{ flex: 1 }}
                      onClick={() => setRouteMode(mode)}
                    >
                      {label}
                    </button>
                  ))}
                </div>
              </div>

              <div className="kk-card-subtle" style={{ padding: '12px 14px' }}>
                <Toggle
                  checked={liveScrape}
                  onChange={setLiveScrape}
                  label="实时联网请求 MetaTube"
                  description="开启后将实际调用 MetaTube 获取演员、片名并按模板渲染最终目录"
                />
              </div>

              <Button
                variant="primary"
                loading={running}
                onClick={() => void handleRunSandbox()}
                style={{ width: '100%' }}
              >
                <Play size={15} aria-hidden="true" />
                开始解析与预览
              </Button>
            </div>
          </SectionCard>

          <SectionCard
            title="解析与渲染结果"
            subtitle={`共 ${results.length} 条结果`}
          >
            {results.length === 0 ? (
              <EmptyState
                icon={<FlaskConical size={20} />}
                title="等待运行沙盒测试"
                description="左侧已预置涵盖有码、无码、FC2、素人、分片、中字与国产广告词的混合样本，点击「开始解析与预览」即可查看每条命中的规则与渲染输出。"
              />
            ) : (
              <div className="kk-stack" style={{ gap: 10 }}>
                {results.map((r, idx) => {
                  const mediaType = (r.media_type || r.type || 'cn').toLowerCase();
                  const isJav = mediaType === 'jav';
                  const num = r.number || r.jav_number || '';
                  const part = r.part || r.part_label || '';
                  const scrapedTitle = r.scraped_title || r.movie?.title || '';
                  const actors = r.actors ?? r.movie?.actors ?? [];
                  const provider = r.provider || r.movie?.provider || '';
                  const cleanTitle = r.clean_title || r.title || '';
                  const finalPath =
                    r.target_path ||
                    [r.target_dir, r.target_file].filter(Boolean).join('/');

                  return (
                    <div
                      key={`${r.input}-${idx}`}
                      className="sandbox-result-card"
                    >
                      <div
                        style={{
                          display: 'flex',
                          flexWrap: 'wrap',
                          alignItems: 'center',
                          gap: 6,
                        }}
                      >
                        <Badge variant={isJav ? 'coral-solid' : 'brand-solid'}>
                          {isJav ? '日区 JAV' : '国产洗名'}
                        </Badge>
                        {num ? <Badge variant="coral">{num}</Badge> : null}
                        {r.suffix ? (
                          <Badge variant="ok-solid">{r.suffix}</Badge>
                        ) : null}
                        {part ? <Badge variant="info">{part}</Badge> : null}
                        {r.confidence ? (
                          <Badge variant="neutral">
                            置信度 {r.confidence}
                          </Badge>
                        ) : null}
                        {provider ? (
                          <Badge variant="brand">{provider}</Badge>
                        ) : null}
                      </div>

                      <p
                        className="kk-mono muted"
                        style={{
                          margin: 0,
                          fontSize: 11.5,
                          overflowWrap: 'anywhere',
                        }}
                      >
                        输入：{r.input}
                      </p>

                      {scrapedTitle ? (
                        <div style={{ fontSize: 12.5, fontWeight: 600 }}>
                          刮削片名：{scrapedTitle}
                        </div>
                      ) : null}

                      {cleanTitle ? (
                        <div style={{ fontSize: 12.5, fontWeight: 550 }}>
                          清洗标题：{cleanTitle}
                        </div>
                      ) : null}

                      {actors.length > 0 ? (
                        <div className="muted" style={{ fontSize: 12 }}>
                          演员：{actors.join('、')}
                        </div>
                      ) : null}

                      {(r.target_dir || r.target_file || finalPath) ? (
                        <div
                          className="template-preview-box"
                          style={{ display: 'grid', gap: 4 }}
                        >
                          {finalPath ? (
                            <div
                              style={{
                                display: 'flex',
                                alignItems: 'flex-start',
                                gap: 6,
                                color: 'var(--accent)',
                              }}
                            >
                              <ArrowRight
                                size={14}
                                style={{ marginTop: 2 }}
                                aria-hidden="true"
                              />
                              <span>{finalPath}</span>
                            </div>
                          ) : null}
                          {r.target_dir || r.target_file ? (
                            <div
                              className="muted"
                              style={{
                                display: 'flex',
                                flexWrap: 'wrap',
                                gap: '4px 14px',
                                fontSize: 11,
                              }}
                            >
                              {r.target_dir ? (
                                <span>目录：{r.target_dir}</span>
                              ) : null}
                              {r.target_file ? (
                                <span>文件：{r.target_file}</span>
                              ) : null}
                            </div>
                          ) : null}
                        </div>
                      ) : null}

                      {r.scrape_error || r.error || r.message ? (
                        <p
                          style={{
                            margin: 0,
                            display: 'flex',
                            alignItems: 'center',
                            gap: 6,
                            fontSize: 12,
                            color: 'var(--amber)',
                          }}
                        >
                          <Sparkles size={13} aria-hidden="true" />
                          <span>{r.scrape_error || r.error || r.message}</span>
                        </p>
                      ) : null}
                    </div>
                  );
                })}
              </div>
            )}
          </SectionCard>
        </div>
      ) : (
        <div
          className="kk-stack"
          role="tabpanel"
          id="sandbox-rules-panel-rules"
          aria-labelledby="sandbox-rules-tab-rules"
        >
          {loadingRules || !jav || !words ? (
            <div className="kk-stack">
              <Skeleton style={{ height: 220 }} />
              <Skeleton style={{ height: 220 }} />
            </div>
          ) : (
            <>
              <SectionCard
                title="日区 JAV 命名模板与后缀策略"
                subtitle="支持点击变量胶囊快速插入目录或文件名模板"
              >
                <div className="kk-stack" style={{ gap: 16 }}>
                  <div
                    style={{
                      display: 'flex',
                      flexWrap: 'wrap',
                      alignItems: 'center',
                      gap: 8,
                    }}
                  >
                    <span className="kk-field-label">快速预设：</span>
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
                        <Sparkles
                          size={12}
                          style={{ color: 'var(--accent)' }}
                          aria-hidden="true"
                        />
                        {preset.name}
                      </Button>
                    ))}
                  </div>

                  <div className="kk-card-subtle" style={{ padding: '12px 14px' }}>
                    <p className="kk-field-help" style={{ marginBottom: 8 }}>
                      点击变量插入到当前聚焦文本框（目标：
                      <strong style={{ color: 'var(--accent)' }}>
                        {activeTemplateField === 'dir'
                          ? '目录模板 (dir_template)'
                          : '文件名模板 (file_template)'}
                      </strong>
                      ）：
                    </p>
                    <div className="rule-token-list">
                      {TEMPLATE_TOKENS.map((item) => (
                        <button
                          key={item.token}
                          type="button"
                          className="rule-token-btn"
                          onClick={() => insertToken(item.token)}
                        >
                          <code className="kk-mono" style={{ fontWeight: 650 }}>
                            {item.token}
                          </code>{' '}
                          <span className="muted">{item.label}</span>
                        </button>
                      ))}
                    </div>
                  </div>

                  <div className="settings-grid">
                    <div className="kk-field">
                      <label htmlFor="jav-dir-tpl" className="kk-field-label">
                        目录模板 <code className="kk-mono">dir_template</code>
                      </label>
                      <input
                        id="jav-dir-tpl"
                        type="text"
                        value={jav.dir_template}
                        onFocus={() => setActiveTemplateField('dir')}
                        onChange={(e) =>
                          setJav({ ...jav, dir_template: e.target.value })
                        }
                        className="kk-input kk-mono"
                        style={{ fontSize: 12.5 }}
                      />
                    </div>

                    <div className="kk-field">
                      <label htmlFor="jav-file-tpl" className="kk-field-label">
                        文件名模板（不含扩展名）{' '}
                        <code className="kk-mono">file_template</code>
                      </label>
                      <input
                        id="jav-file-tpl"
                        type="text"
                        value={jav.file_template}
                        onFocus={() => setActiveTemplateField('file')}
                        onChange={(e) =>
                          setJav({ ...jav, file_template: e.target.value })
                        }
                        className="kk-input kk-mono"
                        style={{ fontSize: 12.5 }}
                      />
                    </div>
                  </div>

                  {previewCases ? (
                    <div
                      className="template-preview-box"
                      style={{ display: 'grid', gap: 6 }}
                    >
                      <div
                        style={{
                          fontSize: 11.5,
                          fontWeight: 650,
                          color: 'var(--accent)',
                        }}
                      >
                        实时渲染示例预览（含 {'{number}{suffix}{part}'} 区分 -C / -U / -UC）
                      </div>
                      <div>
                        <strong>目录：</strong>
                        <span>{previewCases.dir}/</span>
                      </div>
                      <div
                        style={{
                          display: 'flex',
                          flexWrap: 'wrap',
                          gap: '6px 16px',
                          fontSize: 11.5,
                        }}
                      >
                        <span>
                          <Badge variant="ok">仅中字</Badge>{' '}
                          <code>{previewCases.fileC}.mp4</code>
                        </span>
                        <span>
                          <Badge variant="brand">纯无码</Badge>{' '}
                          <code>{previewCases.fileU}.mp4</code>
                        </span>
                        <span>
                          <Badge variant="coral">无码+中字</Badge>{' '}
                          <code>{previewCases.fileUC}.mp4</code>
                        </span>
                      </div>
                    </div>
                  ) : null}

                  <div className="kk-grid-4">
                    <div className="kk-field">
                      <label className="kk-field-label">
                        最大演员数阈值 <code className="kk-mono">max_actors</code>
                      </label>
                      <input
                        type="number"
                        min={1}
                        max={20}
                        value={jav.max_actors}
                        onChange={(e) =>
                          setJav({
                            ...jav,
                            max_actors: Math.max(1, Number(e.target.value) || 1),
                          })
                        }
                        className="kk-input tabular-nums"
                      />
                    </div>

                    <div className="kk-field">
                      <label className="kk-field-label">
                        多人合演占位词{' '}
                        <code className="kk-mono">multi_actor_label</code>
                      </label>
                      <input
                        type="text"
                        value={jav.multi_actor_label}
                        onChange={(e) =>
                          setJav({ ...jav, multi_actor_label: e.target.value })
                        }
                        className="kk-input"
                      />
                    </div>

                    <div className="kk-field">
                      <label className="kk-field-label">
                        无演员兜底目录名{' '}
                        <code className="kk-mono">unknown_actor_label</code>
                      </label>
                      <input
                        type="text"
                        value={jav.unknown_actor_label}
                        onChange={(e) =>
                          setJav({
                            ...jav,
                            unknown_actor_label: e.target.value,
                          })
                        }
                        className="kk-input"
                      />
                    </div>

                    <div className="kk-field">
                      <label className="kk-field-label">
                        片名最大截断长度{' '}
                        <code className="kk-mono">max_title_len</code>
                      </label>
                      <input
                        type="number"
                        min={10}
                        max={200}
                        value={jav.max_title_len}
                        onChange={(e) =>
                          setJav({
                            ...jav,
                            max_title_len: Math.max(
                              10,
                              Number(e.target.value) || 60,
                            ),
                          })
                        }
                        className="kk-input tabular-nums"
                      />
                    </div>
                  </div>

                  <div
                    className="kk-grid-2"
                    style={{
                      paddingTop: 12,
                      borderTop: '1px solid var(--line-soft)',
                    }}
                  >
                    <Toggle
                      checked={jav.keep_chinese_suffix}
                      onChange={(v) =>
                        setJav({ ...jav, keep_chinese_suffix: v })
                      }
                      label="保留中文字幕后缀 (-C)"
                      description="识别中字标识时在文件名追加 -C"
                    />
                    <Toggle
                      checked={jav.keep_uncensored_suffix}
                      onChange={(v) =>
                        setJav({ ...jav, keep_uncensored_suffix: v })
                      }
                      label="保留无码破解后缀 (-U / -UC)"
                      description="仅无码追加 -U，无码且含中字追加 -UC"
                    />
                    <Toggle
                      checked={jav.keep_multi_parts}
                      onChange={(v) => setJav({ ...jav, keep_multi_parts: v })}
                      label="保留多盘分片标记 (-CD1 / -CD2)"
                      description="自动合并同目录分片并规范后缀，避免拆散"
                    />
                    <Toggle
                      checked={jav.keep_subtitles}
                      onChange={(v) => setJav({ ...jav, keep_subtitles: v })}
                      label="保留外挂字幕文件 (.srt / .ass)"
                      description="随主视频同步重命名并保留语言后缀"
                    />
                  </div>
                </div>
              </SectionCard>

              <SectionCard
                title="国产洗名三词库"
                subtitle="支持逗号/换行批量粘贴添加或点击删除词条，保存后立即作用于清洗引擎"
                actions={
                  <Button
                    size="xs"
                    variant="secondary"
                    disabled={savingAll || resettingWords}
                    onClick={() => setConfirmResetOpen(true)}
                  >
                    <RotateCcw size={13} aria-hidden="true" />
                    恢复默认词库
                  </Button>
                }
              >
                <div className="kk-grid-3">
                  <WordListEditor
                    title="广告引流词 (ad_words)"
                    description="命中即从国产标题中剥离的引流/推广词"
                    items={words.ad_words}
                    onChange={(next) => setWords({ ...words, ad_words: next })}
                  />
                  <WordListEditor
                    title="技术规格词 (tech_tokens)"
                    description="剥离分辨率、编码与压制标记，如 1080p / x265"
                    items={words.tech_tokens}
                    onChange={(next) =>
                      setWords({ ...words, tech_tokens: next })
                    }
                  />
                  <WordListEditor
                    title="括号丢弃提示词 (bracket_hints)"
                    description="[...] / 【...】 括号内含此词时整段丢弃"
                    items={words.bracket_hints}
                    onChange={(next) =>
                      setWords({ ...words, bracket_hints: next })
                    }
                  />
                </div>
              </SectionCard>

              <div className="settings-sticky-bar">
                <span className="muted" style={{ fontSize: 12.5 }}>
                  修改模板参数或国产词库后，请点击右侧按钮统一写入服务端配置。
                </span>
                <div
                  style={{ display: 'flex', alignItems: 'center', gap: 8 }}
                >
                  <Button
                    size="sm"
                    variant="secondary"
                    disabled={savingAll}
                    onClick={() => void loadRulesAndWords()}
                  >
                    <RotateCcw size={14} aria-hidden="true" />
                    放弃修改
                  </Button>
                  <Button
                    size="sm"
                    variant="primary"
                    loading={savingAll}
                    onClick={() => void handleSaveRulesAndWords()}
                  >
                    <Save size={14} aria-hidden="true" />
                    保存模板与词库
                  </Button>
                </div>
              </div>
            </>
          )}
        </div>
      )}

      <ConfirmDialog
        open={confirmResetOpen}
        title="恢复默认国产三词库"
        description="确定将广告引流词 (ad_words)、技术规格词 (tech_tokens) 与括号丢弃提示词 (bracket_hints) 重置为系统内置默认值？"
        detail="此操作会立即覆盖当前已编辑或已保存的自定义词条。"
        tone="warning"
        confirmLabel="确认恢复默认"
        busyLabel="正在恢复…"
        busy={resettingWords}
        onCancel={() => setConfirmResetOpen(false)}
        onConfirm={() => void handleResetWords()}
      />
    </div>
  );
}

function WordListEditor({
  title,
  description,
  items,
  onChange,
}: {
  title: string;
  description: string;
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
    const set = new Set(items);
    for (const t of tokens) set.add(t);
    onChange(Array.from(set));
    setInput('');
  };

  const removeWord = (target: string) => {
    onChange(items.filter((w) => w !== target));
  };

  return (
    <div
      className="kk-card-subtle"
      style={{
        padding: '14px',
        display: 'flex',
        flexDirection: 'column',
        gap: 10,
      }}
    >
      <div
        style={{
          display: 'flex',
          alignItems: 'center',
          justifyContent: 'space-between',
          gap: 8,
        }}
      >
        <strong style={{ fontSize: 12.5 }}>{title}</strong>
        <Badge variant="neutral" className="tabular-nums">
          {items.length} 词
        </Badge>
      </div>
      <p className="kk-field-help">{description}</p>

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
          placeholder="输入词条（支持逗号分隔）"
          className="kk-input"
          style={{ height: 32, fontSize: 12 }}
        />
        <Button size="xs" variant="secondary" onClick={addWords}>
          <Plus size={13} aria-hidden="true" />
          添加
        </Button>
      </div>

      <div
        className="rule-chip-list"
        style={{ maxHeight: 240, overflowY: 'auto', alignContent: 'start' }}
      >
        {items.map((word) => (
          <span key={word} className="rule-chip">
            <span>{word}</span>
            <button
              type="button"
              onClick={() => removeWord(word)}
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
