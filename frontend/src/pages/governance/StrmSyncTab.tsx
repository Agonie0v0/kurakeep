import { useCallback, useEffect, useMemo, useState } from 'react';
import {
  Activity,
  AlertTriangle,
  Eye,
  FolderOpen,
  Link2,
  Play,
  RefreshCw,
  Settings as SettingsIcon,
  Square,
  X,
} from 'lucide-react';
import { DirPickerDialog } from '../../components/DirPickerDialog';
import { InlineTaskProgress, useBgTask } from '../../components/InlineTaskProgress';
import { useToast } from '../../components/Toast';
import {
  Badge,
  type BadgeVariant,
  Button,
  Callout,
  ConfirmDialog,
  EmptyState,
  InlineRow,
  Panel,
  ProgressBar,
  Segmented,
  Skeleton,
  Stack,
  TableWrap,
} from '../../components/ui';
import { api } from '../../lib/api';
import { formatShortTime, formatTimestamp } from '../../lib/format';
import type {
  BgTaskSnapshot,
  NavPage,
  PublicAppConfig,
  StrmContentMode,
  StrmLayoutMode,
  StrmPlayTrace,
  StrmPlaybackMode,
  StrmStatusResponse,
  StrmSyncProgress,
  StrmSyncResult,
  SystemStatus,
} from '../../types/api';
import { resolveFallbackCategories } from '../settings/StorageSection';
import { Block, Field, TextInput } from '../settings/fields';
import { getErrorMessage } from './shared';

const SYNC_SOURCE_OPTIONS = [
  { value: 'index', label: '本地索引模式（0 云端请求）' },
  { value: 'storage', label: '云端扫描模式（可指定目录）' },
] as const;

function layoutModeLabel(mode: StrmLayoutMode | string): string {
  switch (mode) {
    case 'flat_legacy':
      return '兼容旧平铺';
    case 'prefix_map':
      return '自定义前缀映射';
    default:
      return '按分类保留子目录';
  }
}

function contentModeLabel(mode: StrmContentMode | string): string {
  switch (mode) {
    case 'path_replace':
      return '本地挂载路径映射';
    case 'url_prefix':
      return '自定义 HTTP URL 前缀';
    default:
      return 'KuraKeep 302 直链';
  }
}

function playbackModeLabel(mode: StrmPlaybackMode | string): string {
  return mode === 'proxy' ? '服务端代理兜底' : '302 直链重定向';
}

function formatFallbackReason(reason?: string): string {
  const normalized = (reason ?? '').trim();
  switch (normalized) {
    case 'ua_mismatch':
      return 'CD2 直链绑定了服务端 User-Agent，与播放器不一致，已自动降级为代理中转 (ua_mismatch)';
    case 'auth_header_and_ua_mismatch':
      return 'CD2 直链需要服务端鉴权头且 User-Agent 不一致，已自动降级为代理中转 (auth_header_and_ua_mismatch)';
    case 'auth_header_required':
      return 'CD2 直链需要服务端鉴权头，已自动降级为代理中转 (auth_header_required)';
    case '':
      return 'CD2 直链自动降级为代理中转';
    default:
      return `自动降级原因：${normalized}`;
  }
}

function isProxyPlayTrace(tr: StrmPlayTrace): boolean {
  const mode = (tr.mode || '').trim().toLowerCase();
  return mode === 'proxy' || mode === 'proxy_fallback';
}

function resolvePlayModeBadge(tr: StrmPlayTrace): {
  label: string;
  variant: BadgeVariant;
  title?: string;
} {
  const mode = (tr.mode || '').trim().toLowerCase();
  const hasFallback = Boolean((tr.fallback_reason ?? '').trim());
  if (mode === 'proxy_fallback' || (mode === 'proxy' && hasFallback)) {
    return {
      label: '代理降级',
      variant: 'warn',
      title: formatFallbackReason(tr.fallback_reason),
    };
  }
  if (mode === 'redirect' || mode === '302') {
    return { label: '302 直连', variant: 'ok' };
  }
  if (mode === 'proxy') {
    return { label: '代理中转', variant: 'info' };
  }
  if (mode === 'local') {
    return { label: '本地直读', variant: 'neutral' };
  }
  return { label: tr.mode || '未知', variant: 'neutral' };
}

function resolveStatusBadgeVariant(statusCode: number): BadgeVariant {
  if (statusCode >= 200 && statusCode < 400) return 'ok';
  if (statusCode >= 400) return 'danger';
  return 'neutral';
}

function extractStrmSyncResult(snap: BgTaskSnapshot | null): StrmSyncResult | null {
  const raw = snap?.meta?.result;
  if (!raw || typeof raw !== 'object') return null;
  const candidate = raw as Partial<StrmSyncResult>;
  if (!candidate.stats || typeof candidate.stats !== 'object') return null;
  return candidate as StrmSyncResult;
}

export interface StrmSyncTabProps {
  config?: PublicAppConfig | null;
  onNavigate?: (page: NavPage, subTab?: string) => void;
  onOpenConfig?: () => void;
  status?: SystemStatus | null;
  liveProgress?: StrmSyncProgress | null;
  onCancelRun?: () => Promise<void>;
}

export function StrmSyncTab({
  config,
  onNavigate,
  onOpenConfig,
  status,
  liveProgress,
  onCancelRun,
}: StrmSyncTabProps) {
  const toast = useToast();
  const [statusData, setStatusData] = useState<StrmStatusResponse | null>(null);
  const [loading, setLoading] = useState(true);
  const [source, setSource] = useState<'index' | 'storage'>('index');
  const [targetDir, setTargetDir] = useState('');
  const [dirPickerOpen, setDirPickerOpen] = useState(false);
  const [cleanOrphans, setCleanOrphans] = useState(false);
  const [starting, setStarting] = useState(false);
  const [cancelling, setCancelling] = useState(false);
  const [confirmCleanOpen, setConfirmCleanOpen] = useState(false);
  const [syncResult, setSyncResult] = useState<StrmSyncResult | null>(null);

  const quickTargetDirs = useMemo(() => {
    if (!config) return [];
    const seen = new Set<string>();
    const out: { label: string; dir: string }[] = [];
    for (const cat of resolveFallbackCategories(config)) {
      const dir = (cat.library_dir ?? '').trim();
      if (!cat.enabled || !dir || seen.has(dir)) continue;
      seen.add(dir);
      out.push({ label: cat.name || cat.id, dir });
    }
    for (const extra of config.strm?.extra_sync_dirs ?? []) {
      const dir = (extra.cloud_dir ?? '').trim();
      if (!extra.enabled || !dir || seen.has(dir)) continue;
      seen.add(dir);
      out.push({ label: extra.name || dir, dir });
    }
    return out;
  }, [config]);

  const loadStatus = useCallback(async () => {
    setLoading(true);
    try {
      const res = await api.getStrmStatus();
      setStatusData(res);
    } catch (err) {
      toast.error('读取 STRM 状态失败', getErrorMessage(err));
    } finally {
      setLoading(false);
    }
  }, [toast]);

  const strmTask = useBgTask('strm_sync', {
    onFinished: (snap) => {
      const res = extractStrmSyncResult(snap);
      if (res) {
        setSyncResult(res);
      }
      if (snap.status === 'failed') {
        toast.error('STRM 同步失败', snap.message || snap.errors?.[0]);
      } else if (snap.status === 'cancelled') {
        toast.warning('STRM 同步已停止', snap.message);
      } else if (res?.incomplete) {
        toast.warning(
          res.dry_run ? '试运行预览完成（扫描不完整）' : 'STRM 同步完成（扫描不完整）',
          '已自动跳过孤儿清理以防止误删。',
        );
      } else if (snap.failed > 0 || (snap.errors?.length ?? 0) > 0) {
        toast.warning('STRM 同步完成（存在错误）', snap.message);
      } else if (res) {
        toast.success(
          res.dry_run ? 'STRM 试运行预览完成' : 'STRM 同步完成',
          `新增 ${res.stats.created} · 更新 ${res.stats.updated} · 未变 ${res.stats.unchanged} · 清理 ${res.stats.orphans_removed}`,
        );
      } else {
        toast.success('STRM 同步完成', snap.message);
      }
      void loadStatus();
    },
  });

  // Restore structured result if navigating back after a completed background sync.
  useEffect(() => {
    if (!strmTask.running && strmTask.task && !syncResult) {
      const res = extractStrmSyncResult(strmTask.task);
      if (res) setSyncResult(res);
    }
  }, [strmTask.running, strmTask.task, syncResult]);

  const isBgStrmRunning = Boolean(
    status?.running &&
      (status.phase === 'strm_sync' ||
        status.active_task === 'STRM 同步' ||
        (status.phase === 'cancelling' && status.active_task === 'STRM 同步')),
  );
  const isSyncActive = strmTask.running || isBgStrmRunning;
  const isCancelling =
    strmTask.cancelling || cancelling || (isBgStrmRunning && status?.phase === 'cancelling');
  const otherTaskBusy = Boolean(status?.running && !isBgStrmRunning && !strmTask.running);

  const mergedBgTask = useMemo<BgTaskSnapshot | null>(() => {
    const t = strmTask.task;
    if (!t) return null;
    if (!t.running || !liveProgress) return t;
    return {
      ...t,
      total: t.total > 0 ? t.total : liveProgress.total,
      done: t.total > 0 ? t.done : liveProgress.current,
      current: t.current || liveProgress.target,
      message: t.message || liveProgress.message,
    };
  }, [strmTask.task, liveProgress]);

  const hasBgTaskBanner = Boolean(mergedBgTask && mergedBgTask.status !== 'idle');

  const handleStopSync = async () => {
    if (!onCancelRun || isCancelling) return;
    setCancelling(true);
    try {
      await onCancelRun();
    } finally {
      setCancelling(false);
    }
  };

  useEffect(() => {
    void loadStatus();
  }, [loadStatus]);

  const executeSync = async (dryRun: boolean) => {
    if (starting || isSyncActive) return;
    setStarting(true);
    setConfirmCleanOpen(false);
    try {
      const snap = await api.startStrmSync({
        source,
        dry_run: dryRun,
        clean_orphans: cleanOrphans,
        target_dir: targetDir.trim() || undefined,
      });
      setSyncResult(null);
      strmTask.adopt(snap);
      toast.info(
        dryRun ? '已启动 STRM 试运行预览' : '已启动后台 STRM 同步',
        '可在当前页面查看进度，或自由切换其他页面',
      );
    } catch (err) {
      toast.error(
        dryRun ? 'STRM 试运行预览启动失败' : 'STRM 同步启动失败',
        getErrorMessage(err),
      );
    } finally {
      setStarting(false);
    }
  };

  if (loading && !statusData) {
    return (
      <div className="stack">
        <Skeleton size="banner" panel />
        <Skeleton size="tall" panel />
      </div>
    );
  }

  if (!statusData || !statusData.enabled) {
    return (
      <div className="stack" data-testid="gov-strm-page">
        <Panel className="crystal-lens">
          <EmptyState
            icon={<Link2 size={20} />}
            title="原生 STRM 生成与 302 播放尚未启用"
            description="开启后可根据媒体库索引或云盘目录批量生成本地 .strm 文件，并自动同步伴生字幕与签名 302 播放地址。"
            actions={
              onOpenConfig || onNavigate ? (
                <Button
                  size="sm"
                  variant="primary"
                  onClick={() => {
                    if (onOpenConfig) onOpenConfig();
                    else onNavigate?.('strm', 'config');
                  }}
                >
                  <SettingsIcon size={14} aria-hidden="true" />
                  前往 STRM 与 302 配置
                </Button>
              ) : undefined
            }
          />
        </Panel>
      </div>
    );
  }

  const lastSync = statusData.last_sync;
  const progressPct =
    liveProgress && liveProgress.total > 0
      ? Math.round((liveProgress.current / liveProgress.total) * 100)
      : 0;

  const recentPlays = [...(statusData.recent_plays ?? [])]
    .sort((a, b) => (b.ts || 0) - (a.ts || 0))
    .slice(0, 20);
  const playMetrics = statusData.play_metrics;
  const totalPlayRequests = playMetrics?.total_requests ?? recentPlays.length;
  const metricCacheHits =
    playMetrics?.cache_hits ?? recentPlays.filter((tr) => tr.cached).length;
  const proxyFallbacks =
    playMetrics?.proxy_fallbacks ??
    recentPlays.filter(
      (tr) =>
        (tr.mode || '').toLowerCase() === 'proxy_fallback' ||
        ((tr.mode || '').toLowerCase() === 'proxy' &&
          Boolean((tr.fallback_reason ?? '').trim())),
    ).length;
  const avgResolveMs =
    playMetrics?.avg_resolve_ms ??
    (recentPlays.length > 0
      ? Math.round(
          recentPlays.reduce((acc, tr) => acc + (tr.resolve_ms || 0), 0) /
            recentPlays.length,
        )
      : 0);

  const proxyTracesWithTtfb = recentPlays.filter(
    (tr) => typeof tr.ttfb_ms === 'number' && (tr.ttfb_ms > 0 || isProxyPlayTrace(tr)),
  );
  const hasProxyData =
    proxyFallbacks > 0 ||
    (playMetrics?.avg_ttfb_ms ?? 0) > 0 ||
    recentPlays.some(isProxyPlayTrace);
  const avgTtfbMs =
    playMetrics && (playMetrics.avg_ttfb_ms > 0 || (hasProxyData && proxyTracesWithTtfb.length > 0))
      ? Math.round(playMetrics.avg_ttfb_ms)
      : proxyTracesWithTtfb.length > 0
        ? Math.round(
            proxyTracesWithTtfb.reduce((acc, tr) => acc + (tr.ttfb_ms ?? 0), 0) /
              proxyTracesWithTtfb.length,
          )
        : null;

  const cacheTotalQueries =
    statusData.cache_stats.hits + statusData.cache_stats.misses;
  const cacheHitRatePct =
    totalPlayRequests > 0
      ? Math.round((metricCacheHits / totalPlayRequests) * 100)
      : cacheTotalQueries > 0
        ? Math.round((statusData.cache_stats.hits / cacheTotalQueries) * 100)
        : null;

  const slowDiagnosis =
    proxyFallbacks > 0
      ? {
          title: '检测到 CD2 直链自动降级为代理中转',
          message:
            '检测到 CD2 直链因 User-Agent 不一致自动降级为代理中转，首次播放时 Emby 的 ffprobe 探测会经过服务器转发；再次播放同影片会直接命中直链缓存明显提速。',
        }
      : totalPlayRequests > 0 && avgResolveMs >= 1500
        ? {
            title: '直链解析平均耗时偏高',
            message:
              '直链解析平均耗时偏高，通常发生在冷门目录首次向 CD2 / 网盘查询直链时，缓存命中后可降至毫秒级。',
          }
        : null;

  return (
    <div className="stack" data-testid="gov-strm-page">
      <div className="kk-bar">
        <InlineRow gap="2" wrap>
          <Badge variant={statusData.output_root_writable ? 'ok' : 'danger'}>
            {statusData.output_root_writable ? '输出目录可写' : '输出目录不可写'}
          </Badge>
          <Badge variant="neutral">{layoutModeLabel(statusData.layout_mode)}</Badge>
          <Badge variant="neutral">{contentModeLabel(statusData.content_mode)}</Badge>
          {statusData.content_mode === 'kurakeep_302' ? (
            <Badge variant="neutral">
              {playbackModeLabel(statusData.playback_mode)}
            </Badge>
          ) : null}
        </InlineRow>
        <div className="kk-bar-group">
          <Button
            size="sm"
            loading={loading}
            onClick={() => void loadStatus()}
          >
            <RefreshCw size={14} aria-hidden="true" />
            刷新状态
          </Button>
        </div>
      </div>

      {!statusData.output_root_writable ? (
        <Callout tone="danger" role="alert" title="本地 STRM 输出目录不可写">
          <span className="t-meta mono">
            {statusData.output_root_error || statusData.output_root || '未设置有效输出目录'}
          </span>
        </Callout>
      ) : null}

      <div className="strm-sync-grid">
        <Panel title="执行 STRM 同步" className="crystal-lens">
          <Stack gap="3">
            <InlineTaskProgress
              task={mergedBgTask}
              cancelling={strmTask.cancelling}
              onCancel={() => void strmTask.cancel()}
              onDismiss={() => void strmTask.dismiss()}
              unitLabel="个目录"
            />

            <Block>
              <Stack gap="3">
                <Field
                  label="同步模式"
                  hint={
                    source === 'storage'
                      ? '遍历云盘目录核对差异（可发现外部放入云盘的新影片）；建议在下方选择指定目录，避免全盘扫描。'
                      : '直接读取本地媒体库索引一键生成/补齐 .strm，不发起任何云盘 API 请求，秒级完成且零风控。'
                  }
                >
                  <Segmented<'index' | 'storage'>
                    ariaLabel="STRM 同步数据源"
                    className="prism-seg-glass"
                    value={source}
                    options={SYNC_SOURCE_OPTIONS}
                    onChange={setSource}
                  />
                </Field>

                <Field
                  label={
                    source === 'storage'
                      ? '指定云端扫描目录（target_dir，可选）'
                      : '限定云盘目录前缀（target_dir，可选）'
                  }
                  htmlFor="strm-sync-target-dir"
                  hint={
                    source === 'storage'
                      ? '留空将扫描全部已启用分类目录与额外同步目录；点击「选择目录」或快捷按钮后，仅扫描所选目录。'
                      : '留空则同步全部本地索引记录；选择或填写目录后，仅同步该目录前缀下的已索引影片（0 云端请求）。'
                  }
                >
                  <Stack gap="2">
                    <InlineRow gap="2" wrap>
                      <TextInput
                        id="strm-sync-target-dir"
                        mono
                        className="strm-target-input"
                        value={targetDir}
                        disabled={isSyncActive}
                        onChange={(e) => setTargetDir(e.target.value)}
                        placeholder="留空同步全部目录，例如 /115/日区"
                      />
                      <Button
                        size="sm"
                        type="button"
                        disabled={isSyncActive}
                        data-testid="strm-sync-pick-dir-btn"
                        onClick={() => setDirPickerOpen(true)}
                      >
                        <FolderOpen size={14} aria-hidden="true" />
                        选择目录
                      </Button>
                      {targetDir.trim() ? (
                        <Button
                          size="sm"
                          type="button"
                          variant="ghost"
                          disabled={isSyncActive}
                          onClick={() => setTargetDir('')}
                        >
                          <X size={14} aria-hidden="true" />
                          清空
                        </Button>
                      ) : null}
                    </InlineRow>
                    {quickTargetDirs.length > 0 ? (
                      <InlineRow gap="1" wrap>
                        <span className="t-meta">快捷选择：</span>
                        <Button
                          size="xs"
                          type="button"
                          disabled={isSyncActive}
                          variant={targetDir.trim() === '' ? 'secondary' : 'ghost'}
                          onClick={() => setTargetDir('')}
                        >
                          全部目录
                        </Button>
                        {quickTargetDirs.map((item) => (
                          <Button
                            key={item.dir}
                            size="xs"
                            type="button"
                            disabled={isSyncActive}
                            variant={
                              targetDir.trim() === item.dir
                                ? 'secondary'
                                : 'ghost'
                            }
                            title={item.dir}
                            onClick={() => setTargetDir(item.dir)}
                          >
                            {item.label}
                          </Button>
                        ))}
                      </InlineRow>
                    ) : null}
                  </Stack>
                </Field>
              </Stack>
            </Block>

            <label className="u-inline-flex u-items-center u-gap-2 t-item u-pointer">
              <input
                type="checkbox"
                checked={cleanOrphans}
                disabled={isSyncActive}
                onChange={(e) => setCleanOrphans(e.target.checked)}
              />
              <span>同步完成后清理失效孤儿 .strm（仅删本地失效 .strm 与空目录，绝不删除云盘原件）</span>
            </label>

            {!hasBgTaskBanner && isBgStrmRunning ? (
              <Callout
                tone={isCancelling ? 'warn' : 'info'}
                title={isCancelling ? '正在停止 STRM 同步…' : '正在执行 STRM 同步…'}
                actions={
                  onCancelRun ? (
                    <Button
                      size="xs"
                      variant="danger"
                      loading={cancelling}
                      disabled={isCancelling}
                      data-testid="strm-sync-cancel-btn"
                      onClick={() => void handleStopSync()}
                    >
                      <Square size={12} aria-hidden="true" />
                      {isCancelling ? '正在停止…' : '停止同步'}
                    </Button>
                  ) : undefined
                }
              >
                <Stack gap="2">
                  <span className="t-meta">
                    {liveProgress?.message || status?.detail || '正在扫描并对比本地 STRM 树，请稍候…'}
                  </span>
                  {liveProgress?.target ? (
                    <span className="t-meta mono u-break-all">
                      当前：{liveProgress.target}
                    </span>
                  ) : null}
                  {liveProgress && liveProgress.total > 0 ? (
                    <div className="prism-progress">
                      <ProgressBar
                        value={progressPct}
                        minVisible
                        ariaLabel="STRM 同步进度"
                      />
                    </div>
                  ) : null}
                </Stack>
              </Callout>
            ) : otherTaskBusy ? (
              <Callout tone="warn" title={`当前正在执行 ${status?.active_task || '其他任务'}，暂不可启动同步`}>
                <span className="t-meta">
                  {status?.detail || '请等待当前任务完成或中止后再执行 STRM 同步。'}
                </span>
              </Callout>
            ) : null}

            <InlineRow gap="2" wrap>
              <Button
                size="sm"
                loading={starting}
                disabled={isSyncActive || otherTaskBusy}
                data-testid="strm-sync-dryrun-btn"
                onClick={() => void executeSync(true)}
              >
                <Eye size={14} aria-hidden="true" />
                试运行预览（不改文件）
              </Button>
              <Button
                size="sm"
                variant="primary"
                loading={starting}
                disabled={isSyncActive || otherTaskBusy}
                data-testid="strm-sync-run-btn"
                onClick={() => {
                  if (cleanOrphans) {
                    setConfirmCleanOpen(true);
                  } else {
                    void executeSync(false);
                  }
                }}
              >
                <Play size={14} aria-hidden="true" />
                {isSyncActive ? '同步进行中…' : '开始同步'}
              </Button>
            </InlineRow>
          </Stack>
        </Panel>

        <Panel title="运行状态与直链缓存" className="crystal-lens">
          <div className="strm-kpi-grid">
            <div className="strm-kpi-card">
              <span className="t-label">已管理 .strm 文件</span>
              <div className="strm-kpi-val tnum">{statusData.strm_file_count}</div>
              <span className="t-meta mono u-break-all" title={statusData.output_root}>
                {statusData.output_root || '未配置输出目录'}
              </span>
            </div>

            <div className="strm-kpi-card">
              <span className="t-label">302 直链缓存</span>
              <div className="strm-kpi-val tnum">{statusData.cache_stats.size} 条</div>
              <span className="t-meta tnum">
                命中 {statusData.cache_stats.hits} · 未命中 {statusData.cache_stats.misses}
              </span>
            </div>

            <div className="strm-kpi-card">
              <span className="t-label">上次正式同步</span>
              <div className="strm-kpi-val tnum">
                {lastSync?.finished_at ? formatShortTime(lastSync.finished_at) : '尚无记录'}
              </div>
              <span className="t-meta">
                {lastSync
                  ? `${lastSync.source === 'storage' ? '云端扫描' : '本地索引'} · ${lastSync.duration_ms} ms`
                  : '可执行首次试运行预览或正式同步'}
              </span>
            </div>

            <div className="strm-kpi-card">
              <span className="t-label">上次同步摘要</span>
              <div className="strm-kpi-val">
                {lastSync ? (
                  lastSync.error ? (
                    <span className="u-danger">失败</span>
                  ) : lastSync.incomplete ? (
                    <span className="u-warn">不完整</span>
                  ) : (
                    <span className="u-ok">成功</span>
                  )
                ) : (
                  '—'
                )}
              </div>
              <span className="t-meta u-break-word">
                {lastSync
                  ? lastSync.error ||
                    `新增 ${lastSync.created} · 更新 ${lastSync.updated} · 未变 ${lastSync.unchanged} · 清理 ${lastSync.removed}`
                  : '未执行过正式同步'}
              </span>
            </div>
          </div>
        </Panel>
      </div>

      {syncResult ? (
        <Panel
          title={syncResult.dry_run ? '试运行预览结果（未修改磁盘）' : '本次同步结果'}
          className="crystal-lens"
          badge={
            <Badge variant={syncResult.stats.errors > 0 ? 'warn' : 'ok'}>
              {syncResult.dry_run ? '试运行' : '已写入'}
            </Badge>
          }
          data-testid="strm-sync-result"
        >
          <Stack gap="3">
            {syncResult.incomplete ? (
              <Callout
                tone="warn"
                role="alert"
                icon={<AlertTriangle size={16} />}
                title="本次扫描不完整，已自动触发防误删保护并跳过孤儿清理"
              >
                <span className="t-meta">
                  扫描过程中部分目录访问失败或被中断，系统已保留全部既有 .strm 文件，未执行孤儿清理。
                </span>
              </Callout>
            ) : null}

            <div className="health-grid">
              <div className="kv u-gap-1">
                <span className="t-label">扫描视频总数</span>
                <span className="t-item mono tnum">{syncResult.stats.total_videos}</span>
              </div>
              <div className="kv u-gap-1">
                <span className="t-label">新增 .strm</span>
                <span className="t-item mono tnum u-ok">{syncResult.stats.created}</span>
              </div>
              <div className="kv u-gap-1">
                <span className="t-label">更新 .strm</span>
                <span className="t-item mono tnum">{syncResult.stats.updated}</span>
              </div>
              <div className="kv u-gap-1">
                <span className="t-label">未变跳过</span>
                <span className="t-item mono tnum">{syncResult.stats.unchanged}</span>
              </div>
              <div className="kv u-gap-1">
                <span className="t-label">同名碰撞跳过</span>
                <span className="t-item mono tnum u-warn">
                  {syncResult.stats.skipped_collisions}
                </span>
              </div>
              <div className="kv u-gap-1">
                <span className="t-label">伴生字幕同步</span>
                <span className="t-item mono tnum">
                  新增 {syncResult.stats.subtitles_created} · 更新 {syncResult.stats.subtitles_updated} · 未变 {syncResult.stats.subtitles_unchanged} · 跳过 {syncResult.stats.subtitles_skipped}
                </span>
              </div>
              <div className="kv u-gap-1">
                <span className="t-label">孤儿清理</span>
                <span className="t-item mono tnum">{syncResult.stats.orphans_removed}</span>
              </div>
              <div className="kv u-gap-1">
                <span className="t-label">空目录清理</span>
                <span className="t-item mono tnum">{syncResult.stats.empty_dirs_removed}</span>
              </div>
              <div className="kv u-gap-1">
                <span className="t-label">错误数</span>
                <span
                  className={`t-item mono tnum${
                    syncResult.stats.errors > 0 ? ' u-danger' : ''
                  }`}
                >
                  {syncResult.stats.errors}
                </span>
              </div>
            </div>

            {syncResult.collisions && syncResult.collisions.length > 0 ? (
              <Stack gap="2">
                <span className="t-label">同名不同后缀视频碰撞明细（已保留最新/最大版本）</span>
                <TableWrap>
                  <table className="tbl">
                    <thead>
                      <tr>
                        <th>目标 .strm 路径</th>
                        <th>保留文件</th>
                        <th>跳过文件</th>
                        <th>原因</th>
                      </tr>
                    </thead>
                    <tbody>
                      {syncResult.collisions.map((c, idx) => (
                        <tr key={`${c.TargetStrmPath}-${idx}`}>
                          <td className="mono t-meta u-break-all">{c.TargetStrmPath}</td>
                          <td className="mono t-meta u-break-word">{c.Winner.FileName}</td>
                          <td className="mono t-meta u-break-word">{c.Skipped.FileName}</td>
                          <td className="t-meta">{c.Reason}</td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </TableWrap>
              </Stack>
            ) : null}

            {syncResult.warnings && syncResult.warnings.length > 0 ? (
              <Callout tone="warn" title="同步警告">
                <Stack gap="1">
                  {syncResult.warnings.map((w, i) => (
                    <span className="t-meta u-break-word" key={i}>
                      {w}
                    </span>
                  ))}
                </Stack>
              </Callout>
            ) : null}
          </Stack>
        </Panel>
      ) : null}

      <Panel
        title="302 播放延迟诊断"
        icon={<Activity size={16} aria-hidden="true" />}
        className="crystal-lens"
        badge={
          recentPlays.length > 0 ? (
            <Badge variant="neutral">近 {recentPlays.length} 条</Badge>
          ) : undefined
        }
        actions={
          <Button
            size="sm"
            loading={loading}
            onClick={() => void loadStatus()}
          >
            <RefreshCw size={14} aria-hidden="true" />
            刷新
          </Button>
        }
      >
        <Stack gap="3">
          <div className="health-grid">
            <div className="strm-kpi-card">
              <span className="t-label">近期播放请求数</span>
              <div className="strm-kpi-val mono tnum">{totalPlayRequests}</div>
              <span className="t-meta tnum">
                {totalPlayRequests > 0
                  ? `命中 ${metricCacheHits} · 冷查 ${Math.max(0, totalPlayRequests - metricCacheHits)}`
                  : '暂无近期点播请求'}
              </span>
            </div>

            <div className="strm-kpi-card">
              <span className="t-label">直链缓存命中率</span>
              <div className="strm-kpi-val mono tnum">
                {cacheHitRatePct !== null ? `${cacheHitRatePct}%` : '—'}
              </div>
              <span className="t-meta tnum">
                {cacheTotalQueries > 0
                  ? `累计命中 ${statusData.cache_stats.hits} / 总查询 ${cacheTotalQueries}`
                  : totalPlayRequests > 0
                    ? `近期命中 ${metricCacheHits} / ${totalPlayRequests}`
                    : '尚无直链查询'}
              </span>
            </div>

            <div className="strm-kpi-card">
              <span className="t-label">平均直链解析耗时</span>
              <div
                className={`strm-kpi-val mono tnum${
                  totalPlayRequests > 0 && avgResolveMs >= 1500 ? ' u-warn' : ''
                }`}
              >
                {totalPlayRequests > 0 ? `${Math.round(avgResolveMs)} ms` : '—'}
              </div>
              <span className="t-meta">
                {totalPlayRequests > 0 && avgResolveMs >= 1500
                  ? '冷查偏慢，缓存后将显著提速'
                  : '向 CD2 / 网盘解析直链均值'}
              </span>
            </div>

            <div className="strm-kpi-card">
              <span className="t-label">平均代理首字节 / 降级</span>
              <div className="strm-kpi-val mono tnum">
                {hasProxyData && avgTtfbMs !== null ? `${avgTtfbMs} ms` : '—'}
              </div>
              <span
                className={`t-meta tnum${proxyFallbacks > 0 ? ' u-warn' : ''}`}
              >
                CD2 代理降级 {proxyFallbacks} 次
              </span>
            </div>
          </div>

          {slowDiagnosis ? (
            <Callout
              tone="warn"
              icon={<AlertTriangle size={16} />}
              title={slowDiagnosis.title}
            >
              <span className="t-meta">{slowDiagnosis.message}</span>
            </Callout>
          ) : null}

          {recentPlays.length === 0 ? (
            <EmptyState
              compact
              icon={<Activity size={18} />}
              title="暂无近期 302 播放记录"
              description="在 Emby 或播放器点播任意 STRM 后即可查看分段耗时"
            />
          ) : (
            <TableWrap>
              <table className="tbl">
                <thead>
                  <tr>
                    <th>时间</th>
                    <th>文件名</th>
                    <th>模式</th>
                    <th>缓存</th>
                    <th>解析耗时</th>
                    <th>首字节</th>
                    <th>状态</th>
                  </tr>
                </thead>
                <tbody>
                  {recentPlays.map((tr, idx) => {
                    const modeInfo = resolvePlayModeBadge(tr);
                    const resolveMs = Math.max(0, Math.round(tr.resolve_ms || 0));
                    const showTtfb =
                      typeof tr.ttfb_ms === 'number' &&
                      (tr.ttfb_ms > 0 || isProxyPlayTrace(tr));
                    const statusVariant = resolveStatusBadgeVariant(tr.status);
                    const statusLabel = tr.status > 0 ? String(tr.status) : '—';
                    return (
                      <tr key={`${tr.ts}-${tr.filename}-${tr.mode}-${idx}`}>
                        <td className="mono t-meta tnum u-nowrap">
                          {formatTimestamp(tr.ts)}
                        </td>
                        <td>
                          <div
                            className="t-item trunc u-max-w-cell-md"
                            title={tr.filename || undefined}
                          >
                            {tr.filename || '—'}
                          </div>
                        </td>
                        <td className="u-nowrap">
                          {modeInfo.title ? (
                            <span title={modeInfo.title}>
                              <Badge variant={modeInfo.variant}>
                                {modeInfo.label}
                              </Badge>
                            </span>
                          ) : (
                            <Badge variant={modeInfo.variant}>
                              {modeInfo.label}
                            </Badge>
                          )}
                        </td>
                        <td className="u-nowrap">
                          <Badge variant={tr.cached ? 'ok' : 'neutral'}>
                            {tr.cached ? '命中' : '冷查'}
                          </Badge>
                        </td>
                        <td
                          className={`mono tnum u-nowrap${
                            resolveMs >= 1500 ? ' u-warn u-fw-semibold' : ''
                          }`}
                        >
                          {resolveMs} ms
                        </td>
                        <td className="mono t-meta tnum u-nowrap">
                          {showTtfb ? `${Math.max(0, Math.round(tr.ttfb_ms ?? 0))} ms` : '—'}
                        </td>
                        <td className="u-nowrap">
                          {tr.error ? (
                            <span title={tr.error}>
                              <Badge variant={statusVariant}>{statusLabel}</Badge>
                            </span>
                          ) : (
                            <Badge variant={statusVariant}>{statusLabel}</Badge>
                          )}
                        </td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            </TableWrap>
          )}
        </Stack>
      </Panel>

      <ConfirmDialog
        open={confirmCleanOpen}
        title="确认执行 STRM 同步并清理孤儿文件？"
        tone="danger"
        confirmLabel="确认同步并清理"
        busyLabel="正在启动…"
        busy={starting}
        description="本次同步将在后台执行，并在结束后清理本地输出目录中已无对应云端视频的失效 .strm 文件及空目录（仅删除本地 .strm 与空目录，绝不会触碰网盘原件）。"
        detail={`同步模式：${source === 'storage' ? '云端扫描模式' : '本地索引模式'}${targetDir.trim() ? ` · 指定目录：${targetDir.trim()}` : ' · 全部目录'}`}
        onCancel={() => {
          if (!starting) setConfirmCleanOpen(false);
        }}
        onConfirm={() => void executeSync(false)}
      />

      <DirPickerDialog
        open={dirPickerOpen}
        title="选择 STRM 云端同步目录"
        initialRef={targetDir.trim()}
        backend={config?.backend || 'cd2'}
        onClose={() => setDirPickerOpen(false)}
        onSelect={(picked) => {
          setTargetDir(picked.trim());
          setDirPickerOpen(false);
        }}
      />
    </div>
  );
}
