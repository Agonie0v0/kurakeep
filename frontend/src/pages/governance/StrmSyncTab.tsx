import { useCallback, useEffect, useMemo, useState } from 'react';
import {
  AlertTriangle,
  Eye,
  Link2,
  Play,
  RefreshCw,
  Settings as SettingsIcon,
  Square,
} from 'lucide-react';
import { InlineTaskProgress, useBgTask } from '../../components/InlineTaskProgress';
import { useToast } from '../../components/Toast';
import {
  Badge,
  Button,
  Callout,
  ConfirmDialog,
  EmptyState,
  InlineRow,
  KpiStrip,
  Panel,
  ProgressBar,
  Segmented,
  Skeleton,
  Stack,
  TableWrap,
} from '../../components/ui';
import { api } from '../../lib/api';
import { formatShortTime } from '../../lib/format';
import type {
  BgTaskSnapshot,
  NavPage,
  StrmContentMode,
  StrmLayoutMode,
  StrmPlaybackMode,
  StrmStatusResponse,
  StrmSyncProgress,
  StrmSyncResult,
  SystemStatus,
} from '../../types/api';
import { Block, Field, TextInput } from '../settings/fields';
import { getErrorMessage } from './shared';

const SYNC_SOURCE_OPTIONS = [
  { value: 'index', label: '从媒体库索引一键生成（0 云盘请求）' },
  { value: 'storage', label: '扫描云盘增量同步' },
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

function extractStrmSyncResult(snap: BgTaskSnapshot | null): StrmSyncResult | null {
  const raw = snap?.meta?.result;
  if (!raw || typeof raw !== 'object') return null;
  const candidate = raw as Partial<StrmSyncResult>;
  if (!candidate.stats || typeof candidate.stats !== 'object') return null;
  return candidate as StrmSyncResult;
}

export interface StrmSyncTabProps {
  onNavigate?: (page: NavPage, subTab?: string) => void;
  status?: SystemStatus | null;
  liveProgress?: StrmSyncProgress | null;
  onCancelRun?: () => Promise<void>;
}

export function StrmSyncTab({ onNavigate, status, liveProgress, onCancelRun }: StrmSyncTabProps) {
  const toast = useToast();
  const [statusData, setStatusData] = useState<StrmStatusResponse | null>(null);
  const [loading, setLoading] = useState(true);
  const [source, setSource] = useState<'index' | 'storage'>('index');
  const [targetDir, setTargetDir] = useState('');
  const [cleanOrphans, setCleanOrphans] = useState(false);
  const [starting, setStarting] = useState(false);
  const [cancelling, setCancelling] = useState(false);
  const [confirmCleanOpen, setConfirmCleanOpen] = useState(false);
  const [syncResult, setSyncResult] = useState<StrmSyncResult | null>(null);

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
        <Panel>
          <EmptyState
            icon={<Link2 size={20} />}
            title="原生 STRM 生成与 302 播放尚未启用"
            description="开启后可根据媒体库索引或云盘目录批量生成本地 .strm 文件，并自动同步伴生字幕与签名 302 播放地址。"
            actions={
              onNavigate ? (
                <Button
                  size="sm"
                  variant="primary"
                  onClick={() => onNavigate('strm', 'config')}
                >
                  <SettingsIcon size={14} aria-hidden="true" />
                  前往「生成与 302 配置」开启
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

  return (
    <div className="stack" data-testid="gov-strm-page">
      <div className="kk-bar">
        <InlineRow gap="2" wrap>
          <Badge variant="ok">STRM 已启用</Badge>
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
          {onNavigate ? (
            <Button
              size="sm"
              onClick={() => onNavigate('strm', 'config')}
            >
              <SettingsIcon size={14} aria-hidden="true" />
              生成与 302 配置
            </Button>
          ) : null}
        </div>
      </div>

      {!statusData.output_root_writable ? (
        <Callout tone="danger" role="alert" title="本地 STRM 输出目录不可写">
          <span className="t-meta mono">
            {statusData.output_root_error || statusData.output_root || '未设置有效输出目录'}
          </span>
        </Callout>
      ) : null}

      <Panel flush>
        <KpiStrip
          items={[
            {
              key: 'files',
              label: '已管理 .strm 文件',
              value: <span className="tnum">{statusData.strm_file_count}</span>,
              foot: (
                <span className="mono u-break-all" title={statusData.output_root}>
                  {statusData.output_root || '未配置输出目录'}
                </span>
              ),
            },
            {
              key: 'cache',
              label: '302 直链缓存',
              value: <span className="tnum">{statusData.cache_stats.size} 条</span>,
              foot: (
                <span className="tnum">
                  命中 {statusData.cache_stats.hits} · 未命中 {statusData.cache_stats.misses}
                </span>
              ),
            },
            {
              key: 'last-time',
              label: '上次正式同步',
              value: lastSync?.finished_at ? (
                <span className="tnum">{formatShortTime(lastSync.finished_at)}</span>
              ) : (
                '尚无记录'
              ),
              foot: lastSync
                ? `来源 ${lastSync.source === 'storage' ? '扫描云盘' : '媒体库索引'} · 耗时 ${lastSync.duration_ms} ms`
                : '可执行首次试运行预览或正式同步',
            },
            {
              key: 'last-summary',
              label: '上次同步摘要',
              value: lastSync ? (
                lastSync.error ? (
                  <span className="u-danger">失败</span>
                ) : lastSync.incomplete ? (
                  <span className="u-warn">不完整</span>
                ) : (
                  <span className="u-ok">成功</span>
                )
              ) : (
                '—'
              ),
              foot: lastSync
                ? lastSync.error ||
                  `新增 ${lastSync.created} · 更新 ${lastSync.updated} · 未变 ${lastSync.unchanged} · 清理 ${lastSync.removed}`
                : '未执行过正式同步',
            },
          ]}
        />
      </Panel>

      <Panel title="执行 STRM 同步">
        <Stack gap="3">
          <InlineTaskProgress
            task={mergedBgTask}
            cancelling={strmTask.cancelling}
            onCancel={() => void strmTask.cancel()}
            onDismiss={() => void strmTask.dismiss()}
            unitLabel="个目录"
          />

          <Block>
            <div className="field-grid">
              <div className="field-span-2">
                <Field label="同步数据源">
                  <Segmented<'index' | 'storage'>
                    ariaLabel="STRM 同步数据源"
                    value={source}
                    options={SYNC_SOURCE_OPTIONS}
                    onChange={setSource}
                  />
                </Field>
              </div>

              <div className="field-span-2">
                <Field
                  label="限定云盘目录（target_dir，可选）"
                  htmlFor="strm-sync-target-dir"
                  hint="留空则同步全部已启用分类目录与额外同步目录；填写后仅同步该目录前缀下的影片。"
                >
                  <TextInput
                    id="strm-sync-target-dir"
                    mono
                    value={targetDir}
                    disabled={isSyncActive}
                    onChange={(e) => setTargetDir(e.target.value)}
                    placeholder="/媒体库/日区"
                  />
                </Field>
              </div>
            </div>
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
                  <ProgressBar
                    value={progressPct}
                    minVisible
                    ariaLabel="STRM 同步进度"
                  />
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

      {syncResult ? (
        <Panel
          title={syncResult.dry_run ? '试运行预览结果（未修改磁盘）' : '本次同步结果'}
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

      <ConfirmDialog
        open={confirmCleanOpen}
        title="确认执行 STRM 同步并清理孤儿文件？"
        tone="danger"
        confirmLabel="确认同步并清理"
        busyLabel="正在启动…"
        busy={starting}
        description="本次同步将在后台执行，并在结束后清理本地输出目录中已无对应云端视频的失效 .strm 文件及空目录（仅删除本地 .strm 与空目录，绝不会触碰网盘原件）。"
        detail={`数据源：${source === 'storage' ? '扫描云盘增量同步' : '媒体库索引'}${targetDir.trim() ? ` · 限定目录：${targetDir.trim()}` : ''}`}
        onCancel={() => {
          if (!starting) setConfirmCleanOpen(false);
        }}
        onConfirm={() => void executeSync(false)}
      />
    </div>
  );
}
