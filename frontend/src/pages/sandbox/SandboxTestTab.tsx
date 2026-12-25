import { useCallback, useMemo, useState } from 'react';
import { FlaskConical, Play, Trash2 } from 'lucide-react';
import { useToast } from '../../components/Toast';
import { Button, Cluster, EmptyState, Panel, Segmented, Skeleton, Stack, TableWrap } from '../../components/ui';
import { api } from '../../lib/api';
import { useCategories, type CategoryMeta } from '../../lib/categories';
import type { RouteMode, SandboxResultItem } from '../../types/api';
import { TypeBadge } from '../inbox/shared';
import '../../styles/stitch-media-sandbox.css';

const SAMPLE_LINES = [
  'SSIS-816-C.mp4',
  'SONE-666-C-4K-LTX.mp4',
  'IPZZ-123-UC_CD1.mkv',
  'FC2-PPV-3456789 1080p.mp4',
  '200GANA-2890 中文字幕.mp4',
  '2025-02-14 城市漫步 1080p x265.mp4',
  '秋日街景 2024-11-20 4K.mkv',
  'HEYZO-3120-A.mp4',
  'HEYZO-3120-B.mp4',
] as const;

const SAMPLE_INPUTS = SAMPLE_LINES.join('\n');

interface QuickChip {
  label: string;
  value: string;
  replace?: boolean;
}

const QUICK_CHIPS: ReadonlyArray<QuickChip> = [
  { label: '填入全部示例', value: SAMPLE_INPUTS, replace: true },
  { label: 'SSIS-816-C', value: SAMPLE_LINES[0] },
  { label: 'SONE-666-C-4K-LTX', value: SAMPLE_LINES[1] },
  { label: 'IPZZ-123-UC_CD1', value: SAMPLE_LINES[2] },
  { label: 'FC2-PPV', value: SAMPLE_LINES[3] },
  { label: '中文片名', value: SAMPLE_LINES[5] },
];

interface SandboxTestController {
  rawInputs: string;
  setRawInputs: (next: string) => void;
  routeMode: RouteMode;
  setRouteMode: (next: RouteMode) => void;
  liveScrape: boolean;
  setLiveScrape: (next: boolean) => void;
  running: boolean;
  results: SandboxResultItem[];
  handleRunSandbox: () => Promise<void>;
  applyChip: (chip: QuickChip) => void;
}

function useSandboxTest(): SandboxTestController {
  const toast = useToast();
  const [rawInputs, setRawInputs] = useState('');
  const [routeMode, setRouteMode] = useState<RouteMode>('mixed');
  const [liveScrape, setLiveScrape] = useState(false);
  const [running, setRunning] = useState(false);
  const [results, setResults] = useState<SandboxResultItem[]>([]);

  const handleRunSandbox = useCallback(async () => {
    const inputs = rawInputs
      .split(/\r?\n/)
      .map((s) => s.trim())
      .filter(Boolean);
    if (inputs.length === 0) {
      toast.warning('请输入文件名或路径');
      return;
    }
    setRunning(true);
    try {
      const res = await api.testSandbox({
        inputs,
        route_mode: routeMode,
        live_scrape: liveScrape,
      });
      const list = Array.isArray(res.results) ? res.results : [];
      setResults(list);
      toast.success('测试完成', `共解析 ${list.length} 条`);
    } catch (err) {
      toast.error('测试失败', err instanceof Error ? err.message : undefined);
    } finally {
      setRunning(false);
    }
  }, [rawInputs, routeMode, liveScrape, toast]);

  const applyChip = useCallback((chip: QuickChip) => {
    if (chip.replace) {
      setRawInputs(chip.value);
      return;
    }
    setRawInputs((prev) => {
      const lines = prev
        .split(/\r?\n/)
        .map((s) => s.trim())
        .filter(Boolean);
      return lines.includes(chip.value)
        ? prev
        : [...lines, chip.value].join('\n');
    });
  }, []);

  return {
    rawInputs,
    setRawInputs,
    routeMode,
    setRouteMode,
    liveScrape,
    setLiveScrape,
    running,
    results,
    handleRunSandbox,
    applyChip,
  };
}

interface SandboxInputCardProps {
  rawInputs: string;
  routeMode: RouteMode;
  liveScrape: boolean;
  running: boolean;
  onRawInputsChange: (next: string) => void;
  onRouteModeChange: (next: RouteMode) => void;
  onLiveScrapeChange: (next: boolean) => void;
  onApplyChip: (chip: QuickChip) => void;
  onRun: () => void;
}

function SandboxInputCard({
  rawInputs,
  routeMode,
  liveScrape,
  running,
  onRawInputsChange,
  onRouteModeChange,
  onLiveScrapeChange,
  onApplyChip,
  onRun,
}: SandboxInputCardProps) {
  const { categories } = useCategories();
  const routeOptions = useMemo(() => {
    const opts: Array<{ value: RouteMode; label: string }> = [
      { value: 'mixed', label: '自动识别' },
    ];
    for (const cat of categories) {
      if (cat.enabled || cat.id === routeMode) {
        opts.push({ value: cat.id, label: cat.name });
      }
    }
    return opts;
  }, [categories, routeMode]);

  return (
    <Panel
      title="文件名或路径"
      className="crystal-lens stitch-sandbox-panel"
      actions={
        <button
          type="button"
          className="btn btn-sm btn-ghost"
          onClick={() => onRawInputsChange('')}
          disabled={!rawInputs}
        >
          <Trash2 size={13} aria-hidden="true" />
          清空
        </button>
      }
    >
      <textarea
        id="sandbox-inputs"
        rows={10}
        value={rawInputs}
        onChange={(e) => onRawInputsChange(e.target.value)}
        placeholder="每行输入一个文件名或路径"
        aria-label="文件名或路径"
        className="kk-textarea mono stitch-sandbox-textarea prism-code-panel"
      />

      <Cluster gap="2" aria-label="文件名示例">
        {QUICK_CHIPS.map((chip) => (
          <button
            key={chip.label}
            type="button"
            className="chip"
            onClick={() => onApplyChip(chip)}
          >
            {chip.label}
          </button>
        ))}
      </Cluster>

      <Stack gap="3" className="stitch-sandbox-controls">
        <div className="opt-row">
          <span className="t-label">分类</span>
          <Segmented
            ariaLabel="分类"
            className="prism-seg-glass"
            value={routeMode}
            options={routeOptions}
            onChange={onRouteModeChange}
          />
        </div>
        <div className="stitch-sandbox-switch-row">
          <label className="stitch-sandbox-live-label">
            <button
              type="button"
              className="switch"
              role="switch"
              aria-checked={liveScrape}
              aria-label="联网查询资料"
              onClick={() => onLiveScrapeChange(!liveScrape)}
            >
              <i />
            </button>
            <span className="t-item">联网查询资料</span>
          </label>
          <Button variant="primary" loading={running} onClick={onRun}>
            <Play size={14} aria-hidden="true" />
            运行测试
          </Button>
        </div>
      </Stack>
    </Panel>
  );
}

function resolveStatusPill(
  r: SandboxResultItem,
  catMeta: CategoryMeta,
  cleanTitle: string,
  errMsg?: string,
): { label: string; tone: string; title: string } {
  if (errMsg) {
    return { label: '异常', tone: 'b-danger', title: errMsg };
  }
  if (catMeta.pipeline === 'scrape') {
    if (r.confidence === 'high') {
      return { label: '已匹配', tone: 'b-ok', title: '匹配度高' };
    }
    if (r.confidence === 'medium') {
      return { label: '建议核对', tone: 'b-warn', title: '匹配度一般，建议核对' };
    }
    if (r.confidence === 'low') {
      return { label: '待确认', tone: 'b-danger', title: '无法准确识别，整理时需确认' };
    }
    if (catMeta.scraper === 'builtin') {
      return r.number || r.jav_number
        ? { label: '已匹配', tone: 'b-ok', title: '已识别编号' }
        : { label: '待确认', tone: 'b-warn', title: '未识别编号' };
    }
    return r.scraped_title || r.movie?.title || r.number || r.jav_number
      ? { label: '已匹配', tone: 'b-ok', title: '已找到影片资料' }
      : { label: '待确认', tone: 'b-warn', title: '缺少影片资料' };
  }
  return cleanTitle && cleanTitle !== '未命名视频'
    ? { label: '已处理', tone: 'b-ok', title: `${catMeta.name}标题已处理` }
    : { label: '待确认', tone: 'b-warn', title: '标题为空，请确认' };
}

function SandboxResultsCard({
  results,
  running = false,
}: {
  results: SandboxResultItem[];
  running?: boolean;
}) {
  const { getMeta } = useCategories();
  return (
    <Panel
      title="测试结果"
      className="crystal-lens stitch-sandbox-panel"
      flush
    >
      {running && results.length === 0 ? (
        <div className="panel-body">
          <Skeleton size="row" width="full" />
          <Skeleton size="row" width="full" />
          <Skeleton size="row" width="full" />
          <Skeleton size="row" width="full" />
        </div>
      ) : results.length === 0 ? (
        <div className="panel-body">
          <EmptyState compact icon={<FlaskConical size={20} />} title="等待运行测试" />
        </div>
      ) : (
        <TableWrap className="stitch-sandbox-table-wrap" data-testid="sandbox-results-list">
          <table className="tbl stitch-sandbox-table">
            <colgroup>
              <col className="stitch-col-code" />
              <col className="stitch-col-region" />
              <col className="stitch-col-tags" />
              <col className="stitch-col-title" />
              <col className="stitch-col-dest" />
              <col className="stitch-col-status" />
            </colgroup>
            <thead>
              <tr>
                <th className="stitch-col-code">编号</th>
                <th className="stitch-col-region">分类</th>
                <th className="stitch-col-tags">标签</th>
                <th className="stitch-col-title">整理后标题</th>
                <th className="stitch-col-dest">存放路径</th>
                <th className="stitch-col-status">状态</th>
              </tr>
            </thead>
            <tbody>
              {results.map((r, idx) => {
                const mediaType = (r.media_type || r.type || '').trim().toLowerCase();
                const catMeta = getMeta(mediaType);
                const num = r.number || r.jav_number || '';
                const suffixUpper = (r.suffix || '').toUpperCase();
                const hasChineseSub = Boolean(r.has_chinese_sub) || /(?:^|-)U?C(?:$|-)/.test(suffixUpper);
                const isUncensored = Boolean(r.is_uncensored) || /(?:^|-)UC?(?:$|-)/.test(suffixUpper);
                const resolutionTag = (r.resolution_tag || '').trim().toUpperCase();
                const customSuffixes = (r.custom_suffixes ?? []).filter(Boolean);
                const part = r.part || r.part_label || '';
                const scrapedTitle = r.scraped_title || r.movie?.title || '';
                const translatedTitle = r.translated_title || r.movie?.translated_title || '';
                const originalTitle = r.original_title || r.movie?.original_title || '';
                const cleanTitle = r.clean_title || r.title || '';
                const actors = r.actors ?? r.movie?.actors ?? [];
                const provider = r.provider || r.movie?.provider || '';
                const finalPath =
                  r.target_path || [r.target_dir, r.target_file].filter(Boolean).join('/');
                const errMsg = r.scrape_error || r.error || r.message;
                const displayTitle =
                  translatedTitle || scrapedTitle || cleanTitle || r.target_file || '—';
                const statusPill = resolveStatusPill(r, catMeta, cleanTitle, errMsg);
                const codeDisplay = num ? `${num}${r.suffix || ''}` : '—';
                const subTitle = actors.length > 0 ? `${actors.join('、')} · ${r.input}` : r.input;
                const fieldTraces = r.field_traces ?? r.movie?.field_traces ?? [];
                const warnings = r.warnings ?? r.movie?.warnings ?? [];

                return (
                  <tr key={`${r.input}-${idx}`}>
                    <td>
                      <span
                        className={`mono stitch-trunc${num ? ' stitch-sandbox-code' : ' t-meta'}`}
                        title={num ? codeDisplay : r.input}
                      >
                        {codeDisplay}
                      </span>
                    </td>
                    <td>
                      <TypeBadge type={mediaType} />
                    </td>
                    <td>
                      <div className="stitch-sandbox-tags">
                        {hasChineseSub ? <span className="badge b-ok">中字</span> : null}
                        {isUncensored ? <span className="badge b-warn">无码</span> : null}
                        {resolutionTag ? <span className="badge b-accent">{resolutionTag}</span> : null}
                        {customSuffixes.map((tag) => (
                          <span key={tag} className="badge b-accent mono">
                            {tag}
                          </span>
                        ))}
                        {part ? <span className="badge">分片 {part}</span> : null}
                        {provider ? <span className="badge b-accent">{provider}</span> : null}
                        {!hasChineseSub &&
                        !isUncensored &&
                        !resolutionTag &&
                        customSuffixes.length === 0 &&
                        !part &&
                        !provider ? (
                          <span className="t-meta">—</span>
                        ) : null}
                      </div>
                    </td>
                    <td>
                      <div className="stitch-sandbox-cell-stack">
                        <span className="t-item stitch-trunc" title={displayTitle}>
                          {displayTitle}
                        </span>
                        {originalTitle && originalTitle !== displayTitle ? (
                          <span
                            className="t-meta stitch-trunc"
                            title={`原片名: ${originalTitle}`}
                          >
                            原名：{originalTitle}
                          </span>
                        ) : null}
                        <span className="mono stitch-sandbox-sub stitch-trunc" title={subTitle}>
                          {subTitle}
                        </span>
                        {fieldTraces.length > 0 ? (
                          <div className="stitch-sandbox-tags" title="字段来源溯源">
                            {fieldTraces.slice(0, 6).map((ft) => (
                              <span
                                key={ft.field}
                                className="chip mono"
                                title={[
                                  `${ft.field} ← ${ft.provider}`,
                                  ft.original_value ? `原值: ${ft.original_value}` : '',
                                  ft.translated_value ? `译文: ${ft.translated_value}` : '',
                                  ft.reason ? `原因: ${ft.reason}` : '',
                                ]
                                  .filter(Boolean)
                                  .join('\n')}
                              >
                                {ft.field}:{ft.provider}
                              </span>
                            ))}
                          </div>
                        ) : null}
                        {warnings.length > 0 ? (
                          <span
                            className="t-meta u-warn stitch-trunc"
                            title={warnings.join('；')}
                          >
                            ⚠ {warnings.join('；')}
                          </span>
                        ) : null}
                      </div>
                    </td>
                    <td>
                      <span
                        className={`mono stitch-trunc ${errMsg ? 'u-warn' : 't-meta'}`}
                        title={errMsg ? `${finalPath || ''}（${errMsg}）` : finalPath || '—'}
                      >
                        {finalPath || errMsg || '—'}
                      </span>
                    </td>
                    <td className="stitch-col-status">
                      <span className={`badge ${statusPill.tone}`} title={statusPill.title}>
                        {statusPill.label}
                      </span>
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </TableWrap>
      )}
    </Panel>
  );
}

export function SandboxTestTab() {
  const sandbox = useSandboxTest();

  return (
    <div
      className="stitch-sandbox-split"
      role="tabpanel"
      id="rules-panel-sandbox"
      aria-labelledby="rules-tab-sandbox"
      data-testid="sandbox-split"
    >
      <SandboxInputCard
        rawInputs={sandbox.rawInputs}
        routeMode={sandbox.routeMode}
        liveScrape={sandbox.liveScrape}
        running={sandbox.running}
        onRawInputsChange={sandbox.setRawInputs}
        onRouteModeChange={sandbox.setRouteMode}
        onLiveScrapeChange={sandbox.setLiveScrape}
        onApplyChip={sandbox.applyChip}
        onRun={() => void sandbox.handleRunSandbox()}
      />

      <SandboxResultsCard results={sandbox.results} running={sandbox.running} />
    </div>
  );
}

export default SandboxTestTab;
