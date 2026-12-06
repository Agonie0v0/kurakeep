import { useEffect, useRef, useState } from 'react';
import {
  AlertTriangle,
  ArrowDownToLine,
  Check,
  CheckCircle2,
  Copy,
  ExternalLink,
  RefreshCw,
  Terminal,
  X,
} from 'lucide-react';
import { api } from '../lib/api';
import { formatShortTime } from '../lib/format';
import type {
  SystemVersionInfo,
  UpdateCheckResponse,
  UpdateState,
} from '../types/api';
import { useToast } from './Toast';
import { Badge, Button } from './ui';

interface UpdateModalProps {
  open: boolean;
  onClose: () => void;
  versionInfo: SystemVersionInfo | null;
  checkResult: UpdateCheckResponse | null;
  liveUpdateState: UpdateState | null;
  onCheckResult: (res: UpdateCheckResponse) => void;
  onVersionInfo: (info: SystemVersionInfo) => void;
}

export function UpdateModal({
  open,
  onClose,
  versionInfo,
  checkResult,
  liveUpdateState,
  onCheckResult,
  onVersionInfo,
}: UpdateModalProps) {
  const toast = useToast();
  const [checking, setChecking] = useState(false);
  const [confirmApply, setConfirmApply] = useState(false);
  const [startingUpdate, setStartingUpdate] = useState(false);
  const [copiedCmd, setCopiedCmd] = useState(false);
  const [reconnecting, setReconnecting] = useState(false);
  const [localUpdateState, setLocalUpdateState] = useState<UpdateState | null>(null);
  const prevCommitRef = useRef<string>('');

  const updateState = liveUpdateState ?? localUpdateState ?? versionInfo?.state ?? null;
  const isUpdating =
    updateState?.status === 'pulling' ||
    updateState?.status === 'recreating' ||
    updateState?.status === 'restarting' ||
    reconnecting;

  useEffect(() => {
    if (!open) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') onClose();
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [open, onClose]);

  useEffect(() => {
    if (open && !checkResult && !checking) {
      void handleCheck(false);
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open]);

  // Poll /api/system/version after container enters restarting phase so WebUI auto-reloads seamlessly.
  useEffect(() => {
    if (updateState?.status !== 'restarting' && !reconnecting) {
      return;
    }
    let cancelled = false;
    let sawDisconnect = false;
    const startedPollAt = Date.now();
    const origCommit = prevCommitRef.current || versionInfo?.current.commit || '';

    const timer = window.setInterval(async () => {
      if (cancelled) return;
      try {
        const res = await fetch('/api/system/version', { credentials: 'include' });
        if (!res.ok) {
          sawDisconnect = true;
          return;
        }
        const info = (await res.json()) as SystemVersionInfo;
        if (cancelled) return;
        const commitChanged = origCommit && info.current.commit !== origCommit;
        const elapsedEnough = Date.now() - startedPollAt > 4500;
        if (
          (sawDisconnect && info.state.status !== 'restarting') ||
          commitChanged ||
          (elapsedEnough && info.state.status === 'idle')
        ) {
          window.clearInterval(timer);
          toast.success('容器已完成升级', '正在刷新页面加载新版面板...');
          window.setTimeout(() => window.location.reload(), 800);
        }
      } catch {
        sawDisconnect = true;
      }
    }, 2000);

    return () => {
      cancelled = true;
      window.clearInterval(timer);
    };
  }, [updateState?.status, reconnecting, toast, versionInfo?.current.commit]);

  if (!open) return null;

  const cur = checkResult?.current ?? versionInfo?.current;
  const canSelfUpdate = Boolean(
    checkResult?.can_self_update ?? versionInfo?.can_self_update,
  );
  const inDocker = Boolean(checkResult?.in_docker ?? versionInfo?.in_docker);
  const dockerSockOK = Boolean(
    checkResult?.docker_socket_available ?? versionInfo?.docker_socket_available,
  );
  const ffmpegOK = Boolean(
    checkResult?.ffmpeg_available ?? versionInfo?.ffmpeg_available,
  );
  const updateCmd =
    checkResult?.update_command ||
    'docker compose pull kurakeep && docker compose up -d kurakeep';

  async function handleCheck(force: boolean) {
    setChecking(true);
    try {
      const [ver, chk] = await Promise.all([
        api.getVersion().catch(() => null),
        api.checkUpdate(force),
      ]);
      if (ver) onVersionInfo(ver);
      onCheckResult(chk);
      if (chk.error) {
        toast.warning('版本检查遇到问题', chk.error);
      }
    } catch (err) {
      toast.error('检查更新失败', err instanceof Error ? err.message : undefined);
    } finally {
      setChecking(false);
    }
  }

  async function handleApply(force = false) {
    setConfirmApply(false);
    setStartingUpdate(true);
    prevCommitRef.current = cur?.commit ?? '';
    try {
      const res = await api.applyUpdate(force);
      setLocalUpdateState(res.state);
      toast.info('已启动镜像拉取与自更新流程', '请勿关闭 Docker 宿主，完成后将自动重连');
    } catch (err) {
      toast.error('触发在线更新失败', err instanceof Error ? err.message : undefined);
    } finally {
      setStartingUpdate(false);
    }
  }

  async function handleCopyCmd() {
    try {
      await navigator.clipboard.writeText(updateCmd);
      setCopiedCmd(true);
      toast.success('升级命令已复制');
      window.setTimeout(() => setCopiedCmd(false), 2000);
    } catch {
      toast.error('复制失败，请手动选中命令复制');
    }
  }

  const percent = Math.max(0, Math.min(100, updateState?.percent ?? 0));

  return (
    <div
      className="fixed inset-0 z-50 flex items-center justify-center bg-[var(--scrim)] p-4"
      onClick={onClose}
      role="dialog"
      aria-modal="true"
      aria-label="版本检查与在线更新"
    >
      <div
        className="kk-card flex max-h-[88vh] w-full max-w-2xl flex-col overflow-hidden"
        onClick={(e) => e.stopPropagation()}
      >
        <header className="flex items-center justify-between gap-3 border-b border-[var(--border-subtle)] px-5 py-4">
          <div>
            <h2 className="text-base font-semibold text-[var(--text-primary)]">
              系统版本与在线更新
            </h2>
            <p className="mt-0.5 text-xs text-[var(--text-secondary)]">
              查询 GitHub 最新构建提交，并支持挂载 Docker Socket 时一键平滑替换容器
            </p>
          </div>
          <button
            type="button"
            onClick={onClose}
            aria-label="关闭更新弹窗"
            className="rounded-lg p-1.5 text-[var(--text-muted)] hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
          >
            <X className="h-4 w-4" />
          </button>
        </header>

        <div className="flex-1 space-y-4 overflow-y-auto px-5 py-4 text-xs">
          {/* Version Comparison */}
          <div className="grid gap-3 sm:grid-cols-2">
            <div className="kk-card-subtle space-y-1.5 p-3.5">
              <div className="flex items-center justify-between">
                <span className="text-[11px] font-medium text-[var(--text-muted)]">
                  当前运行版本
                </span>
                <Badge variant={cur?.commit && cur.commit !== 'none' ? 'ok' : 'warn'}>
                  {cur?.short_commit || '未知'}
                </Badge>
              </div>
              <p className="font-mono text-sm font-semibold text-[var(--text-primary)]">
                {cur?.version || 'dev'}
              </p>
              <p className="tabular-nums text-[11px] text-[var(--text-muted)]">
                构建时间：{cur?.build_time || 'unknown'}
              </p>
            </div>

            <div className="kk-card-subtle space-y-1.5 p-3.5">
              <div className="flex items-center justify-between">
                <span className="text-[11px] font-medium text-[var(--text-muted)]">
                  GitHub 最新版本
                </span>
                {checkResult ? (
                  checkResult.error ? (
                    <Badge variant="danger">检查失败</Badge>
                  ) : checkResult.update_available ? (
                    <Badge variant="coral-solid">有新版本</Badge>
                  ) : checkResult.is_dev ? (
                    <Badge variant="neutral">本地开发模式</Badge>
                  ) : (
                    <Badge variant="ok">已是最新</Badge>
                  )
                ) : (
                  <Badge variant="neutral">尚未检查</Badge>
                )}
              </div>
              <p className="font-mono text-sm font-semibold text-[var(--brand)]">
                {checkResult?.latest_version || '—'}
              </p>
              <p className="truncate text-[11px] text-[var(--text-secondary)]">
                {checkResult?.latest_message || '点击「重新检查」获取远端最新动态'}
              </p>
            </div>
          </div>

          {/* Runtime Capabilities */}
          <div className="kk-card-subtle flex flex-wrap items-center justify-between gap-2 px-3.5 py-2.5">
            <div className="flex flex-wrap items-center gap-2">
              <Badge variant={inDocker ? 'brand' : 'neutral'}>
                {inDocker ? 'Docker 容器环境' : '非容器进程'}
              </Badge>
              <Badge variant={dockerSockOK ? 'ok' : 'warn'}>
                {dockerSockOK ? 'Docker Socket 已连接' : 'Docker Socket 未挂载'}
              </Badge>
              <Badge variant={ffmpegOK ? 'ok' : 'warn'}>
                {ffmpegOK ? 'ffmpeg 已就绪' : 'ffmpeg 未安装'}
              </Badge>
            </div>
            {(checkResult?.current_image || versionInfo?.current_image) ? (
              <span className="max-w-full truncate font-mono text-[11px] text-[var(--text-muted)]">
                {checkResult?.current_image || versionInfo?.current_image}
              </span>
            ) : null}
          </div>

          {/* Live Progress Bar */}
          {updateState && updateState.status !== 'idle' ? (
            <div
              className={`rounded-lg border p-3.5 ${
                updateState.status === 'failed'
                  ? 'border-[var(--danger-soft-border)] bg-[var(--danger-soft)]'
                  : updateState.status === 'succeeded'
                    ? 'border-[var(--ok-soft-border)] bg-[var(--ok-soft)]'
                    : 'border-[var(--brand-soft-border)] bg-[var(--brand-soft)]'
              }`}
            >
              <div className="flex items-center justify-between gap-2">
                <span className="font-semibold text-[var(--text-primary)]">
                  {updateState.stage || updateState.status}
                </span>
                <span className="tabular-nums font-mono text-xs font-semibold text-[var(--text-primary)]">
                  {percent}%
                </span>
              </div>
              <div className="mt-2 h-2 w-full overflow-hidden rounded-full bg-[var(--bg-surface)]">
                <div
                  className={`h-full rounded-full transition-all ${
                    updateState.status === 'failed'
                      ? 'bg-[var(--danger-solid)]'
                      : updateState.status === 'succeeded'
                        ? 'bg-[var(--ok-solid)]'
                        : 'bg-[var(--brand-solid)]'
                  }`}
                  style={{ width: `${percent}%` }}
                />
              </div>
              <p className="mt-1.5 break-all font-mono text-[11px] text-[var(--text-secondary)]">
                {updateState.error || updateState.detail}
              </p>
              {updateState.status === 'restarting' ? (
                <div className="mt-2 flex items-center gap-1.5 text-[11px] font-medium text-[var(--brand)]">
                  <RefreshCw className="h-3 w-3 animate-spin" />
                  <span>正在等待新容器启动并通过健康检查，完成后将自动刷新页面...</span>
                </div>
              ) : null}
              {updateState.status === 'succeeded' && canSelfUpdate ? (
                <div className="mt-2.5 flex items-center justify-between gap-2">
                  <span className="text-[11px] text-[var(--text-secondary)]">
                    若确认远端已构建完成，也可强制重建容器。
                  </span>
                  <Button
                    size="xs"
                    variant="secondary"
                    loading={startingUpdate}
                    onClick={() => void handleApply(true)}
                  >
                    强制重新创建容器
                  </Button>
                </div>
              ) : null}
            </div>
          ) : null}

          {/* Recent Commits Changelog */}
          {checkResult?.commits && checkResult.commits.length > 0 ? (
            <div className="space-y-2">
              <div className="flex items-center justify-between">
                <span className="font-semibold text-[var(--text-primary)]">
                  最近更新提交 (main)
                </span>
                {checkResult.release_url ? (
                  <a
                    href={checkResult.release_url}
                    target="_blank"
                    rel="noreferrer"
                    className="inline-flex items-center gap-1 text-[11px] text-[var(--brand)] hover:underline"
                  >
                    在 GitHub 查看
                    <ExternalLink className="h-3 w-3" />
                  </a>
                ) : null}
              </div>
              <ul className="divide-y divide-[var(--border-subtle)] rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-subtle)]">
                {checkResult.commits.map((c) => (
                  <li
                    key={c.sha}
                    className="flex items-center justify-between gap-3 px-3 py-2"
                  >
                    <div className="min-w-0 flex-1">
                      <a
                        href={c.url || undefined}
                        target="_blank"
                        rel="noreferrer"
                        className="block truncate font-medium text-[var(--text-primary)] hover:text-[var(--brand)]"
                      >
                        {c.message}
                      </a>
                      <span className="tabular-nums text-[10px] text-[var(--text-muted)]">
                        {formatShortTime(c.date)}
                      </span>
                    </div>
                    <Badge variant="neutral" className="shrink-0 font-mono">
                      {c.short_sha}
                    </Badge>
                  </li>
                ))}
              </ul>
            </div>
          ) : null}

          {/* Manual CLI Fallback Notice */}
          {!canSelfUpdate ? (
            <div className="space-y-2 rounded-lg border border-[var(--warn-soft-border)] bg-[var(--warn-soft)] p-3.5">
              <div className="flex items-start gap-2 text-[var(--warn)]">
                <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0" />
                <div className="space-y-1">
                  <p className="font-semibold">当前无法从面板自动重启替换容器</p>
                  <p className="text-[11px] text-[var(--text-secondary)]">
                    如需开启 Web 一键更新，请在 NAS 的{' '}
                    <code className="font-mono">docker-compose.yml</code> 中给{' '}
                    <code className="font-mono">kurakeep.volumes</code> 增加挂载：{' '}
                    <code className="font-mono">/var/run/docker.sock:/var/run/docker.sock</code>{' '}
                    并重建一次容器。也可以直接使用下方命令手动升级：
                  </p>
                </div>
              </div>
              <div className="flex items-center justify-between gap-2 rounded-lg border border-[var(--border-strong)] bg-[var(--bg-surface)] px-3 py-2 font-mono text-[11px] text-[var(--text-primary)]">
                <span className="flex min-w-0 items-center gap-2 truncate">
                  <Terminal className="h-3.5 w-3.5 shrink-0 text-[var(--brand)]" />
                  <span className="truncate">{updateCmd}</span>
                </span>
                <Button size="xs" variant="ghost" onClick={() => void handleCopyCmd()}>
                  {copiedCmd ? (
                    <Check className="h-3.5 w-3.5 text-[var(--ok)]" />
                  ) : (
                    <Copy className="h-3.5 w-3.5" />
                  )}
                  {copiedCmd ? '已复制' : '复制'}
                </Button>
              </div>
            </div>
          ) : null}
        </div>

        <footer className="flex flex-wrap items-center justify-between gap-2 border-t border-[var(--border-subtle)] bg-[var(--bg-subtle)] px-5 py-3">
          <Button
            size="sm"
            variant="secondary"
            loading={checking}
            disabled={isUpdating}
            onClick={() => void handleCheck(true)}
          >
            <RefreshCw className="h-3.5 w-3.5" />
            重新检查版本
          </Button>

          <div className="flex items-center gap-2">
            {canSelfUpdate ? (
              confirmApply ? (
                <div className="flex items-center gap-2 rounded-lg border border-[var(--coral-soft-border)] bg-[var(--coral-soft)] px-2.5 py-1">
                  <span className="text-xs font-medium text-[var(--coral)]">
                    确认拉取并平滑重启替换容器？
                  </span>
                  <Button
                    size="xs"
                    variant="coral"
                    loading={startingUpdate}
                    onClick={() => {
                      setReconnecting(false);
                      void handleApply(false);
                    }}
                  >
                    确认升级
                  </Button>
                  <Button
                    size="xs"
                    variant="ghost"
                    onClick={() => setConfirmApply(false)}
                  >
                    取消
                  </Button>
                </div>
              ) : (
                <Button
                  size="sm"
                  variant={checkResult?.update_available ? 'coral' : 'primary'}
                  loading={startingUpdate}
                  disabled={isUpdating}
                  onClick={() => setConfirmApply(true)}
                >
                  {checkResult?.update_available ? (
                    <>
                      <ArrowDownToLine className="h-3.5 w-3.5" />
                      一键拉取更新
                    </>
                  ) : (
                    <>
                      <CheckCircle2 className="h-3.5 w-3.5" />
                      重新拉取 latest 镜像
                    </>
                  )}
                </Button>
              )
            ) : null}
            <Button size="sm" variant="ghost" onClick={onClose}>
              关闭
            </Button>
          </div>
        </footer>
      </div>
    </div>
  );
}
