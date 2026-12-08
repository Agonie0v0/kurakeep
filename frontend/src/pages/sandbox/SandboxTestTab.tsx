import { useCallback, useEffect, useRef, useState } from 'react';
import {
  AlertTriangle,
  CornerDownRight,
  FlaskConical,
  FolderOutput,
  Play,
  Sparkles,
  Trash2,
} from 'lucide-react';
import { useToast } from '../../components/Toast';
import {
  Badge,
  Button,
  EmptyState,
  IconChip,
  SectionCard,
  Skeleton,
  Toggle,
} from '../../components/ui';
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
    <SectionCard
      title={
        <span className="kk-bar-group">
          <IconChip icon={<FlaskConical size={15} />} tone="brand" size="sm" />
          <span>测试输入</span>
        </span>
      }
      actions={
        <Button
          size="xs"
          variant="ghost"
          onClick={() => onRawInputsChange('')}
          disabled={!rawInputs}
        >
          <Trash2 size={13} aria-hidden="true" />
          清空
        </Button>
      }
    >
      <div className="kk-stack">
        <textarea
          id="sandbox-inputs"
          rows={10}
          value={rawInputs}
          onChange={(e) => onRawInputsChange(e.target.value)}
          placeholder="输入文件名或路径，每行一条..."
          aria-label="待测试列表"
          className="kk-textarea kk-mono"
        />

        <div className="rule-token-list" aria-label="快捷样本">
          {QUICK_CHIPS.map((chip) => (
            <button
              key={chip.label}
              type="button"
              className="rule-token-btn"
              onClick={() => onApplyChip(chip)}
            >
              {chip.label}
            </button>
          ))}
        </div>

        <div className="sandbox-input-controls">
          <div className="kk-bar">
            <div className="kk-pill-group" role="group" aria-label="路由模式">
              {(
                [
                  ['mixed', '混合分流'],
                  ['jav', '日区 JAV'],
                  ['cn', '国产洗名'],
                ] as const
              ).map(([mode, label]) => (
                <button
                  key={mode}
                  type="button"
                  aria-pressed={routeMode === mode}
                  className={`kk-pill${routeMode === mode ? ' active' : ''}`}
                  onClick={() => onRouteModeChange(mode)}
                >
                  {label}
                </button>
              ))}
            </div>
          </div>
          <div className="sandbox-input-action-row">
            <div className="sandbox-live-toggle">
              <Toggle
                checked={liveScrape}
                onChange={onLiveScrapeChange}
                label="实时联网刮削 MetaTube"
              />
            </div>
            <Button
              variant="primary"
              className="sandbox-run-btn"
              loading={running}
              onClick={onRun}
            >
              <Play size={14} aria-hidden="true" />
              运行测试
            </Button>
          </div>
        </div>
      </div>
    </SectionCard>
  );
}

interface SandboxResultsCardProps {
  results: SandboxResultItem[];
  running?: boolean;
}

function SandboxResultsCard({
  results,
  running = false,
}: SandboxResultsCardProps) {
  return (
    <SectionCard
      title={
        <span className="kk-bar-group">
          <IconChip icon={<Sparkles size={15} />} tone="coral" size="sm" />
          <span>解析结果</span>
        </span>
      }
      actions={
        <Badge variant="neutral" className="tabular-nums">
          {results.length} 条
        </Badge>
      }
    >
      {running && results.length === 0 ? (
        <div className="sandbox-results-grid">
          <Skeleton style={{ height: '6.25rem' }} />
          <Skeleton style={{ height: '6.25rem' }} />
          <Skeleton style={{ height: '6.25rem' }} />
          <Skeleton style={{ height: '6.25rem' }} />
        </div>
      ) : results.length === 0 ? (
        <EmptyState
          compact
          icon={<FlaskConical size={20} />}
          title="等待运行测试"
        />
      ) : (
        <div className="sandbox-results-scroll">
          <div
            className="sandbox-results-grid"
            data-testid="sandbox-results-list"
          >
            {results.map((r, idx) => {
              const isJav =
                (r.media_type || r.type || 'cn').toLowerCase() === 'jav';
              const num = r.number || r.jav_number || '';
              const suffixUpper = (r.suffix || '').toUpperCase();
              const hasChineseSub =
                Boolean(r.has_chinese_sub) || suffixUpper.includes('C');
              const isUncensored =
                Boolean(r.is_uncensored) || suffixUpper.includes('U');
              const part = r.part || r.part_label || '';
              const scrapedTitle = r.scraped_title || r.movie?.title || '';
              const cleanTitle = r.clean_title || r.title || '';
              const actors = r.actors ?? r.movie?.actors ?? [];
              const provider = r.provider || r.movie?.provider || '';
              const finalPath =
                r.target_path ||
                [r.target_dir, r.target_file].filter(Boolean).join('/');
              const errMsg = r.scrape_error || r.error || r.message;

              return (
                <div key={`${r.input}-${idx}`} className="sandbox-flow-card">
                  <div className="kk-bar">
                    <div className="kk-bar-group">
                      <Badge variant={isJav ? 'coral-solid' : 'brand-solid'}>
                        {isJav ? '日区' : '国产'}
                      </Badge>
                      {num ? <Badge variant="coral">{num}</Badge> : null}
                      {provider ? (
                        <Badge variant="brand">{provider}</Badge>
                      ) : null}
                      {r.confidence ? (
                        <Badge variant="neutral">{r.confidence}</Badge>
                      ) : null}
                      <strong className="kk-truncate">
                        {scrapedTitle || cleanTitle || '—'}
                      </strong>
                    </div>

                    <div className="kk-bar-group">
                      {hasChineseSub ? <Badge variant="ok">中字</Badge> : null}
                      {isUncensored ? <Badge variant="warn">无码</Badge> : null}
                      {part ? <Badge variant="info">分片 {part}</Badge> : null}
                    </div>
                  </div>

                  <div className="kk-mono kk-bar-meta kk-truncate" title={r.input}>
                    {r.input}
                  </div>

                  {actors.length > 0 ? (
                    <div className="kk-bar-meta">
                      演员：{actors.join('、')}
                    </div>
                  ) : null}

                  {finalPath ? (
                    <div className="sandbox-flow-arrow">
                      <CornerDownRight size={14} aria-hidden="true" />
                      <FolderOutput size={14} aria-hidden="true" />
                      <span className="kk-mono">
                        {r.target_dir && r.target_file ? (
                          <>
                            <span className="muted">{r.target_dir}/</span>
                            <strong>{r.target_file}</strong>
                          </>
                        ) : (
                          finalPath
                        )}
                      </span>
                    </div>
                  ) : null}

                  {errMsg ? (
                    <div className="kk-bar-group kk-bar-meta">
                      <AlertTriangle size={13} aria-hidden="true" />
                      <span>{errMsg}</span>
                    </div>
                  ) : null}
                </div>
              );
            })}
          </div>
        </div>
      )}
    </SectionCard>
  );
}

export function SandboxTestTab() {
  const sandbox = useSandboxTest({ autoRunOnMount: true });

  return (
    <div
      className="sandbox-split-test"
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
      />
    </div>
  );
}

export default SandboxTestTab;
