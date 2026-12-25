import { Fragment, useEffect, useMemo, useRef, useState, type ReactNode } from 'react';
import {
  ArrowUpCircle,
  Check,
  ChevronDown,
  ChevronRight,
  CircleAlert,
  Copy,
  ExternalLink,
  FileText,
  GitCommitHorizontal,
  Layers,
  Package,
  RefreshCw,
  Server,
  Sparkles,
  Terminal,
} from 'lucide-react';
import { api } from '../lib/api';
import { formatDisplayVersion, formatShortTime, formatTimestamp } from '../lib/format';
import { safeExternalHref } from '../lib/url';
import type {
  ReleaseSummary,
  SystemVersionInfo,
  UpdateCheckResponse,
  UpdateState,
} from '../types/api';
import { useToast } from './Toast';
import { Badge, Button, InlineRow, ProgressBar } from './ui';

export interface UpdateSettingsProps {
  versionInfo: SystemVersionInfo | null;
  updateCheck: UpdateCheckResponse | null;
  liveUpdateState: UpdateState | null;
  checking: boolean;
  onCheck: (force: boolean) => Promise<void>;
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

interface ParsedSemver {
  major: number;
  minor: number;
  patch: number;
  prerelease: string;
}

function normalizeVersionTag(raw?: string | null): string {
  if (!raw) return '';
  let s = raw.trim();
  if (s.startsWith('v') || s.startsWith('V')) {
    s = s.slice(1);
  }
  const plusIdx = s.indexOf('+');
  if (plusIdx >= 0) {
    s = s.slice(0, plusIdx);
  }
  return s.trim().toLowerCase();
}

function parseSimpleSemver(raw?: string | null): ParsedSemver | null {
  const s = normalizeVersionTag(raw);
  if (!s) return null;
  const dashIdx = s.indexOf('-');
  const core = dashIdx >= 0 ? s.slice(0, dashIdx) : s;
  const prerelease = dashIdx >= 0 ? s.slice(dashIdx + 1) : '';
  if (dashIdx >= 0 && !prerelease) return null;
  const parts = core.split('.');
  if (parts.length < 2 || parts.length > 3) return null;
  const nums: [number, number, number] = [0, 0, 0];
  for (let i = 0; i < parts.length; i += 1) {
    const part = parts[i] ?? '';
    if (!/^\d+$/.test(part)) return null;
    nums[i] = Number(part);
  }
  return { major: nums[0], minor: nums[1], patch: nums[2], prerelease };
}

function compareSimpleSemver(a: ParsedSemver, b: ParsedSemver): number {
  if (a.major !== b.major) return a.major < b.major ? -1 : 1;
  if (a.minor !== b.minor) return a.minor < b.minor ? -1 : 1;
  if (a.patch !== b.patch) return a.patch < b.patch ? -1 : 1;
  if (a.prerelease === b.prerelease) return 0;
  if (!a.prerelease) return 1;
  if (!b.prerelease) return -1;
  return a.prerelease < b.prerelease ? -1 : 1;
}

function isSameVersionTag(tag: string, currentVersion?: string | null): boolean {
  const a = normalizeVersionTag(tag);
  const b = normalizeVersionTag(currentVersion);
  return Boolean(a && b && a === b);
}

function isNewerThanCurrent(tag: string, currentVersion?: string | null): boolean {
  const relVer = parseSimpleSemver(tag);
  const curVer = parseSimpleSemver(currentVersion);
  if (!relVer || !curVer) return false;
  return compareSimpleSemver(relVer, curVer) > 0;
}

function renderInlineMarkdown(text: string): ReactNode[] {
  const nodes: ReactNode[] = [];
  const tokenRe = /(`[^`\n]+`|\*\*[^*\n]+\*\*|\[[^\]\n]+\]\(([^)\s]+)\))/g;
  let lastIndex = 0;
  let match: RegExpExecArray | null;
  let keyIdx = 0;

  while ((match = tokenRe.exec(text)) !== null) {
    if (match.index > lastIndex) {
      nodes.push(text.slice(lastIndex, match.index));
    }
    const token = match[0];
    if (token.startsWith('`') && token.endsWith('`')) {
      nodes.push(
        <code
          key={`code-${keyIdx++}`}
          className="kk-mono"
          style={{
            padding: '0.0625rem 0.3125rem',
            borderRadius: '4px',
            background: 'var(--surface-2)',
            fontSize: '0.85em',
          }}
        >
          {token.slice(1, -1)}
        </code>,
      );
    } else if (token.startsWith('**') && token.endsWith('**')) {
      nodes.push(
        <strong key={`bold-${keyIdx++}`} style={{ color: 'var(--ink)' }}>
          {token.slice(2, -2)}
        </strong>,
      );
    } else if (token.startsWith('[')) {
      const labelEnd = token.indexOf('](');
      const label = labelEnd > 1 ? token.slice(1, labelEnd) : token;
      const href = safeExternalHref(match[2]);
      if (href) {
        nodes.push(
          <a
            key={`link-${keyIdx++}`}
            href={href}
            target="_blank"
            rel="noopener noreferrer"
            style={{ color: 'var(--accent)', textDecoration: 'underline' }}
          >
            {label}
          </a>,
        );
      } else {
        nodes.push(label);
      }
    } else {
      nodes.push(token);
    }
    lastIndex = tokenRe.lastIndex;
  }

  if (lastIndex < text.length) {
    nodes.push(text.slice(lastIndex));
  }
  return nodes;
}

type MarkdownBlock =
  | { type: 'heading'; level: number; text: string }
  | { type: 'ul'; items: string[] }
  | { type: 'ol'; items: string[] }
  | { type: 'hr' }
  | { type: 'paragraph'; text: string };

function parseReleaseMarkdown(raw: string): MarkdownBlock[] {
  const lines = raw.replace(/\r\n/g, '\n').split('\n');
  const blocks: MarkdownBlock[] = [];
  let i = 0;

  while (i < lines.length) {
    const trimmed = (lines[i] ?? '').trim();
    if (!trimmed) {
      i += 1;
      continue;
    }

    if (/^([-*_])\1{2,}$/.test(trimmed)) {
      blocks.push({ type: 'hr' });
      i += 1;
      continue;
    }

    const headingMatch = trimmed.match(/^(#{1,4})\s+(.+)$/);
    if (headingMatch && headingMatch[1] && headingMatch[2]) {
      blocks.push({
        type: 'heading',
        level: headingMatch[1].length,
        text: headingMatch[2].trim(),
      });
      i += 1;
      continue;
    }

    if (/^[-*•]\s+/.test(trimmed)) {
      const items: string[] = [];
      while (i < lines.length) {
        const cur = (lines[i] ?? '').trim();
        const bulletMatch = cur.match(/^[-*•]\s+(.+)$/);
        if (!bulletMatch || !bulletMatch[1]) break;
        items.push(bulletMatch[1].trim());
        i += 1;
      }
      if (items.length > 0) {
        blocks.push({ type: 'ul', items });
        continue;
      }
    }

    if (/^\d+\.\s+/.test(trimmed)) {
      const items: string[] = [];
      while (i < lines.length) {
        const cur = (lines[i] ?? '').trim();
        const numMatch = cur.match(/^\d+\.\s+(.+)$/);
        if (!numMatch || !numMatch[1]) break;
        items.push(numMatch[1].trim());
        i += 1;
      }
      if (items.length > 0) {
        blocks.push({ type: 'ol', items });
        continue;
      }
    }

    const paraLines: string[] = [];
    while (i < lines.length) {
      const cur = (lines[i] ?? '').trim();
      if (
        !cur ||
        /^#{1,4}\s+/.test(cur) ||
        /^[-*•]\s+/.test(cur) ||
        /^\d+\.\s+/.test(cur) ||
        /^([-*_])\1{2,}$/.test(cur)
      ) {
        break;
      }
      paraLines.push(cur);
      i += 1;
    }
    if (paraLines.length > 0) {
      blocks.push({ type: 'paragraph', text: paraLines.join(' ') });
    }
  }

  return blocks;
}

function ReleaseNotesBody({ body }: { body: string }) {
  const blocks = useMemo(() => parseReleaseMarkdown(body || ''), [body]);
  if (blocks.length === 0) {
    return (
      <p className="t-meta" style={{ margin: 0 }}>
        该版本未提供更新说明
      </p>
    );
  }

  return (
    <div
      className="u-break-word"
      style={{
        display: 'grid',
        gap: '0.4375rem',
        fontSize: '0.8125rem',
        lineHeight: 1.6,
        color: 'var(--ink-2, var(--ink))',
      }}
    >
      {blocks.map((block, idx) => {
        if (block.type === 'hr') {
          return (
            <hr
              key={idx}
              style={{
                border: 0,
                borderTop: '1px solid var(--line-soft)',
                margin: '0.25rem 0',
              }}
            />
          );
        }
        if (block.type === 'heading') {
          return (
            <div
              key={idx}
              style={{
                fontWeight: 600,
                fontSize: block.level <= 2 ? '0.875rem' : '0.8125rem',
                color: 'var(--ink)',
                marginTop: idx === 0 ? 0 : '0.25rem',
              }}
            >
              {renderInlineMarkdown(block.text)}
            </div>
          );
        }
        if (block.type === 'ul') {
          return (
            <ul
              key={idx}
              style={{
                margin: 0,
                paddingLeft: '1.25rem',
                display: 'grid',
                gap: '0.25rem',
              }}
            >
              {block.items.map((item, itemIdx) => (
                <li key={itemIdx}>{renderInlineMarkdown(item)}</li>
              ))}
            </ul>
          );
        }
        if (block.type === 'ol') {
          return (
            <ol
              key={idx}
              style={{
                margin: 0,
                paddingLeft: '1.25rem',
                display: 'grid',
                gap: '0.25rem',
              }}
            >
              {block.items.map((item, itemIdx) => (
                <li key={itemIdx}>{renderInlineMarkdown(item)}</li>
              ))}
            </ol>
          );
        }
        return (
          <p key={idx} style={{ margin: 0 }}>
            {renderInlineMarkdown(block.text)}
          </p>
        );
      })}
    </div>
  );
}

function shouldShowReleaseTitle(rel: ReleaseSummary): boolean {
  const name = rel.name?.trim() || '';
  const tag = rel.tag_name?.trim() || '';
  if (!name) return false;
  const lowerName = name.toLowerCase();
  const lowerTag = tag.toLowerCase();
  return (
    lowerName !== lowerTag &&
    lowerName !== `kurakeep ${lowerTag}` &&
    lowerName !== `release ${lowerTag}`
  );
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
  const [expandedMap, setExpandedMap] = useState<Record<string, boolean>>({});

  const copyTimerRef = useRef<number | undefined>(undefined);
  const baselineCommitRef = useRef('');
  const sawDowntimeRef = useRef(false);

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
    if (healthPhase !== 'idle') return;
    if (statusKind === 'restarting') {
      baselineCommitRef.current = cur?.commit || baselineCommitRef.current;
      setHealthPhase('waiting_restart');
    }
  }, [statusKind, healthPhase, cur?.commit]);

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
    toast.success('更新完成', '正在刷新页面…');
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
        '正在更新',
        '正在下载更新，稍后将自动重新连接。',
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
  const releases = useMemo(
    () => updateCheck?.releases ?? [],
    [updateCheck?.releases],
  );
  const commits = useMemo(
    () => updateCheck?.commits ?? [],
    [updateCheck?.commits],
  );
  const latestStableTag = useMemo(() => {
    const firstStable = releases.find((r) => !r.prerelease);
    return firstStable?.tag_name || '';
  }, [releases]);

  const defaultExpandedTags = useMemo(() => {
    const set = new Set<string>();
    const first = releases[0];
    if (first) {
      set.add(first.tag_name);
    }
    if (latestStableTag) {
      set.add(latestStableTag);
    }
    let newerExpanded = 0;
    for (const rel of releases) {
      if (newerExpanded >= 3) break;
      if (isNewerThanCurrent(rel.tag_name, cur?.version)) {
        set.add(rel.tag_name);
        newerExpanded += 1;
      }
    }
    return set;
  }, [releases, latestStableTag, cur?.version]);

  function isReleaseExpanded(tag: string): boolean {
    if (Object.prototype.hasOwnProperty.call(expandedMap, tag)) {
      return Boolean(expandedMap[tag]);
    }
    return defaultExpandedTags.has(tag);
  }

  function toggleRelease(tag: string) {
    setExpandedMap((prev) => ({
      ...prev,
      [tag]: !isReleaseExpanded(tag),
    }));
  }

  const latestLabel = updateCheck?.latest_version
    ? /^v\d/i.test(updateCheck.latest_version.trim())
      ? formatDisplayVersion(updateCheck.latest_version)
      : updateCheck.latest_version.trim()
    : updateCheck?.latest_short_commit || '';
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
    <Badge variant="neutral">当前版本</Badge>
  ) : updateCheck ? (
    <Badge variant="ok">已是最新</Badge>
  ) : (
    <Badge variant="neutral">待检查</Badge>
  );

  return (
    <div className="stack">
      <div className="stack-sm">
        <div className="opt-row">
          <div className="row-act">
            {statusBadge}
          </div>
          <div className="row-act">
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
                <RefreshCw size={13} aria-hidden="true" />
                重新下载镜像
              </Button>
            ) : null}
            <Button
              size="sm"
              variant={updateCheck?.update_available ? 'secondary' : 'primary'}
              loading={checking}
              disabled={updatingNow}
              onClick={() => void onCheck(true)}
            >
              <RefreshCw
                size={13}
                className={checking ? 'kk-spin' : undefined}
                aria-hidden="true"
              />
              {checking ? '检查中…' : '检查更新'}
            </Button>
          </div>
        </div>

        <div className="update-kv-grid">
          <div className="kv">
            <div className="opt-row">
              <span className="t-label">当前版本</span>
              <Package size={14} className="muted" aria-hidden="true" />
            </div>
            <div className="kv-v mono t-item">{formatDisplayVersion(cur?.version)}</div>
          </div>

          <div className="kv">
            <div className="opt-row">
              <span className="t-label">最新版本</span>
              <Sparkles size={14} className="muted" aria-hidden="true" />
            </div>
            <div className="kv-v mono t-item">{latestLabel || '—'}</div>
          </div>

        </div>
        <details className="setup-fold">
          <summary>版本详情</summary>
          <div className="update-kv-grid">
            <div className="kv">
              <div className="opt-row">
                <span className="t-label">运行环境</span>
                <Server size={14} className="muted" aria-hidden="true" />
              </div>
              <div className="kv-v t-item">
                {inDocker ? 'Docker 容器' : '本地运行'}
              </div>
              <div className="t-meta">
                {dockerSockOK ? 'Socket 已挂载' : '未挂载 Socket'} ·{' '}
                {ffmpegOK ? 'FFmpeg 就绪' : 'FFmpeg 未就绪'}
              </div>
            </div>
            <div className="kv">
              <div className="opt-row">
                <span className="t-label">镜像与仓库</span>
                <Layers size={14} className="muted" aria-hidden="true" />
              </div>
              <div
                className="kv-v mono kk-truncate"
                title={currentImage || undefined}
              >
                {currentImage || '—'}
              </div>
              <div className="t-meta">
                <a
                  className="text-button kk-mono u-max-w-full u-min-w-0"
                  href={repoHref}
                  target="_blank"
                  rel="noopener noreferrer"
                >
                  <span className="kk-truncate">
                    {cur?.repo || 'Agonie0v0/kurakeep'}
                  </span>
                  <ExternalLink size={12} aria-hidden="true" />
                </a>
              </div>
            </div>
          </div>
          <div className="t-meta mono">
            {cur?.short_commit || 'local'} · {formatTimestamp(cur?.build_time)}
            {updateCheck?.latest_date ? ` · 最新发布于 ${formatShortTime(updateCheck.latest_date)}` : ''}
          </div>
        </details>
      </div>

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
          <div className="opt-row">
            <strong className="t-item">
              {healthPhase === 'ready_reloading'
                ? '更新完成，正在刷新…'
                : healthPhase === 'waiting_restart'
                  ? '正在等待服务重启…'
                  : effectiveState?.stage || statusKind}
            </strong>
            <span className="kk-mono tabular-nums t-label u-fw-semibold u-ink">
              {progressPct}%
            </span>
          </div>
          <div className="prism-progress">
            <ProgressBar value={progressPct} ariaLabel="容器更新进度" />
          </div>
          {effectiveState?.detail ? (
            <span className="kk-mono t-meta">
              {effectiveState.error || effectiveState.detail}
            </span>
          ) : null}
        </div>
      ) : null}

      {updateCheck && !issue && updateCheck.update_available ? (
        <div className="update-summary" role="status">
          <div className="u-min-w-0">
            <strong className="t-item u-block">
              发现新版本：{latestLabel}
            </strong>
            <span className="t-meta">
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
                className="btn btn-sm"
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
          <div className="u-flex-wrap-item">
            <strong className="t-item u-block">
              {confirmMode === 'force_pull'
                ? '重新下载当前镜像并重建容器？'
                : '下载更新并重启容器？'}
            </strong>
            <span className="t-meta">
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
              {confirmMode === 'force_pull' ? '确认重新下载' : '确认更新'}
            </Button>
          </div>
        </div>
      ) : null}

      {!canSelfUpdate ? (
        <div className="kv u-gap-2" role="note">
          <InlineRow gap="2" className="t-meta u-warn u-fw-semibold">
            <CircleAlert size={15} aria-hidden="true" />
            <span>
              {inDocker
                ? '未挂载 /var/run/docker.sock，请使用下方命令更新'
                : '非 Docker 环境，请使用命令行更新'}
            </span>
          </InlineRow>
          <div className="kk-input-row">
            <div className="update-cmd-box prism-code-panel">
              <Terminal
                size={14}
                className="u-accent u-shrink-0"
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

      {releases.length > 0 ? (
        <div className="stack-sm" aria-label="版本更新日志">
          <div className="opt-row">
            <InlineRow gap="2">
              <FileText size={14} className="muted" aria-hidden="true" />
              <strong className="t-item">版本更新日志</strong>
            </InlineRow>
            <span className="t-meta">共 {releases.length} 个版本</span>
          </div>

          <div style={{ display: 'grid', gap: '0.5rem' }}>
            {releases.map((rel) => {
              const expanded = isReleaseExpanded(rel.tag_name);
              const isCurrent = isSameVersionTag(rel.tag_name, cur?.version);
              const isLatestStable = Boolean(
                latestStableTag && rel.tag_name === latestStableTag,
              );
              const relHref = safeExternalHref(rel.url);
              const showTitle = shouldShowReleaseTitle(rel);

              return (
                <Fragment key={rel.tag_name}>
                  <div
                    className="kv"
                    style={{
                      padding: 0,
                      overflow: 'hidden',
                    }}
                  >
                    <div
                      style={{
                        display: 'flex',
                        alignItems: 'center',
                        justifyContent: 'space-between',
                        gap: '0.5rem',
                        padding: '0.625rem 0.75rem',
                      }}
                    >
                      <button
                        type="button"
                        aria-expanded={expanded}
                        onClick={() => toggleRelease(rel.tag_name)}
                        style={{
                          flex: '1 1 auto',
                          minWidth: 0,
                          display: 'flex',
                          alignItems: 'center',
                          flexWrap: 'wrap',
                          gap: '0.375rem 0.5rem',
                          background: 'transparent',
                          border: 0,
                          padding: 0,
                          color: 'inherit',
                          textAlign: 'left',
                          cursor: 'pointer',
                        }}
                      >
                        {expanded ? (
                          <ChevronDown
                            size={15}
                            className="muted u-shrink-0"
                            aria-hidden="true"
                          />
                        ) : (
                          <ChevronRight
                            size={15}
                            className="muted u-shrink-0"
                            aria-hidden="true"
                          />
                        )}
                        <span className="mono t-item u-fw-semibold">
                          {rel.tag_name}
                        </span>
                        {showTitle ? (
                          <span
                            className="t-meta u-break-word"
                            style={{ color: 'var(--ink)' }}
                          >
                            {rel.name}
                          </span>
                        ) : null}
                        {isLatestStable ? (
                          <Badge variant="brand">最新版本</Badge>
                        ) : null}
                        {isCurrent ? (
                          <Badge variant="ok">当前版本</Badge>
                        ) : null}
                        {rel.prerelease ? (
                          <Badge variant="warn">预发布</Badge>
                        ) : null}
                      </button>

                      <div
                        className="u-shrink-0"
                        style={{
                          display: 'inline-flex',
                          alignItems: 'center',
                          gap: '0.5rem',
                        }}
                      >
                        {rel.published_at ? (
                          <span className="t-meta kk-mono">
                            {formatShortTime(rel.published_at)}
                          </span>
                        ) : null}
                        {relHref ? (
                          <a
                            className="text-button t-meta"
                            href={relHref}
                            target="_blank"
                            rel="noopener noreferrer"
                            title={`在 GitHub 查看 ${rel.tag_name}`}
                            aria-label={`在 GitHub 查看 ${rel.tag_name}`}
                          >
                            <ExternalLink size={13} aria-hidden="true" />
                          </a>
                        ) : null}
                      </div>
                    </div>

                    {expanded ? (
                      <div
                        style={{
                          borderTop: '1px solid var(--line-soft)',
                          padding: '0.6875rem 0.875rem 0.75rem',
                        }}
                      >
                        <ReleaseNotesBody body={rel.body} />
                      </div>
                    ) : null}
                  </div>
                </Fragment>
              );
            })}
          </div>
        </div>
      ) : commits.length > 0 ? (
        <div className="stack-sm" aria-label="最近提交记录">
          <div className="opt-row">
            <InlineRow gap="2">
              <GitCommitHorizontal
                size={14}
                className="muted"
                aria-hidden="true"
              />
              <strong className="t-item">最近提交记录</strong>
            </InlineRow>
            <span className="t-meta">共 {commits.length} 条</span>
          </div>
          <div className="kv">
            <ul className="update-commit-list">
              {commits.map((c) => {
                const commitHref = safeExternalHref(c.url);
                return (
                  <li key={c.sha} className="update-commit-row">
                    <div
                      className="u-min-w-0"
                      style={{
                        display: 'flex',
                        alignItems: 'center',
                        gap: '0.5rem',
                        flex: '1 1 12rem',
                      }}
                    >
                      {commitHref ? (
                        <a
                          className="text-button kk-mono u-shrink-0"
                          href={commitHref}
                          target="_blank"
                          rel="noopener noreferrer"
                        >
                          {c.short_sha}
                        </a>
                      ) : (
                        <span className="kk-mono u-shrink-0">{c.short_sha}</span>
                      )}
                      <span className="u-break-word">{c.message}</span>
                    </div>
                    {c.date ? (
                      <span className="t-meta kk-mono u-shrink-0">
                        {formatShortTime(c.date)}
                      </span>
                    ) : null}
                  </li>
                );
              })}
            </ul>
          </div>
        </div>
      ) : null}

    </div>
  );
}
