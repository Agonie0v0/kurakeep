import { useEffect, useRef, useState } from 'react';
import {
  ArrowUpCircle,
  Check,
  CircleAlert,
  Clock,
  Copy,
  ExternalLink,
  GitBranch,
  GitCommitHorizontal,
  Layers,
  Package,
  RefreshCw,
  Server,
  Sparkles,
  Terminal,
} from 'lucide-react';
import { api } from '../lib/api';
import { formatShortTime, formatTimestamp } from '../lib/format';
import type {
  SystemVersionInfo,
  UpdateCheckResponse,
  UpdateState,
} from '../types/api';
import { useToast } from './Toast';
import { Badge, Button, IconChip, SettingGroup } from './ui';

export interface UpdateSettingsProps {
  versionInfo: SystemVersionInfo | null;
  updateCheck: UpdateCheckResponse | null;
  liveUpdateState: UpdateState | null;
  checking: boolean;
  onCheck: (force: boolean) => Promise<void>;
  onRefreshVersion: () => Promise<void>;
}

const SAFE_PROTOCOLS = new Set(['http:', 'https:']);

function safeExternalHref(raw?: string | null): string | null {
  if (!raw) return null;
  try {
    const parsed = new URL(raw.trim());
    return SAFE_PROTOCOLS.has(parsed.protocol) ? parsed.href : null;
  } catch {
    return null;
  }
}

function resolveRepoHref(raw?: string | null): string {
  const direct = safeExternalHref(raw);
  if (direct) return direct;
  const trimmed = raw?.trim();
  if (trimmed && /^[\w.-]+\/[\w.-]+$/.test(trimmed)) {
    return `https://github.com/${trimmed}`;
  }
  return 'https://github.com/Agonie0v0/kurakeep';
}

async function probeHealth(
  timeoutMs = 3000,
  signal?: AbortSignal,
): Promise<boolean> {
  const controller = new AbortController();
  const timer = window.setTimeout(() => controller.abort(), timeoutMs);
  const onAbort = () => controller.abort();
  signal?.addEventListener('abort', onAbort);
  try {
    const res = await fetch('/api/health', {
      cache: 'no-store',
      signal: controller.signal,
    });
    if (!res.ok) return false;
    const data = (await res.json().catch(() => null)) as { ok?: boolean } | null;
    return Boolean(data?.ok);
  } catch {
    return false;
  } finally {
    window.clearTimeout(timer);
    signal?.removeEventListener('abort', onAbort);
  }
}

export function UpdateSettings({
  versionInfo,
  updateCheck,
  liveUpdateState,
  checking,
  onCheck,
  onRefreshVersion,
}: UpdateSettingsProps) {
  const toast = useToast();
  const [confirmMode, setConfirmMode] = useState<'update' | 'force_pull' | null>(
    null,
  );
  const [applyBusy, setApplyBusy] = useState(false);
  const [actionError, setActionError] = useState('');
  const [copiedCmd, setCopiedCmd] = useState(false);
  const [localUpdateState, setLocalUpdateState] = useState<UpdateState | null>(
    null,
  );
  const [healthPhase, setHealthPhase] = useState<
    'idle' | 'waiting_restart' | 'ready_reloading' | 'timeout'
  >('idle');

  const copyTimerRef = useRef<number | undefined>(undefined);
  const baselineCommitRef = useRef('');
  const sawDowntimeRef = useRef(false);
  const onCheckRef = useRef(onCheck);
  onCheckRef.current = onCheck;
  const onRefreshRef = useRef(onRefreshVersion);
  onRefreshRef.current = onRefreshVersion;

  const effectiveState =
    liveUpdateState ?? localUpdateState ?? versionInfo?.state ?? null;

  const cur = updateCheck?.current ?? versionInfo?.current;
  const inDocker = Boolean(updateCheck?.in_docker ?? versionInfo?.in_docker);
  const dockerSockOK = Boolean(
    updateCheck?.docker_socket_available ?? versionInfo?.docker_socket_available,
  );
  const canSelfUpdate = Boolean(
    updateCheck?.can_self_update ?? versionInfo?.can_self_update,
  );
  const ffmpegOK = Boolean(
    updateCheck?.ffmpeg_available ?? versionInfo?.ffmpeg_available,
  );
  const currentImage =
    updateCheck?.current_image || versionInfo?.current_image || '';
  const updateCmd =
    updateCheck?.update_command ||
    'docker compose pull kurakeep && docker compose up -d kurakeep';

  const statusKind = effectiveState?.status ?? 'idle';
  const isBackendRunning =
    statusKind === 'pulling' ||
    statusKind === 'recreating' ||
    statusKind === 'restarting';
  const updatingNow =
    applyBusy ||
    isBackendRunning ||
    healthPhase === 'waiting_restart' ||
    healthPhase === 'ready_reloading';

  useEffect(() => {
    return () => {
      if (copyTimerRef.current !== undefined) {
        window.clearTimeout(copyTimerRef.current);
      }
    };
  }, []);

  useEffect(() => {
    if (!updateCheck && !checking) {
      void onCheckRef.current(false);
    }
  }, [updateCheck, checking]);

  useEffect(() => {
    if (healthPhase !== 'idle') return;
    if (statusKind === 'restarting') {
      baselineCommitRef.current = cur?.commit || baselineCommitRef.current;
      setHealthPhase('waiting_restart');
    } else if (statusKind === 'succeeded' && localUpdateState) {
      void onRefreshRef.current();
      void onCheckRef.current(true);
    }
  }, [statusKind, healthPhase, cur?.commit, localUpdateState]);

  useEffect(() => {
    if (healthPhase !== 'waiting_restart') return;
    let cancelled = false;
    let timer: number | undefined;
    const controller = new AbortController();
    const startedAt = Date.now();
    const origCommit = baselineCommitRef.current;

    const poll = async () => {
      if (cancelled) return;
      if (Date.now() - startedAt > 120_000) {
        setHealthPhase('timeout');
        return;
      }

      const healthy = await probeHealth(3000, controller.signal);
      if (cancelled) return;

      if (!healthy) {
        sawDowntimeRef.current = true;
      } else {
        const elapsed = Date.now() - startedAt;
        try {
          const res = await fetch('/api/system/version', {
            credentials: 'include',
            cache: 'no-store',
            signal: controller.signal,
          });
          if (cancelled) return;
          if (res.status === 401 && (sawDowntimeRef.current || elapsed > 5000)) {
            setHealthPhase('ready_reloading');
            return;
          }
          if (res.ok) {
            const info = (await res.json()) as SystemVersionInfo;
            const commitChanged =
              Boolean(origCommit) && info.current.commit !== origCommit;
            if (
              commitChanged ||
              (sawDowntimeRef.current && info.state.status !== 'restarting') ||
              (elapsed > 8000 && info.state.status === 'idle')
            ) {
              setHealthPhase('ready_reloading');
              return;
            }
          }
        } catch {
          sawDowntimeRef.current = true;
        }
      }

      timer = window.setTimeout(() => {
        void poll();
      }, 2000);
    };

    timer = window.setTimeout(() => {
      void poll();
    }, 2200);

    return () => {
      cancelled = true;
      controller.abort();
      if (timer !== undefined) window.clearTimeout(timer);
    };
  }, [healthPhase]);

  useEffect(() => {
    if (healthPhase !== 'ready_reloading') return;
    toast.success('容器已完成升级', '正在刷新页面加载新版控制台…');
    const timer = window.setTimeout(() => {
      window.location.reload();
    }, 900);
    return () => window.clearTimeout(timer);
  }, [healthPhase, toast]);

  async function handleCopyCmd() {
    try {
      await navigator.clipboard.writeText(updateCmd);
      setCopiedCmd(true);
      toast.success('升级命令已复制到剪贴板');
      if (copyTimerRef.current !== undefined) {
        window.clearTimeout(copyTimerRef.current);
      }
      copyTimerRef.current = window.setTimeout(() => setCopiedCmd(false), 2000);
    } catch {
      toast.error('复制失败，请手动选中命令复制');
    }
  }

  async function handleApply(force: boolean) {
    if (updatingNow) return;
    setConfirmMode(null);
    setActionError('');
    setApplyBusy(true);
    sawDowntimeRef.current = false;
    baselineCommitRef.current = cur?.commit || '';
    try {
      const res = await api.applyUpdate(force);
      setLocalUpdateState(res.state);
      toast.info(
        '已启动容器自更新流程',
        '正在拉取镜像并准备平滑重建，完成后将自动重连',
      );
      if (res.state.status === 'restarting') {
        setHealthPhase('waiting_restart');
      }
    } catch (err) {
      const msg = err instanceof Error ? err.message : String(err);
      setActionError(msg);
      toast.error('启动在线更新失败', msg);
    } finally {
      setApplyBusy(false);
    }
  }

  const issue = updateCheck?.error || '';
  const latestLabel =
    updateCheck?.latest_version || updateCheck?.latest_short_commit || '';
  const releaseHref = safeExternalHref(updateCheck?.release_url);
  const repoHref = resolveRepoHref(cur?.repo);
  const progressPct =
    healthPhase === 'ready_reloading'
      ? 100
      : healthPhase === 'waiting_restart'
        ? Math.max(95, effectiveState?.percent ?? 95)
        : Math.max(4, Math.min(100, effectiveState?.percent ?? 0));

  const statusBadge = checking ? (
    <Badge variant="brand">正在检查…</Badge>
  ) : issue ? (
    <Badge variant="danger">检测异常</Badge>
  ) : updateCheck?.update_available ? (
    <Badge variant="coral-solid">发现新版本</Badge>
  ) : updateCheck?.is_dev ? (
    <Badge variant="neutral">开发模式</Badge>
  ) : updateCheck ? (
    <Badge variant="ok">已是最新</Badge>
  ) : (
    <Badge variant="neutral">待检查</Badge>
  );

  return (
    <div className="settings-form">
      <SettingGroup
        title="版本与源码"
        icon={<ArrowUpCircle size={15} />}
        tone="brand"
        actions={
          <>
            {statusBadge}
            {canSelfUpdate && !updatingNow ? (
              <Button
                size="xs"
                variant="secondary"
                disabled={checking}
                onClick={() => {
                  setActionError('');
                  setConfirmMode('force_pull');
                }}
              >
                <RefreshCw size={13} aria-hidden="true" />
                强制重拉
              </Button>
            ) : null}
            <Button
              size="xs"
              variant={updateCheck?.update_available ? 'secondary' : 'primary'}
              loading={checking}
              disabled={updatingNow}
              onClick={() => {
                void onRefreshVersion();
                void onCheck(true);
              }}
            >
              <RefreshCw
                size={13}
                className={checking ? 'kk-spin' : undefined}
                aria-hidden="true"
              />
              {checking ? '检查中…' : '检查更新'}
            </Button>
          </>
        }
      >
        <div className="settings-bento-3">
          <div className="bento-tile">
            <div className="bento-tile-head">
              <h3>当前版本</h3>
              <IconChip icon={<Package size={14} />} tone="brand" size="sm" />
            </div>
            <div
              className="bento-tile-value kk-mono kk-truncate"
              style={{ fontSize: 16 }}
            >
              {cur?.version || 'dev'}
            </div>
            <div className="bento-tile-foot kk-mono">
              {cur?.short_commit || 'local'}
            </div>
          </div>

          <div className="bento-tile">
            <div className="bento-tile-head">
              <h3>远端最新</h3>
              <IconChip
                icon={<Sparkles size={14} />}
                tone={updateCheck?.update_available ? 'coral' : 'ok'}
                size="sm"
              />
            </div>
            <div
              className="bento-tile-value kk-mono kk-truncate"
              style={{ fontSize: 16 }}
            >
              {latestLabel || '—'}
            </div>
            <div className="bento-tile-foot">
              {updateCheck?.latest_date
                ? formatShortTime(updateCheck.latest_date)
                : updateCheck?.update_available
                  ? '可升级'
                  : '同步状态'}
            </div>
          </div>

          <div className="bento-tile">
            <div className="bento-tile-head">
              <h3>运行环境</h3>
              <IconChip icon={<Server size={14} />} tone="ok" size="sm" />
            </div>
            <div className="bento-tile-value" style={{ fontSize: 16 }}>
              {inDocker ? 'Docker 容器' : '本地源码'}
            </div>
            <div className="bento-tile-foot">
              {dockerSockOK ? 'Socket 已挂载' : '未挂载 Socket'} ·{' '}
              {ffmpegOK ? 'FFmpeg 就绪' : 'FFmpeg 未就绪'}
            </div>
          </div>

          <div className="bento-tile">
            <div className="bento-tile-head">
              <h3>构建时间</h3>
              <IconChip icon={<Clock size={14} />} tone="neutral" size="sm" />
            </div>
            <div
              className="bento-tile-value tabular-nums kk-truncate"
              style={{ fontSize: 14.5 }}
            >
              {formatTimestamp(cur?.build_time)}
            </div>
          </div>

          <div className="bento-tile">
            <div className="bento-tile-head">
              <h3>当前镜像</h3>
              <IconChip icon={<Layers size={14} />} tone="violet" size="sm" />
            </div>
            <div
              className="bento-tile-value kk-mono kk-truncate"
              style={{ fontSize: 13.5 }}
              title={currentImage || undefined}
            >
              {currentImage || '—'}
            </div>
          </div>

          <div className="bento-tile">
            <div className="bento-tile-head">
              <h3>GitHub 仓库</h3>
              <IconChip
                icon={<GitBranch size={14} />}
                tone="neutral"
                size="sm"
              />
            </div>
            <div className="bento-tile-value" style={{ fontSize: 13.5, minWidth: 0 }}>
              <a
                className="text-button kk-mono"
                style={{ maxWidth: '100%', minWidth: 0 }}
                href={repoHref}
                target="_blank"
                rel="noopener noreferrer"
              >
                <span className="kk-truncate">
                  {cur?.repo || 'Agonie0v0/kurakeep'}
                </span>
                <ExternalLink size={13} aria-hidden="true" />
              </a>
            </div>
          </div>
        </div>
      </SettingGroup>

      {issue ? (
        <div className="update-alert" role="alert">
          检查更新失败：{issue}
        </div>
      ) : null}

      {actionError ? (
        <div className="update-alert" role="alert">
          {actionError}
        </div>
      ) : null}

      {statusKind === 'failed' ? (
        <div className="update-alert" role="alert">
          自更新失败：
          {effectiveState?.error ||
            effectiveState?.detail ||
            '请查看容器日志或使用命令行升级。'}
        </div>
      ) : null}

      {healthPhase === 'timeout' ? (
        <div className="update-alert" role="alert">
          等待容器重启超时（120 秒），请检查宿主机容器状态或手动刷新。
        </div>
      ) : null}

      {((effectiveState && statusKind !== 'idle') ||
        healthPhase === 'waiting_restart' ||
        healthPhase === 'ready_reloading') ? (
        <div className="update-progress" role="status" aria-live="polite">
          <div
            style={{
              display: 'flex',
              alignItems: 'center',
              justifyContent: 'space-between',
              gap: 12,
            }}
          >
            <strong style={{ fontSize: 13 }}>
              {healthPhase === 'ready_reloading'
                ? '新容器已通过 /api/health 就绪，正在刷新…'
                : healthPhase === 'waiting_restart'
                  ? '容器重启中，正在轮询 /api/health…'
                  : effectiveState?.stage || statusKind}
            </strong>
            <span
              className="kk-mono tabular-nums"
              style={{ fontSize: 12, fontWeight: 650 }}
            >
              {progressPct}%
            </span>
          </div>
          <div
            className="update-progress-track"
            role="progressbar"
            aria-valuemin={0}
            aria-valuemax={100}
            aria-valuenow={progressPct}
          >
            <div
              className="update-progress-fill"
              style={{ width: `${progressPct}%` }}
            />
          </div>
          {effectiveState?.detail ? (
            <span className="kk-mono muted" style={{ fontSize: 11.5 }}>
              {effectiveState.error || effectiveState.detail}
            </span>
          ) : null}
        </div>
      ) : null}

      {updateCheck && !issue && updateCheck.update_available ? (
        <div className="update-summary" role="status">
          <div style={{ minWidth: 0 }}>
            <strong style={{ display: 'block', fontSize: 13.5 }}>
              发现新版本：{latestLabel}
            </strong>
            <span className="muted" style={{ fontSize: 12 }}>
              {updateCheck.latest_message || '上游已有新提交'}
              {updateCheck.latest_date
                ? ` · ${formatShortTime(updateCheck.latest_date)}`
                : ''}
            </span>
          </div>
          <div className="update-header-actions">
            {canSelfUpdate && !updatingNow ? (
              <Button
                size="sm"
                variant="primary"
                disabled={checking || applyBusy}
                onClick={() => {
                  setActionError('');
                  setConfirmMode('update');
                }}
              >
                <ArrowUpCircle size={14} aria-hidden="true" />
                立即更新并重启
              </Button>
            ) : null}
            {releaseHref ? (
              <a
                className="secondary kk-btn-sm"
                href={releaseHref}
                target="_blank"
                rel="noopener noreferrer"
              >
                Release
                <ExternalLink size={13} aria-hidden="true" />
              </a>
            ) : null}
          </div>
        </div>
      ) : null}

      {confirmMode && !updatingNow ? (
        <div
          className="update-confirm-box"
          role="alertdialog"
          aria-label="确认在线更新"
        >
          <div style={{ minWidth: 0, flex: '1 1 260px' }}>
            <strong style={{ display: 'block', fontSize: 13 }}>
              {confirmMode === 'force_pull'
                ? '确认强制重拉当前镜像并重建容器？'
                : '确认拉取更新镜像并平滑重启容器？'}
            </strong>
            <span className="muted" style={{ fontSize: 12 }}>
              重建期间服务短暂中断约 5–10 秒，数据卷完整保留。
            </span>
          </div>
          <div className="update-header-actions">
            <Button
              size="sm"
              variant="secondary"
              disabled={applyBusy}
              onClick={() => setConfirmMode(null)}
            >
              取消
            </Button>
            <Button
              size="sm"
              variant="primary"
              loading={applyBusy}
              onClick={() => void handleApply(confirmMode === 'force_pull')}
            >
              <ArrowUpCircle size={14} aria-hidden="true" />
              {confirmMode === 'force_pull' ? '确认重拉' : '确认更新'}
            </Button>
          </div>
        </div>
      ) : null}

      {!canSelfUpdate ? (
        <div
          className="kk-card-subtle"
          style={{ padding: '12px 14px', display: 'grid', gap: 10 }}
          role="note"
        >
          <div
            style={{
              display: 'flex',
              alignItems: 'center',
              gap: 8,
              color: 'var(--amber)',
              fontSize: 12.5,
              fontWeight: 600,
            }}
          >
            <CircleAlert size={15} aria-hidden="true" />
            <span>
              {inDocker
                ? '未挂载 /var/run/docker.sock，请使用 CLI 更新'
                : '非 Docker 环境，请使用命令行更新'}
            </span>
          </div>
          <div className="kk-input-row">
            <div
              className="kk-file-pill"
              style={{
                display: 'flex',
                alignItems: 'center',
                gap: 8,
                padding: '7px 12px',
              }}
            >
              <Terminal
                size={14}
                style={{ color: 'var(--accent)' }}
                aria-hidden="true"
              />
              <span className="kk-truncate kk-mono">{updateCmd}</span>
            </div>
            <Button
              size="sm"
              variant="secondary"
              onClick={() => void handleCopyCmd()}
            >
              {copiedCmd ? (
                <Check size={14} aria-hidden="true" />
              ) : (
                <Copy size={14} aria-hidden="true" />
              )}
              {copiedCmd ? '已复制' : '复制命令'}
            </Button>
          </div>
        </div>
      ) : null}

      <SettingGroup
        title="最近提交"
        icon={<GitCommitHorizontal size={15} />}
        tone="neutral"
        actions={
          releaseHref ? (
            <a
              className="text-button"
              href={releaseHref}
              target="_blank"
              rel="noopener noreferrer"
            >
              GitHub
              <ExternalLink size={13} aria-hidden="true" />
            </a>
          ) : undefined
        }
      >
        {updateCheck?.commits && updateCheck.commits.length > 0 ? (
          <ul className="update-commits">
            {updateCheck.commits.map((c) => {
              const commitHref = safeExternalHref(c.url);
              return (
                <li
                  key={c.sha}
                  className="update-commit-row"
                  style={{ flexWrap: 'wrap' }}
                >
                  <div
                    style={{
                      display: 'flex',
                      alignItems: 'center',
                      gap: 8,
                      minWidth: 0,
                      flex: '1 1 240px',
                    }}
                  >
                    <GitCommitHorizontal
                      size={15}
                      className="muted"
                      aria-hidden="true"
                    />
                    {commitHref ? (
                      <a
                        href={commitHref}
                        target="_blank"
                        rel="noopener noreferrer"
                        style={{
                          color: 'var(--ink)',
                          textDecoration: 'none',
                          fontWeight: 500,
                          overflowWrap: 'anywhere',
                        }}
                      >
                        {c.message}
                      </a>
                    ) : (
                      <span
                        style={{ fontWeight: 500, overflowWrap: 'anywhere' }}
                      >
                        {c.message}
                      </span>
                    )}
                  </div>
                  <div
                    style={{
                      display: 'flex',
                      alignItems: 'center',
                      gap: 10,
                      flexShrink: 0,
                    }}
                  >
                    {c.date ? (
                      <span
                        className="muted tabular-nums"
                        style={{ fontSize: 11.5 }}
                      >
                        {formatShortTime(c.date)}
                      </span>
                    ) : null}
                    <Badge variant="neutral" className="kk-mono">
                      {c.short_sha}
                    </Badge>
                  </div>
                </li>
              );
            })}
          </ul>
        ) : (
          <div style={{ padding: '12px 16px' }}>
            <span className="muted" style={{ fontSize: 12.5 }}>
              {checking
                ? '正在拉取提交记录…'
                : updateCheck?.latest_message
                  ? `最新提交：${updateCheck.latest_message}`
                  : '当前已是最新版本'}
            </span>
          </div>
        )}
      </SettingGroup>
    </div>
  );
}
