import { useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from 'react';
import { Activity, ArrowRight, Play, Square, Stethoscope, TestTube2 } from 'lucide-react';
import { useToast } from '../components/Toast';
import {
  Badge, Button, Callout, ConfirmDialog, EmptyState, InlineRow, KpiStrip,
  PageHeader, Panel, ProgressBar, Skeleton, Stack, StatusDot, type BadgeVariant,
} from '../components/ui';
import { api } from '../lib/api';
import { actionLabel, formatBytes, formatShortTime, isTruthyFlag, normalizeReviewItem, phaseLabel, routeHintLabel } from '../lib/format';
import type { DashboardResponse, DiagnosticsResult, HistoryItem, LogEntry, NavPage, ReviewItem, RunRecord, SystemStatus } from '../types/api';
import { TypeBadge } from './inbox/shared';

export interface OverviewPageProps {
  status: SystemStatus | null;
  liveLogs?: LogEntry[];
  sseConnected?: boolean;
  dupCount?: number;
  deadlinkCount?: number;
  embyPendingCount?: number;
  learnCount?: number;
  onNavigate: (page: NavPage, subTab?: string) => void;
  onTriggerRun: (dryRun: boolean) => Promise<void>;
  onCancelRun: () => Promise<void>;
  /** 跳转媒体库并聚焦某条入库记录 / 按演员筛选 */
  onOpenLibrary?: (opts: { actor?: string; focusId?: number }) => void;
  /** 跳转待整理并选中某条待确认项 */
  onOpenReview?: (reviewId: number) => void;
  /** 待确认数量变化（入库后同步侧栏角标） */
  onPendingCountChange?: (count: number) => void;
  /** 命令面板「全链路体检」触发：进入页面后自动执行一次体检 */
  autoDiagnose?: boolean;
  onAutoDiagnoseHandled?: () => void;
}

interface ConnCell { key: string; label: string; badge: string; variant: BadgeVariant; detail: string; onAction?: () => void }
interface ActivityRow { key: string; lead: ReactNode; title: string; sub: string; badge: string; variant: BadgeVariant; time: string; onClick: () => void }

const RUN_STATUS_META: Record<string, { label: string; variant: BadgeVariant }> = {
  completed: { label: '已完成', variant: 'ok' },
  success: { label: '已完成', variant: 'ok' },
  running: { label: '运行中', variant: 'brand' },
  cancelled: { label: '已中止', variant: 'warn' },
  failed: { label: '异常', variant: 'danger' },
  error: { label: '异常', variant: 'danger' },
};
const ACTIVITY_ACTIONS = new Set(['ingested', 'dry_run', 'skipped', 'error']);

function reviewSize(item: ReviewItem): string {
  const total = normalizeReviewItem(item).files.reduce((sum, f) => sum + (f.size ?? 0), 0);
  return total > 0 ? formatBytes(total) : '';
}

function historyBadge(item: HistoryItem): { label: string; variant: BadgeVariant } {
  if (item.action === 'ingested') return isTruthyFlag(item.dry_run) ? { label: '干跑预演', variant: 'warn' } : { label: '已入库', variant: 'ok' };
  if (item.action === 'error') return { label: '异常', variant: 'danger' };
  if (item.action === 'dry_run') return { label: actionLabel(item.action), variant: 'warn' };
  return { label: actionLabel(item.action), variant: 'neutral' };
}

function buildConnectivityCells(
  status: SystemStatus | null, data: DashboardResponse, diag: DiagnosticsResult | null,
  diagBusy: boolean, diagError: string, sseConnected: boolean, backendLabel: string,
  metatubeEnabled: boolean, onOpenStorage: () => void, onRunDiagnostics: () => void,
): ConnCell[] {
  const storageCell = (): ConnCell => {
    if (diagBusy) return { key: 'storage', label: '存储后端', badge: '探测中…', variant: 'neutral', detail: `${backendLabel} 检测中` };
    if (diag) return { key: 'storage', label: '存储后端', badge: diag.storage.ok ? '在线' : '异常', variant: diag.storage.ok ? 'ok' : 'danger', detail: diag.storage.ok ? `${backendLabel} · ${diag.storage.latency_ms} ms` : diag.storage.message || `${backendLabel} 连接失败` };
    if (!status?.configured) return { key: 'storage', label: '存储后端', badge: '未配置', variant: 'warn', detail: '前往配置存储 →', onAction: onOpenStorage };
    return { key: 'storage', label: '存储后端', badge: data.storage_ok ? '在线' : '离线', variant: data.storage_ok ? 'ok' : 'danger', detail: `${backendLabel} · ${data.storage_ok ? '连接正常' : '连接异常'}` };
  };
  const metatubeCell = (): ConnCell => {
    if (!metatubeEnabled) return { key: 'metatube', label: 'MetaTube', badge: '未启用', variant: 'neutral', detail: '仅使用本地规则' };
    if (diagBusy) return { key: 'metatube', label: 'MetaTube', badge: '探测中…', variant: 'neutral', detail: '检测刮削服务' };
    if (diag) {
      if (!diag.metatube_service.ok) return { key: 'metatube', label: 'MetaTube', badge: '离线', variant: 'danger', detail: diag.metatube_service.message || '服务不可达' };
      if (!diag.metatube_scrape.ok) return { key: 'metatube', label: 'MetaTube', badge: '刮削异常', variant: 'warn', detail: `${diag.metatube_service.providers_count} 个源 · 刮削受限` };
      return { key: 'metatube', label: 'MetaTube', badge: '在线', variant: 'ok', detail: `${diag.metatube_service.providers_count} 个源 · ${diag.metatube_service.latency_ms} ms` };
    }
    return { key: 'metatube', label: 'MetaTube', badge: data.metatube_ok ? '在线' : '离线', variant: data.metatube_ok ? 'ok' : 'danger', detail: data.metatube_ok ? '服务可达' : '服务离线' };
  };
  const diagOk = Boolean(diag && diag.storage.ok && (!metatubeEnabled || (diag.metatube_service.ok && diag.metatube_scrape.ok)) && diag.ffmpeg.ok);
  const diagCell: ConnCell = diagBusy
    ? { key: 'diag', label: '链路体检', badge: '体检中…', variant: 'brand', detail: '正在校验全链路依赖' }
    : diag
      ? { key: 'diag', label: '链路体检', badge: diagOk ? '通过' : '发现异常', variant: diagOk ? 'ok' : 'warn', detail: `${formatShortTime(diag.checked_at)} · FFmpeg ${diag.ffmpeg.ok ? '就绪' : '不可用'}${diag.ai.enabled ? (diag.ai.configured ? ' · AI 就绪' : ' · AI 未配置') : ''}` }
      : diagError
        ? { key: 'diag', label: '链路体检', badge: '失败', variant: 'danger', detail: diagError }
        : { key: 'diag', label: '链路体检', badge: '待检测', variant: 'neutral', detail: '立即快速检测', onAction: onRunDiagnostics };
  return [
    storageCell(), metatubeCell(),
    { key: 'sse', label: '实时事件流', badge: sseConnected ? '已连接' : '重连中', variant: sseConnected ? 'ok' : 'warn', detail: sseConnected ? '状态与进度实时同步' : '等待 SSE 自动恢复' },
    diagCell,
  ];
}

function buildActivityRows(
  latestRun: RunRecord | null, pendingItems: ReviewItem[], recentHistory: HistoryItem[],
  onOpenRuns: () => void, onOpenReview: (id: number) => void, onOpenLibrary: (id: number) => void,
): ActivityRow[] {
  const rows: ActivityRow[] = [];
  if (latestRun) {
    const meta = RUN_STATUS_META[(latestRun.status || '').toLowerCase()] ?? { label: latestRun.status || '未知', variant: 'warn' as BadgeVariant };
    rows.push({
      key: `run-${latestRun.id}`,
      lead: (<><Badge className="mono">#{latestRun.id}</Badge><Badge variant={latestRun.mode === 'dry_run' ? 'warn' : 'brand'}>{latestRun.mode === 'dry_run' ? '干跑' : '正式'}</Badge></>),
      title: '最近一轮运行摘要',
      sub: `日区 ${latestRun.jav_count} · 国产 ${latestRun.cn_count} · 待确认 ${latestRun.review_count} · 跳过 ${latestRun.skipped_count}${latestRun.error_msg ? ` · ${latestRun.error_msg}` : ''}`,
      badge: meta.label, variant: meta.variant, time: formatShortTime(latestRun.finished_at || latestRun.started_at), onClick: onOpenRuns,
    });
  }
  const budget = latestRun ? 7 : 8;
  const pendingTake = Math.min(pendingItems.length, Math.max(4, budget - recentHistory.length));
  for (const item of pendingItems.slice(0, pendingTake)) {
    const norm = normalizeReviewItem(item);
    rows.push({
      key: `review-${item.id}`,
      lead: (<><TypeBadge type={norm.effectiveType} />{norm.effectiveNumber ? <span className="badge mono">{norm.effectiveNumber}{item.jav_suffix ? `-${item.jav_suffix.replace(/^-/, '')}` : ''}</span> : null}</>),
      title: item.source_name,
      sub: [routeHintLabel(item.route_hint), reviewSize(item), item.reason].filter(Boolean).join(' · '),
      badge: '待确认', variant: 'warn', time: formatShortTime(item.updated_at || item.created_at), onClick: () => onOpenReview(item.id),
    });
  }
  for (const item of recentHistory.slice(0, budget - Math.min(pendingItems.length, pendingTake))) {
    const actors = Array.isArray(item.jav_actors) ? item.jav_actors.filter(Boolean).join('、') : '';
    const hb = historyBadge(item);
    rows.push({
      key: `history-${item.id}`,
      lead: (<><TypeBadge type={item.media_type} />{item.jav_number ? <span className="badge mono">{item.jav_number}</span> : null}</>),
      title: item.jav_title || item.original_name,
      sub: [actors, item.jav_provider, item.message].filter(Boolean).join(' · ') || item.original_name,
      badge: hb.label, variant: hb.variant, time: formatShortTime(item.ts), onClick: () => onOpenLibrary(item.id),
    });
  }
  return rows;
}

export function OverviewPage({
  status: liveStatus, sseConnected = false, dupCount = 0, deadlinkCount = 0, embyPendingCount = 0, learnCount = 0,
  onNavigate, onTriggerRun, onCancelRun, onOpenLibrary, onOpenReview, onPendingCountChange,
  autoDiagnose = false, onAutoDiagnoseHandled,
}: OverviewPageProps) {
  const toast = useToast();
  const [data, setData] = useState<DashboardResponse | null>(null);
  const [loadFailed, setLoadFailed] = useState(false);
  const [pendingItems, setPendingItems] = useState<ReviewItem[]>([]);
  const [latestRun, setLatestRun] = useState<RunRecord | null>(null);
  const [diag, setDiag] = useState<DiagnosticsResult | null>(null);
  const [diagBusy, setDiagBusy] = useState(false);
  const [diagError, setDiagError] = useState('');
  const [triggerBusy, setTriggerBusy] = useState<'dry' | 'live' | 'cancel' | null>(null);
  const [confirmLiveOpen, setConfirmLiveOpen] = useState(false);

  const wasRunningRef = useRef(false);
  const lastObservedRunRef = useRef<string | number | null>(null);
  const diagBusyRef = useRef(false);
  const onPendingCountChangeRef = useRef(onPendingCountChange);
  onPendingCountChangeRef.current = onPendingCountChange;

  const loadOverview = useCallback(async () => {
    try {
      const [res, reviewRes, runsRes] = await Promise.all([
        api.getDashboard(),
        api.listReview('pending').catch(() => null),
        api.getRuns(1).catch(() => null),
      ]);
      setData(res);
      setLoadFailed(false);
      onPendingCountChangeRef.current?.(res.totals?.pending_review ?? 0);
      if (reviewRes) setPendingItems(Array.isArray(reviewRes.items) ? reviewRes.items : []);
      if (runsRes) setLatestRun(Array.isArray(runsRes.items) ? (runsRes.items[0] ?? null) : null);
    } catch (err) {
      setLoadFailed(true);
      toast.error('加载概览失败', err instanceof Error ? err.message : undefined);
    }
  }, [toast]);

  useEffect(() => { void loadOverview(); }, [loadOverview]);

  useEffect(() => {
    if (!liveStatus) return;
    const finishedRun = wasRunningRef.current && !liveStatus.running;
    const runAtChanged = lastObservedRunRef.current !== null && liveStatus.last_run_at !== lastObservedRunRef.current;
    wasRunningRef.current = liveStatus.running;
    if (liveStatus.last_run_at !== undefined) lastObservedRunRef.current = liveStatus.last_run_at;
    if (finishedRun || runAtChanged) void loadOverview();
  }, [liveStatus, loadOverview]);

  const status = liveStatus ?? data?.status ?? null;
  const metatubeEnabled = status?.metatube_enabled ?? true;

  const runDiagnostics = useCallback(async () => {
    if (diagBusyRef.current) return;
    diagBusyRef.current = true;
    setDiagBusy(true);
    setDiagError('');
    try {
      const res = await api.runDiagnostics();
      setDiag(res);
      const failed: string[] = [];
      if (!res.storage.ok) failed.push('云盘存储');
      if (metatubeEnabled) {
        if (!res.metatube_service.ok) failed.push('MetaTube 服务');
        else if (!res.metatube_scrape.ok) failed.push('MetaTube 刮削');
      }
      if (!res.ffmpeg.ok) failed.push('FFmpeg');
      if (failed.length === 0) toast.success('全链路体检通过', '存储、MetaTube、FFmpeg 均正常');
      else toast.warning('体检发现异常', failed.join('、'));
    } catch (err) {
      const msg = err instanceof Error ? err.message : '体检请求失败';
      setDiagError(msg);
      toast.error('全链路体检失败', msg);
    } finally {
      diagBusyRef.current = false;
      setDiagBusy(false);
    }
  }, [metatubeEnabled, toast]);

  useEffect(() => {
    if (!autoDiagnose) return;
    onAutoDiagnoseHandled?.();
    void runDiagnostics();
  }, [autoDiagnose, onAutoDiagnoseHandled, runDiagnostics]);

  const recentHistory = useMemo(() => (data?.recent ?? []).filter((it) => ACTIVITY_ACTIONS.has(it.action)), [data]);
  const runEngineAction = async (kind: 'dry' | 'live' | 'cancel', fn: () => Promise<void>) => {
    setTriggerBusy(kind);
    try { await fn(); } finally { setTriggerBusy(null); }
  };
  const openLibrary = (focusId?: number) => (onOpenLibrary ? onOpenLibrary(focusId !== undefined ? { focusId } : {}) : onNavigate('library'));
  const openReview = (id: number) => (onOpenReview ? onOpenReview(id) : onNavigate('inbox', 'queue'));

  if (!data && !loadFailed) return <><PageHeader title="概览" meta="运行状态、待办积压与最近动态" /><Skeleton size="banner" panel /><Skeleton size="hero" panel /><Skeleton size="xl" panel /></>;
  if (!data) return <><PageHeader title="概览" meta="运行状态、待办积压与最近动态" /><Panel><EmptyState compact icon={<Activity size={20} />} title="概览数据加载失败" description="请检查服务状态后重试。" actions={<Button size="sm" variant="primary" onClick={() => void loadOverview()}>重试</Button>} /></Panel></>;

  const isRunning = Boolean(status?.running);
  const backendLabel = (status?.backend || '').toUpperCase() || '云盘';
  const pendingCount = data.totals?.pending_review ?? 0;
  const [processed, totalItems, opsUsed, maxOps] = [status?.processed ?? 0, status?.total ?? 0, status?.ops_used ?? 0, status?.max_ops ?? 0];
  const itemPct = totalItems > 0 ? Math.min(100, Math.round((processed / totalItems) * 100)) : isRunning ? 8 : 0;
  const opsPct = maxOps > 0 ? Math.min(100, Math.round((opsUsed / maxOps) * 100)) : 0;
  const engineTone: 'ok' | 'warn' | 'danger' = status?.last_error ? 'danger' : status?.configured === false ? 'warn' : 'ok';
  const engineTitle = isRunning ? `运行中 · ${phaseLabel(status?.phase ?? '')}` : status?.last_error ? '运行异常' : status && !status.configured ? '待配置存储' : '引擎就绪';
  const scheduleText = `上次运行 ${formatShortTime(status?.last_run_at)} · ${status?.scheduler_enabled ? `下次 ${formatShortTime(status.next_run_at)}` : '手动触发模式'}`;

  const makeKpi = (key: string, label: string, count: number, tone: string | undefined, foot: string, onClick: () => void) => ({
    key, label,
    value: <button type="button" className={tone} onClick={onClick}>{count}</button>,
    foot: <button type="button" className="text-button" onClick={onClick}>{foot}<ArrowRight size={13} aria-hidden="true" /></button>,
  });
  const kpiItems = [
    makeKpi('pending', '待确认', pendingCount, pendingCount > 0 ? 'u-warn' : undefined, pendingCount > 0 ? '去核验处理' : '待确认队列', () => onNavigate('inbox', 'queue')),
    makeKpi('learn', '学习建议', learnCount, learnCount > 0 ? 'u-cn' : undefined, '审核特征词', () => onNavigate('inbox', 'learn')),
    makeKpi('duplicates', '重复检测', dupCount, dupCount > 0 ? 'u-accent' : undefined, dupCount > 0 ? '处理重复组' : '查看查重', () => onNavigate('governance', 'duplicates')),
    {
      key: 'assets', label: '待治资产',
      value: <button type="button" className={deadlinkCount > 0 ? 'u-danger' : embyPendingCount > 0 ? 'u-warn' : undefined} onClick={() => onNavigate('governance', deadlinkCount > 0 || embyPendingCount === 0 ? 'deadlinks' : 'emby')}>{deadlinkCount + embyPendingCount}</button>,
      foot: <InlineRow gap="2" wrap><button type="button" className="text-button" onClick={() => onNavigate('governance', 'deadlinks')}>死链 {deadlinkCount}</button><span className="t-meta" aria-hidden="true">·</span><button type="button" className="text-button" onClick={() => onNavigate('governance', 'emby')}>Emby {embyPendingCount}</button></InlineRow>,
    },
  ];
  const progressBars = [
    ...(isRunning ? [{ label: '条目处理进度', text: `${processed} / ${totalItems}`, value: itemPct, tone: 'accent' as const }] : []),
    { label: '风控操作配额', text: `${opsUsed} / ${maxOps > 0 ? maxOps : '∞'}`, value: opsPct, tone: (opsPct >= 85 ? 'warn' : 'accent') as 'warn' | 'accent' },
  ];

  const connectivityCells = buildConnectivityCells(status, data, diag, diagBusy, diagError, sseConnected, backendLabel, metatubeEnabled, () => onNavigate('settings', 'storage'), () => void runDiagnostics());
  const activityRows = buildActivityRows(latestRun, pendingItems, recentHistory, () => onNavigate('ops', 'runs'), openReview, (id) => openLibrary(id));

  return (
    <>
      <PageHeader
        title="概览"
        meta="运行状态、待办积压与最近动态"
        actions={
          isRunning ? (
            <Button variant="danger" loading={triggerBusy === 'cancel'} disabled={triggerBusy !== null} onClick={() => void runEngineAction('cancel', onCancelRun)}><Square aria-hidden="true" />安全中止</Button>
          ) : (
            <>
              <Button loading={triggerBusy === 'dry'} disabled={triggerBusy !== null} onClick={() => void runEngineAction('dry', () => onTriggerRun(true))}><TestTube2 aria-hidden="true" />干跑预览</Button>
              <Button variant="primary" loading={triggerBusy === 'live'} disabled={triggerBusy !== null} onClick={() => setConfirmLiveOpen(true)}><Play aria-hidden="true" />立即整理</Button>
            </>
          )
        }
      />

      <Panel flush><KpiStrip items={kpiItems} /></Panel>

      <Panel
        title="运行状态与连通性"
        actions={
          <>
            <Button size="sm" loading={diagBusy} onClick={() => void runDiagnostics()}><Stethoscope size={13} aria-hidden="true" />{diagBusy ? '体检中…' : '快速体检'}</Button>
            <Button size="sm" variant="ghost" onClick={() => onNavigate('ops', 'health')}>前往系统体检 →</Button>
          </>
        }
        flush
      >
        <div className="field-grid u-p-5 u-items-center">
          <div className="engine-state">
            <StatusDot tone={engineTone} live={isRunning} />
            <div className="u-min-w-0">
              <InlineRow gap="2" wrap className="engine-title">
                <span>{engineTitle}</span>
                <Badge variant={status?.dry_run ? 'warn' : 'ok'}>{status?.dry_run ? '干跑' : '正式'}</Badge>
                <Badge variant={status?.scheduler_enabled ? 'brand' : 'neutral'}>{status?.scheduler_enabled ? '定时调度' : '手动模式'}</Badge>
              </InlineRow>
              <div className="t-meta u-mt-1">
                {status && !status.configured ? (<>尚未配置云盘存储 · <button type="button" className="text-button" onClick={() => onNavigate('settings', 'storage')}>前往设置</button></>) : scheduleText}
              </div>
            </div>
          </div>

          <Stack gap="2">
            {progressBars.map((bar) => (
              <div key={bar.label}>
                <InlineRow justify="between" className="u-mb-1"><span className="t-label">{bar.label}</span><span className="t-label mono tnum">{bar.text}</span></InlineRow>
                <ProgressBar value={bar.value} tone={bar.tone} minVisible ariaLabel={bar.label} />
              </div>
            ))}
          </Stack>
        </div>

        {status?.last_error ? <div className="u-px-5 u-py-2 u-border-t"><Callout tone="danger" role="alert">{status.last_error}</Callout></div> : null}

        <div className="u-grid-auto u-gap-4 u-p-5 u-border-t">
          {connectivityCells.map((cell) => (
            <div className="u-grid u-gap-1 u-min-w-0" key={cell.key}>
              <InlineRow justify="between" gap="2"><span className="t-label">{cell.label}</span><Badge variant={cell.variant}>{cell.badge}</Badge></InlineRow>
              <div className="t-meta trunc" title={cell.detail}>
                {cell.onAction ? <button type="button" className="text-button" onClick={cell.onAction}>{cell.detail}</button> : cell.detail}
              </div>
            </div>
          ))}
        </div>
      </Panel>

      <Panel
        title="最近动态"
        actions={<><Button size="sm" variant="ghost" onClick={() => onNavigate('ops', 'runs')}>运行记录</Button><Button size="sm" variant="ghost" onClick={() => openLibrary()}>查看全部记录 →</Button></>}
        flush
      >
        {activityRows.length === 0 ? (
          <div className="u-p-4"><EmptyState compact icon={<Activity size={20} />} title="暂无最近动态" description="配置存储后点击右上角「干跑预览」或「立即整理」，动态将显示在这里。" /></div>
        ) : (
          <div className="list">
            {activityRows.map((row) => (
              <button type="button" className="row" key={row.key} onClick={row.onClick}>
                <div className="row-main">
                  <div className="row-title">{row.lead}<span className="t-item trunc" title={row.title}>{row.title}</span></div>
                  <div className="t-meta trunc" title={row.sub}>{row.sub}</div>
                </div>
                <div className="row-act"><Badge variant={row.variant}>{row.badge}</Badge><span className="t-meta mono tnum">{row.time}</span></div>
              </button>
            ))}
          </div>
        )}
      </Panel>

      <ConfirmDialog
        open={confirmLiveOpen}
        title="确认立即整理"
        tone="warning"
        confirmLabel="立即整理"
        busyLabel="正在启动…"
        busy={triggerBusy === 'live'}
        description={`确定立即执行一次正式整理吗？引擎将扫描 ${backendLabel} 收件箱并执行刮削、重命名与归档操作。`}
        detail="如仅需模拟预览而不移动文件，请取消并点击「干跑预览」。"
        onCancel={() => { if (triggerBusy !== 'live') setConfirmLiveOpen(false); }}
        onConfirm={async () => { await runEngineAction('live', () => onTriggerRun(false)); setConfirmLiveOpen(false); }}
      />
    </>
  );
}
