import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { FlaskConical, Play, Trash2 } from 'lucide-react';
import { useToast } from '../../components/Toast';
import { Button, Cluster, EmptyState, Panel, Segmented, Skeleton, Stack, TableWrap } from '../../components/ui';
import { api } from '../../lib/api';
import { useCategories, type CategoryMeta } from '../../lib/categories';
import type { RouteMode, SandboxResultItem } from '../../types/api';
import { TypeBadge } from '../inbox/shared';
import '../../styles/stitch-media-sandbox.css';

const SAMPLE_LINES: readonly string[] = [
  'hhd800.com@SSIS-816-C.mp4',
  '[ThZu.Cc]IPZZ-123-UC_CD1.mkv',
  'FC2-PPV-3456789 无码流出 1080p.mp4',
  '200GANA-2890 中文字幕.mp4',
  '[91porn.com][最新地址 收藏不迷路] 2025-02-14 深圳约拍实录 1080p x265.mp4',
  '【威尼斯人 永久发布页】探花精选 2024-11-20 酒店日常 4K.mkv',
  'HEYZO-3120-A.mp4',
  'HEYZO-3120-B.mp4',
];

const SAMPLE_INPUTS = SAMPLE_LINES.join('\n');

interface QuickChip {
  label: string;
  value: string;
  replace?: boolean;
}

const QUICK_CHIPS: ReadonlyArray<QuickChip> = [
  { label: '全部样本', value: SAMPLE_INPUTS, replace: true },
  { label: 'SSIS-816-C', value: 'hhd800.com@SSIS-816-C.mp4' },
  { label: 'IPZZ-123-UC_CD1', value: '[ThZu.Cc]IPZZ-123-UC_CD1.mkv' },
  { label: 'FC2-PPV', value: 'FC2-PPV-3456789 无码流出 1080p.mp4' },
  {
    label: '标题洗名',
    value: '[91porn.com][最新地址 收藏不迷路] 2025-02-14 深圳约拍实录 1080p x265.mp4',
  },
];

interface UseSandboxTestOptions {
  autoRunOnMount?: boolean;
}

interface SandboxTestController {
  rawInputs: string;
  setRawInputs: (next: string) => void;
  routeMode: RouteMode;
  setRouteMode: (next: RouteMode) => void;
  liveScrape: boolean;
  setLiveScrape: (next: boolean) => void;
  running: boolean;
  elapsedMs: number | null;
  results: SandboxResultItem[];
  handleRunSandbox: () => Promise<void>;
  applyChip: (chip: QuickChip) => void;
}

function useSandboxTest(
  options?: UseSandboxTestOptions,
): SandboxTestController {
  const toast = useToast();
  const autoRunOnMount = Boolean(options?.autoRunOnMount);
  const [rawInputs, setRawInputs] = useState(SAMPLE_INPUTS);
  const [routeMode, setRouteMode] = useState<RouteMode>('mixed');
  const [liveScrape, setLiveScrape] = useState(false);
  const [running, setRunning] = useState(false);
  const [elapsedMs, setElapsedMs] = useState<number | null>(null);
  const [results, setResults] = useState<SandboxResultItem[]>([]);
  const autoRanRef = useRef(false);

  useEffect(() => {
    if (!autoRunOnMount || autoRanRef.current) return;
    let cancelled = false;
    setRunning(true);
    const t0 = performance.now();
    void api
      .testSandbox({
        inputs: [...SAMPLE_LINES],
        route_mode: 'mixed',
        live_scrape: false,
      })
      .then((res) => {
        if (cancelled) return;
        autoRanRef.current = true;
        setElapsedMs(Math.max(1, Math.round(performance.now() - t0)));
        setResults(Array.isArray(res.results) ? res.results : []);
      })
      .catch(() => {
        // Silent for initial auto-preview; manual execution surfaces errors via toast.
      })
      .finally(() => {
        if (!cancelled) setRunning(false);
      });
    return () => {
      cancelled = true;
    };
  }, [autoRunOnMount]);

  const handleRunSandbox = useCallback(async () => {
    const inputs = rawInputs
      .split(/\r?\n/)
      .map((s) => s.trim())
      .filter(Boolean);
    if (inputs.length === 0) {
      toast.warning('请先输入至少一行测试路径或文件名');
      return;
    }
    setRunning(true);
    const t0 = performance.now();
    try {
      const res = await api.testSandbox({
        inputs,
        route_mode: routeMode,
        live_scrape: liveScrape,
      });
      const list = Array.isArray(res.results) ? res.results : [];
      autoRanRef.current = true;
      setElapsedMs(Math.max(1, Math.round(performance.now() - t0)));
      setResults(list);
      toast.success('沙盒测试完成', `共解析 ${list.length} 条`);
    } catch (err) {
      toast.error('沙盒测试失败', err instanceof Error ? err.message : undefined);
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
    elapsedMs,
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
      { value: 'mixed', label: '混合分流' },
    ];
    for (const cat of categories) {
      if (cat.enabled || cat.id === routeMode) {
        opts.push({ value: cat.id, label: cat.name });
      }
    }
    return opts;
  }, [categories, routeMode]);

  const lineCount = useMemo(
    () =>
      rawInputs
        .split(/\r?\n/)
        .map((s) => s.trim())
        .filter(Boolean).length,
    [rawInputs],
  );

  return (
    <Panel
      title="测试文件名输入"
      className="stitch-sandbox-panel"
      badge={<span className="badge tnum">{lineCount} 条样例</span>}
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
        placeholder="输入文件名或路径，每行一条..."
        aria-label="待测试列表"
        className="kk-textarea mono stitch-sandbox-textarea"
      />

      <Cluster gap="2" aria-label="快捷样本">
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
          <span className="t-label">路由模式</span>
          <Segmented
            ariaLabel="路由模式"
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
              aria-label="实时联网刮削"
              onClick={() => onLiveScrapeChange(!liveScrape)}
            >
              <i />
            </button>
            <span className="t-item">实时联网刮削</span>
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
      return { label: '高置信', tone: 'b-ok', title: '高置信匹配' };
    }
    if (r.confidence === 'medium') {
      return { label: '中置信', tone: 'b-warn', title: '中置信匹配，建议复核' };
    }
    if (r.confidence === 'low') {
      return { label: '待确认', tone: 'b-danger', title: '未识别或低置信度，将转入待确认' };
    }
    if (catMeta.scraper === 'metatube') {
      return r.number || r.jav_number
        ? { label: '已匹配', tone: 'b-ok', title: '已提取番号' }
        : { label: '待确认', tone: 'b-warn', title: '未识别番号' };
    }
    return r.scraped_title || r.movie?.title || r.number || r.jav_number
      ? { label: '已匹配', tone: 'b-ok', title: '已匹配元数据' }
      : { label: '待确认', tone: 'b-warn', title: '未匹配元数据' };
  }
  return cleanTitle && cleanTitle !== '未命名视频'
    ? { label: '已洗名', tone: 'b-ok', title: `${catMeta.name}标题清洗完成` }
    : { label: '待确认', tone: 'b-warn', title: '清洗结果为空，需人工确认' };
}

function SandboxResultsCard({
  results,
  running = false,
  elapsedMs = null,
}: {
  results: SandboxResultItem[];
  running?: boolean;
  elapsedMs?: number | null;
}) {
  const { getMeta } = useCategories();
  return (
    <Panel
      title="实时解析对照结果"
      className="stitch-sandbox-panel"
      badge={
        <span className="badge tnum">
          {elapsedMs !== null ? `耗时 ${elapsedMs} ms · ` : ''}
          {results.length} 条
        </span>
      }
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
                <th className="stitch-col-code">识别番号</th>
                <th className="stitch-col-region">分区</th>
                <th className="stitch-col-tags">清洗 / 标签</th>
                <th className="stitch-col-title">洗净名</th>
                <th className="stitch-col-dest">目标预览</th>
                <th className="stitch-col-status">置信度</th>
              </tr>
            </thead>
            <tbody>
              {results.map((r, idx) => {
                const mediaType = (r.media_type || r.type || '').trim().toLowerCase();
                const catMeta = getMeta(mediaType);
                const isScrape = catMeta.pipeline === 'scrape';
                const isMetatube = isScrape && catMeta.scraper === 'metatube';
                const num = r.number || r.jav_number || '';
                const suffixUpper = (r.suffix || '').toUpperCase();
                const hasChineseSub = Boolean(r.has_chinese_sub) || suffixUpper.includes('C');
                const isUncensored = Boolean(r.is_uncensored) || suffixUpper.includes('U');
                const part = r.part || r.part_label || '';
                const scrapedTitle = r.scraped_title || r.movie?.title || '';
                const cleanTitle = r.clean_title || r.title || '';
                const actors = r.actors ?? r.movie?.actors ?? [];
                const provider = r.provider || r.movie?.provider || '';
                const finalPath =
                  r.target_path || [r.target_dir, r.target_file].filter(Boolean).join('/');
                const errMsg = r.scrape_error || r.error || r.message;
                const displayTitle = scrapedTitle || cleanTitle || r.target_file || '—';
                const statusPill = resolveStatusPill(r, catMeta, cleanTitle, errMsg);
                const codeDisplay = num ? `${num}${r.suffix || ''}` : '—';
                const subTitle = actors.length > 0 ? `${actors.join('、')} · ${r.input}` : r.input;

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
                        {part ? <span className="badge">分片 {part}</span> : null}
                        {provider ? <span className="badge b-accent">{provider}</span> : null}
                        {!hasChineseSub && !isUncensored && !part && !provider ? (
                          <span className="t-meta">
                            {isMetatube ? '标准提取' : isScrape ? '在线刮削' : '规则洗名'}
                          </span>
                        ) : null}
                      </div>
                    </td>
                    <td>
                      <div className="stitch-sandbox-cell-stack">
                        <span className="t-item stitch-trunc" title={displayTitle}>
                          {displayTitle}
                        </span>
                        <span className="mono stitch-sandbox-sub stitch-trunc" title={subTitle}>
                          {subTitle}
                        </span>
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
  const sandbox = useSandboxTest({ autoRunOnMount: true });

  return (
    <div
      className="stitch-sandbox-split"
      role="tabpanel"
      id="sandbox-rules-panel-sandbox"
      aria-labelledby="sandbox-rules-tab-sandbox"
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

      <SandboxResultsCard
        results={sandbox.results}
        running={sandbox.running}
        elapsedMs={sandbox.elapsedMs}
      />
    </div>
  );
}

export default SandboxTestTab;
