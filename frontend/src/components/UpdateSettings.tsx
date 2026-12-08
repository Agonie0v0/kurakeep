import { useEffect, useRef, useState } from 'react';
import {
  ArrowUpCircle,
  Check,
  CircleAlert,
  Copy,
  ExternalLink,
  GitCommitHorizontal,
  RefreshCw,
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
import { Badge, Button } from './ui';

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

async function probeHealth(timeoutMs = 3000, signal?: AbortSignal): Promise<boolean> {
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

  // Trigger health polling when container enters restarting phase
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

  // Automatic /api/health polling until container finishes restarting, then reload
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
    <Badge variant="neutral">本地开发模式</Badge>
  ) : updateCheck ? (
    <Badge variant="ok">已是最新版本</Badge>
  ) : (
    <Badge variant="neutral">等待检查</Badge>
  );

  return (
    <div className="settings-form">
      <section className="settings-section update-card">
        <div className="update-header">
          <div>
            <h2>
              版本与在线更新
              {statusBadge}
            </h2>
            <p className="kk-field-help">
              对比 GitHub 最新构建提交，支持挂载 Docker Socket 时在线拉取镜像并平滑重建容器。
            </p>
          </div>
          <div className="update-header-actions">
            {canSelfUpdate && !updatingNow ? (
              <Button
                size="sm"
                variant="secondary"
                disabled={checking}
                onClick={() => {
                  setActionError('');
                  setConfirmMode('force_pull');
                }}
              >
                <RefreshCw size={14} aria-hidden="true" />
                强制重新拉取当前标签
              </Button>
            ) : null}
            <Button
              size="sm"
              variant={updateCheck?.update_available ? 'secondary' : 'primary'}
              loading={checking}
              disabled={updatingNow}
              onClick={() => {
                void onRefreshVersion();
                void onCheck(true);
              }}
            >
              <RefreshCw
                size={14}
                className={checking ? 'kk-spin' : undefined}
                aria-hidden="true"
              />
              {checking ? '正在检查…' : '检查更新'}
            </Button>
          </div>
        </div>

        <dl className="update-meta-grid">
          <div>
            <dt>当前版本</dt>
            <dd className="kk-mono">{cur?.version || 'dev'}</dd>
          </div>
          <div>
            <dt>代码提交</dt>
            <dd className="kk-mono">
              {cur?.short_commit || '未注入'}
            </dd>
          </div>
          <div>
            <dt>运行环境</dt>
            <dd>{inDocker ? 'Docker 容器' : '本地 / 源码运行'}</dd>
          </div>
          <div>
            <dt>Docker Socket</dt>
            <dd>{dockerSockOK ? '已挂载 · 支持自更新' : '未挂载 / 不可用'}</dd>
          </div>
          <div>
            <dt>FFmpeg 状态</dt>
            <dd>{ffmpegOK ? '已就绪（支持远程抽帧）' : '未就绪'}</dd>
          </div>
          <div>
            <dt>当前镜像</dt>
            <dd className="kk-mono">{currentImage || '—'}</dd>
          </div>
          <div>
            <dt>构建时间</dt>
            <dd className="tabular-nums">{formatTimestamp(cur?.build_time)}</dd>
          </div>
          <div>
            <dt>远端最新版本</dt>
            <dd className="kk-mono">
              {latestLabel || '—'}
            </dd>
          </div>
        </dl>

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
            自更新失败：{effectiveState?.error || effectiveState?.detail || '请查看容器日志或使用命令行升级。'}
          </div>
        ) : null}

        {healthPhase === 'timeout' ? (
          <div className="update-alert" role="alert">
            等待容器重启恢复健康超时（超过 120 秒），请检查 Docker 宿主机状态或手动刷新页面。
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
                  ? '新容器已通过 /api/health 就绪，正在刷新页面…'
                  : healthPhase === 'waiting_restart'
                    ? '容器正在重启，轮询 /api/health 等待新版本就绪…'
                    : effectiveState?.stage || statusKind}
              </strong>
              <span className="kk-mono tabular-nums" style={{ fontSize: 12, fontWeight: 650 }}>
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
              <p className="kk-field-help kk-mono">
                {effectiveState.error || effectiveState.detail}
              </p>
            ) : null}
          </div>
        ) : null}

        {updateCheck && !issue && updateCheck.update_available ? (
          <div className="update-summary" role="status">
            <div style={{ minWidth: 0 }}>
              <strong style={{ display: 'block', fontSize: 13.5 }}>
                发现可用新版本：{latestLabel}
              </strong>
              <p className="kk-field-help" style={{ marginTop: 2 }}>
                {updateCheck.latest_message || '上游已有新的构建提交'}
                {updateCheck.latest_date
                  ? ` · ${formatShortTime(updateCheck.latest_date)}`
                  : ''}
              </p>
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
                  立即拉取更新并重启
                </Button>
              ) : null}
              {releaseHref ? (
                <a
                  className="secondary kk-btn-sm"
                  href={releaseHref}
                  target="_blank"
                  rel="noopener noreferrer"
                >
                  在 GitHub 查看
                  <ExternalLink size={13} aria-hidden="true" />
                </a>
              ) : null}
            </div>
          </div>
        ) : null}

        {confirmMode && !updatingNow ? (
          <div className="update-confirm-box" role="alertdialog" aria-label="确认在线更新">
            <div style={{ minWidth: 0, flex: '1 1 280px' }}>
              <strong style={{ display: 'block', fontSize: 13 }}>
                {confirmMode === 'force_pull'
                  ? '确认强制重新拉取当前镜像标签并重建容器？'
                  : '确认立即拉取更新镜像并平滑重启容器？'}
              </strong>
              <p className="kk-field-help" style={{ marginTop: 3 }}>
                {confirmMode === 'force_pull'
                  ? '即使本地镜像摘要一致也会重新创建容器；更新期间将短暂中断约 5–10 秒，数据卷完整保留。'
                  : '更新期间服务将短暂重启约 5–10 秒，配置数据库与缩略图缓存目录均会完整保留。'}
              </p>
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
                {confirmMode === 'force_pull'
                  ? '确认强制拉取并重启'
                  : '确认拉取并重启'}
              </Button>
            </div>
          </div>
        ) : null}

        {!canSelfUpdate ? (
          <div
            className="kk-card-subtle"
            style={{ padding: '14px 16px', display: 'grid', gap: 10 }}
            role="note"
          >
            <div
              style={{
                display: 'flex',
                alignItems: 'flex-start',
                gap: 8,
                color: 'var(--amber)',
              }}
            >
              <CircleAlert size={16} style={{ marginTop: 2 }} aria-hidden="true" />
              <div>
                <strong style={{ fontSize: 13 }}>
                  {inDocker
                    ? '未挂载 /var/run/docker.sock，暂不支持面板一键重启替换容器'
                    : '当前非 Docker 容器运行环境，请使用命令行更新'}
                </strong>
                <p className="kk-field-help" style={{ marginTop: 3 }}>
                  若需开启 Web 一键更新，请在{' '}
                  <code className="kk-mono">docker-compose.yml</code> 的{' '}
                  <code className="kk-mono">volumes</code> 中挂载{' '}
                  <code className="kk-mono">/var/run/docker.sock:/var/run/docker.sock</code>{' '}
                  并重建容器；或直接在宿主机运行以下升级命令：
                </p>
              </div>
            </div>
            <div className="kk-input-row">
              <div
                className="kk-file-pill"
                style={{
                  display: 'flex',
                  alignItems: 'center',
                  gap: 8,
                  padding: '8px 12px',
                }}
              >
                <Terminal size={14} style={{ color: 'var(--accent)' }} aria-hidden="true" />
                <span className="kk-truncate">{updateCmd}</span>
              </div>
              <Button
                size="sm"
                variant="secondary"
                onClick={() => void handleCopyCmd()}
              >
                {copiedCmd ? <Check size={14} aria-hidden="true" /> : <Copy size={14} aria-hidden="true" />}
                {copiedCmd ? '已复制' : '复制命令'}
              </Button>
            </div>
          </div>
        ) : null}
      </section>

      <section className="settings-section update-card">
        <div className="update-header">
          <h2>最近提交与更新日志</h2>
          {releaseHref ? (
            <a
              className="text-button"
              href={releaseHref}
              target="_blank"
              rel="noopener noreferrer"
            >
              在 GitHub 查看完整记录
              <ExternalLink size={13} aria-hidden="true" />
            </a>
          ) : null}
        </div>

        {updateCheck?.commits && updateCheck.commits.length > 0 ? (
          <ul className="update-commits">
            {updateCheck.commits.map((c) => {
              const commitHref = safeExternalHref(c.url);
              return (
                <li key={c.sha} className="update-commit-row">
                  <div
                    style={{
                      display: 'flex',
                      alignItems: 'center',
                      gap: 8,
                      minWidth: 0,
                      flex: '1 1 260px',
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
                      <span style={{ fontWeight: 500, overflowWrap: 'anywhere' }}>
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
                      <span className="muted tabular-nums" style={{ fontSize: 11.5 }}>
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
          <p className="kk-field-help">
            {checking
              ? '正在从 GitHub 拉取提交记录…'
              : updateCheck?.latest_message
                ? `远端最新提交：${updateCheck.latest_message}`
                : '当前已是最新版本，暂无待更新提交记录。'}
          </p>
        )}
      </section>
    </div>
  );
}
