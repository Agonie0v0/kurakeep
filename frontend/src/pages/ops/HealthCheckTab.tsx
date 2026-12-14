import { useEffect, useRef } from 'react';
import { RefreshCw, Stethoscope } from 'lucide-react';
import { useToast } from '../../components/Toast';
import { InlineRow, Panel, Skeleton } from '../../components/ui';
import { useDiagnostics } from '../../lib/diagnostics';
import { formatShortTime } from '../../lib/format';
import type { DiagnosticsResult, NavPage, SettingsTabId } from '../../types/api';

interface Probe {
  key: string;
  label: string;
  badge: string;
  tone: string;
  meta: string;
  actionRoute?: NavPage;
  actionTab?: SettingsTabId;
  actionLabel?: string;
}

const ms = (n: number | undefined) => (n && n > 0 ? `${n} ms` : '');
const join = (...parts: Array<string | undefined>) =>
  parts.filter(Boolean).join(' · ');

const PROBE_LABELS = [
  '存储后端',
  'MetaTube 内网',
  'MetaTube 外网',
  'ThePornDB',
  'FFmpeg',
  'AI 助手',
  '推送通知',
  'Emby 联动',
  '后台定时调度',
];

function buildProbes(d: DiagnosticsResult): Probe[] {
  const aiBadge = !d.ai.enabled
    ? { badge: '未启用', tone: '' }
    : d.ai.configured
      ? { badge: '就绪', tone: 'b-ok' }
      : { badge: '未配置', tone: 'b-warn' };

  const notifyProbe: Probe = d.notify
    ? {
        key: 'notify',
        label: '推送通知',
        badge: !d.notify.enabled ? '未开启' : d.notify.configured ? '已启用' : '待配置',
        tone: !d.notify.enabled ? '' : d.notify.configured ? 'b-ok' : 'b-warn',
        meta: join(
          d.notify.channels?.length ? d.notify.channels.join(' / ') : '',
          d.notify.message,
        ),
        actionRoute: 'settings',
        actionTab: 'notify',
        actionLabel: '推送设置',
      }
    : {
        key: 'notify',
        label: '推送通知',
        badge: '未开启',
        tone: '',
        meta: 'Telegram / Bark / Webhook（默认关闭）',
        actionRoute: 'settings',
        actionTab: 'notify',
        actionLabel: '推送设置',
      };

  const embyProbe: Probe = d.emby
    ? {
        key: 'emby',
        label: 'Emby 联动',
        badge: !d.emby.enabled
          ? '未开启'
          : !d.emby.configured
            ? '待配置'
            : d.emby.ok
              ? '在线'
              : '异常',
        tone: !d.emby.enabled
          ? ''
          : !d.emby.configured
            ? 'b-warn'
            : d.emby.ok
              ? 'b-ok'
              : 'b-danger',
        meta: d.emby.message || '定点刷新与入库验收',
        actionRoute: 'settings',
        actionTab: 'emby',
        actionLabel: 'Emby 设置',
      }
    : {
        key: 'emby',
        label: 'Emby 联动',
        badge: '未开启',
        tone: '',
        meta: '定点刷新与异步验收（默认关闭）',
        actionRoute: 'settings',
        actionTab: 'emby',
        actionLabel: 'Emby 设置',
      };

  const tpdbProbe: Probe | null = d.tpdb
    ? {
        key: 'tpdb',
        label: 'ThePornDB',
        badge: !d.tpdb.enabled
          ? '未开启'
          : !d.tpdb.configured
            ? '待配置'
            : d.tpdb.ok
              ? '在线'
              : '异常',
        tone: !d.tpdb.enabled
          ? ''
          : !d.tpdb.configured
            ? 'b-warn'
            : d.tpdb.ok
              ? 'b-ok'
              : 'b-danger',
        meta: join(ms(d.tpdb.latency_ms), d.tpdb.message || '欧美分类刮削源'),
        actionRoute: 'settings',
        actionTab: 'storage',
        actionLabel: '刮削源设置',
      }
    : null;

  return [
    {
      key: 'storage',
      label: `存储后端${d.storage.backend ? ` ${d.storage.backend.toUpperCase()}` : ''}`,
      badge: d.storage.ok ? '在线' : '异常',
      tone: d.storage.ok ? 'b-ok' : 'b-danger',
      meta: join(ms(d.storage.latency_ms), d.storage.message),
      actionRoute: 'settings',
      actionTab: 'storage',
      actionLabel: '存储设置',
    },
    {
      key: 'mt-internal',
      label: 'MetaTube 内网',
      badge: d.metatube_service.ok ? '在线' : '异常',
      tone: d.metatube_service.ok ? 'b-ok' : 'b-danger',
      meta: join(
        d.metatube_service.ok ? `${d.metatube_service.providers_count} 个影片源` : '',
        ms(d.metatube_service.latency_ms),
        d.metatube_service.message,
      ),
      actionRoute: 'settings',
      actionTab: 'storage',
      actionLabel: '刮削源设置',
    },
    {
      key: 'mt-external',
      label: 'MetaTube 外网',
      badge: d.metatube_scrape.ok ? '在线' : '异常',
      tone: d.metatube_scrape.ok ? 'b-ok' : 'b-danger',
      meta: join(
        d.metatube_scrape.provider,
        ms(d.metatube_scrape.latency_ms),
        d.metatube_scrape.message,
      ),
    },
    ...(tpdbProbe ? [tpdbProbe] : []),
    {
      key: 'ffmpeg',
      label: 'FFmpeg',
      badge: d.ffmpeg.ok ? '就绪' : '不可用',
      tone: d.ffmpeg.ok ? 'b-ok' : 'b-danger',
      meta: d.ffmpeg.message,
      actionRoute: 'settings',
      actionTab: 'media',
      actionLabel: '封面设置',
    },
    {
      key: 'ai',
      label: 'AI 助手',
      ...aiBadge,
      meta: join(d.ai.model, d.ai.message),
      actionRoute: 'settings',
      actionTab: 'media',
      actionLabel: 'AI 设置',
    },
    notifyProbe,
    embyProbe,
    {
      key: 'scheduler',
      label: '后台定时调度',
      badge: d.scheduler.enabled ? '已启用' : '手动模式',
      tone: d.scheduler.enabled ? 'b-ok' : '',
      meta: join(
        d.scheduler.last_run_at ? `上次 ${formatShortTime(d.scheduler.last_run_at)}` : '',
        d.scheduler.next_run_at ? `下次 ${formatShortTime(d.scheduler.next_run_at)}` : '',
      ),
      actionRoute: 'settings',
      actionTab: 'engine',
      actionLabel: '调度设置',
    },
  ];
}

export interface HealthCheckTabProps {
  onNavigate?: (page: NavPage, subTab?: string) => void;
  autoDiagnose?: boolean;
  onAutoDiagnoseHandled?: () => void;
}

export function HealthCheckTab({
  onNavigate,
  autoDiagnose = false,
  onAutoDiagnoseHandled,
}: HealthCheckTabProps) {
  const toast = useToast();
  const {
    diagnostics: diag,
    loading: diagLoading,
    initialized,
    error: diagError,
    hasChecked,
    runCheck,
  } = useDiagnostics();

  const autoCheckedRef = useRef(false);
  useEffect(() => {
    if (!autoDiagnose) return;
    onAutoDiagnoseHandled?.();
    autoCheckedRef.current = true;
    void runCheck(true);
  }, [autoDiagnose, onAutoDiagnoseHandled, runCheck]);

  useEffect(() => {
    if (autoDiagnose) return;
    if (!initialized || diagLoading || autoCheckedRef.current) return;
    if (!hasChecked || diag?.stale) {
      autoCheckedRef.current = true;
      void runCheck(false);
    }
  }, [autoDiagnose, initialized, diagLoading, hasChecked, diag?.stale, runCheck]);

  const prevErrorRef = useRef('');
  useEffect(() => {
    if (diagError && diagError !== prevErrorRef.current) {
      toast.error('体检失败', diagError);
    }
    prevErrorRef.current = diagError;
  }, [diagError, toast]);

  const probes = diag ? buildProbes(diag) : null;
  const diagFailed = Boolean(diagError && !probes);

  let cacheSummaryText = '全链路连接与依赖状态检查';
  if (diag?.checked_at) {
    const baseTime = `上次体检 ${formatShortTime(diag.checked_at)}`;
    if (!diag.stale && typeof diag.expires_at === 'number' && diag.expires_at > 0) {
      const remainMin = Math.max(
        1,
        Math.ceil((diag.expires_at - Math.floor(Date.now() / 1000)) / 60),
      );
      cacheSummaryText = `${baseTime} · 缓存有效（剩余 ${remainMin} 分钟）`;
    } else if (diag.stale) {
      cacheSummaryText = `${baseTime} · 缓存已过期`;
    } else {
      cacheSummaryText = baseTime;
    }
  }

  return (
    <div className="stack" data-testid="ops-health-page">
      <div className="kk-bar">
        <span className="t-meta">{cacheSummaryText}</span>
        <button
          type="button"
          className="btn btn-primary"
          disabled={diagLoading}
          onClick={() => void runCheck(true)}
          data-testid="run-diagnostics"
        >
          {diagLoading ? (
            <RefreshCw size={14} className="kk-spin" aria-hidden="true" />
          ) : (
            <Stethoscope size={14} aria-hidden="true" />
          )}
          {diagLoading ? '体检中…' : '一键重新体检'}
        </button>
      </div>

      <Panel title="全链路健康检查" aria-busy={diagLoading}>
        <div className="health-grid" data-testid="health-panel">
          {probes
            ? probes.map((p) => (
                <div className="kv u-gap-1" key={p.key}>
                  <InlineRow justify="between" gap="2">
                    <span className="t-item">{p.label}</span>
                    <span className={`badge ${p.tone}`}>{p.badge}</span>
                  </InlineRow>
                  <span className="t-meta mono u-break-word">{p.meta || '—'}</span>
                  {p.actionRoute && onNavigate ? (
                    <div>
                      <button
                        type="button"
                        className="text-button"
                        onClick={() => onNavigate(p.actionRoute!, p.actionTab)}
                      >
                        {p.actionLabel} →
                      </button>
                    </div>
                  ) : null}
                </div>
              ))
            : PROBE_LABELS.map((label) => (
                <div className="kv u-gap-1" key={label}>
                  <InlineRow justify="between" gap="2">
                    <span className="t-item">{label}</span>
                    <span className={`badge ${diagFailed ? 'b-danger' : ''}`}>
                      {diagFailed ? '失败' : '检测中'}
                    </span>
                  </InlineRow>
                  {diagFailed ? (
                    <span className="t-meta">体检请求失败，请重试</span>
                  ) : (
                    <Skeleton size="sm" width="70" />
                  )}
                </div>
              ))}
        </div>
      </Panel>
    </div>
  );
}
