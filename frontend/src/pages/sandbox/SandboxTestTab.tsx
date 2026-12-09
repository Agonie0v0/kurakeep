import { useCallback, useEffect, useRef, useState } from 'react';
import { CornerDownRight, FlaskConical, Play, Trash2 } from 'lucide-react';
import { useToast } from '../../components/Toast';
import { Button, EmptyState, Panel, Segmented, Skeleton } from '../../components/ui';
import { api } from '../../lib/api';
import type { RouteMode, SandboxResultItem } from '../../types/api';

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
    label: '国产洗名',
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
  const [results, setResults] = useState<SandboxResultItem[]>([]);
  const autoRanRef = useRef(false);

  useEffect(() => {
    if (!autoRunOnMount || autoRanRef.current) return;
    let cancelled = false;
    setRunning(true);
    void api
      .testSandbox({
        inputs: [...SAMPLE_LINES],
        route_mode: 'mixed',
        live_scrape: false,
      })
      .then((res) => {
        if (cancelled) return;
        autoRanRef.current = true;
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
    try {
      const res = await api.testSandbox({
        inputs,
        route_mode: routeMode,
        live_scrape: liveScrape,
      });
      const list = Array.isArray(res.results) ? res.results : [];
      autoRanRef.current = true;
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
    results,
    handleRunSandbox,
    applyChip,
  };
}


const ROUTE_OPTIONS = [
  { value: 'mixed', label: '混合分流' },
  { value: 'jav', label: '日区 JAV' },
  { value: 'cn', label: '国产洗名' },
] as const satisfies readonly { value: RouteMode; label: string }[];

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
  return (
    <Panel
      title="批量测试输入"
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
        className="input mono"
        style={{ fontSize: '0.8125rem' }}
      />

      <div
        style={{ display: 'flex', flexWrap: 'wrap', gap: '0.375rem' }}
        aria-label="快捷样本"
      >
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
      </div>

      <div style={{ display: 'grid', gap: '0.75rem', borderTop: '1px solid var(--line-soft)', paddingTop: '1rem' }}>
        <div className="opt-row">
          <span className="t-label">路由模式</span>
          <Segmented
            ariaLabel="路由模式"
            value={routeMode}
            options={ROUTE_OPTIONS}
            onChange={onRouteModeChange}
          />
        </div>
        <div className="opt-row">
          <label style={{ display: 'flex', gap: '0.625rem', alignItems: 'center' }}>
            <button
              type="button"
              className="switch"
              role="switch"
              aria-checked={liveScrape}
              aria-label="实时联网刮削 MetaTube"
              onClick={() => onLiveScrapeChange(!liveScrape)}
            >
              <i />
            </button>
            <span className="t-item">实时联网刮削 MetaTube</span>
          </label>
          <Button variant="primary" loading={running} onClick={onRun}>
            <Play size={14} aria-hidden="true" />
            运行测试
          </Button>
        </div>
      </div>
    </Panel>
  );
}

function SandboxResultsCard({
  results,
  running = false,
}: {
  results: SandboxResultItem[];
  running?: boolean;
}) {
  return (
    <Panel
      title="解析结果"
      badge={<span className="badge tnum">{results.length} 条</span>}
      flush
    >
      {running && results.length === 0 ? (
        <div className="sandbox-grid">
          <Skeleton style={{ height: '6.25rem' }} />
          <Skeleton style={{ height: '6.25rem' }} />
          <Skeleton style={{ height: '6.25rem' }} />
          <Skeleton style={{ height: '6.25rem' }} />
        </div>
      ) : results.length === 0 ? (
        <div className="panel-body">
          <EmptyState compact icon={<FlaskConical size={20} />} title="等待运行测试" />
        </div>
      ) : (
        <div className="sandbox-grid" data-testid="sandbox-results-list">
          {results.map((r, idx) => {
            const isJav = (r.media_type || r.type || 'cn').toLowerCase() === 'jav';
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

            return (
              <div key={`${r.input}-${idx}`} className="sandbox-item">
                <div style={{ display: 'flex', justifyContent: 'space-between', gap: '0.5rem' }}>
                  <div style={{ display: 'flex', gap: '0.375rem', alignItems: 'center', minWidth: 0 }}>
                    <span className={`badge ${isJav ? 'b-jav' : 'b-cn'}`}>
                      {isJav ? '日区' : '国产'}
                    </span>
                    {num ? <span className="badge mono">{num}</span> : null}
                    {provider ? <span className="badge b-accent">{provider}</span> : null}
                    <span className="t-item trunc">{scrapedTitle || cleanTitle || '—'}</span>
                  </div>
                  <div style={{ display: 'flex', gap: '0.25rem', flexShrink: 0 }}>
                    {hasChineseSub ? <span className="badge b-ok">中字</span> : null}
                    {isUncensored ? <span className="badge b-warn">无码</span> : null}
                    {part ? <span className="badge">分片 {part}</span> : null}
                  </div>
                </div>

                <div className="mono t-meta trunc" title={r.input}>
                  {r.input}
                </div>

                {actors.length > 0 ? (
                  <div className="t-meta">演员：{actors.join('、')}</div>
                ) : null}

                {finalPath ? (
                  <div
                    className="mono trunc"
                    style={{ fontSize: '0.78125rem', color: 'var(--accent)' }}
                    title={finalPath}
                  >
                    <CornerDownRight
                      size={13}
                      aria-hidden="true"
                      style={{ verticalAlign: '-2px', marginRight: '0.25rem' }}
                    />
                    {finalPath}
                  </div>
                ) : null}

                {errMsg ? (
                  <div className="t-meta" style={{ color: 'var(--warn)' }}>
                    {errMsg}
                  </div>
                ) : null}
              </div>
            );
          })}
        </div>
      )}
    </Panel>
  );
}

export function SandboxTestTab() {
  const sandbox = useSandboxTest({ autoRunOnMount: true });

  return (
    <div
      className="split-lab"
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

      <SandboxResultsCard results={sandbox.results} running={sandbox.running} />
    </div>
  );
}

export default SandboxTestTab;
