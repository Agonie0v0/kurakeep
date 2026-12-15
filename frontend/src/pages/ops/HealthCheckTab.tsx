import { RefreshCw, Stethoscope } from 'lucide-react';
import { Callout, InlineRow, Panel } from '../../components/ui';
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

function buildProbes(d: DiagnosticsResult): Probe[] {
  const aiBadge = !d.ai.enabled
    ? { badge: '未启用', tone: '' }
    : d.ai.configured
      ? { badge: '就绪', tone: 'b-ok' }
      : { badge: '未配置', tone: 'b-warn' };

  const notifyProbe: Probe = d.notify
    ? {
        key: 'notify',
        label: '通知',
        badge: !d.notify.enabled ? '未开启' : d.notify.configured ? '已启用' : '待配置',
        tone: !d.notify.enabled ? '' : d.notify.configured ? 'b-ok' : 'b-warn',
        meta: join(
          d.notify.channels?.length ? d.notify.channels.join(' / ') : '',
          d.notify.message,
        ),
        actionRoute: 'settings',
        actionTab: 'notify',
        actionLabel: '通知设置',
      }
    : {
        key: 'notify',
        label: '通知',
        badge: '未开启',
        tone: '',
        meta: '',
        actionRoute: 'settings',
        actionTab: 'notify',
        actionLabel: '通知设置',
      };

  const embyProbe: Probe = d.emby
    ? {
        key: 'emby',
        label: 'Emby',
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
        meta: d.emby.message || '',
        actionRoute: 'settings',
        actionTab: 'emby',
        actionLabel: 'Emby 设置',
      }
    : {
        key: 'emby',
        label: 'Emby',
        badge: '未开启',
        tone: '',
        meta: '',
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
        meta: join(ms(d.tpdb.latency_ms), d.tpdb.message || '欧美影片资料'),
        actionRoute: 'settings',
        actionTab: 'storage',
        actionLabel: '资料源设置',
      }
    : null;

  return [
    {
      key: 'storage',
      label: `云盘${d.storage.backend ? ` ${d.storage.backend.toUpperCase()}` : ''}`,
      badge: d.storage.ok ? '在线' : '异常',
      tone: d.storage.ok ? 'b-ok' : 'b-danger',
      meta: join(ms(d.storage.latency_ms), d.storage.message),
      actionRoute: 'settings',
      actionTab: 'storage',
      actionLabel: '云盘设置',
    },
    {
      key: 'mt-internal',
      label: 'MetaTube 服务',
      badge: d.metatube_service.ok ? '在线' : '异常',
      tone: d.metatube_service.ok ? 'b-ok' : 'b-danger',
      meta: join(
        d.metatube_service.ok ? `${d.metatube_service.providers_count} 个影片源` : '',
        ms(d.metatube_service.latency_ms),
        d.metatube_service.message,
      ),
      actionRoute: 'settings',
      actionTab: 'storage',
      actionLabel: '资料源设置',
    },
    {
      key: 'mt-external',
      label: 'MetaTube 搜索',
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
      label: '定时整理',
      badge: d.scheduler.enabled ? '已启用' : '手动模式',
      tone: d.scheduler.enabled ? 'b-ok' : '',
      meta: join(
        d.scheduler.last_run_at ? `上次 ${formatShortTime(d.scheduler.last_run_at)}` : '',
        d.scheduler.next_run_at ? `下次 ${formatShortTime(d.scheduler.next_run_at)}` : '',
      ),
      actionRoute: 'settings',
      actionTab: 'engine',
      actionLabel: '整理计划',
    },
  ];
}

export interface HealthCheckTabProps {
  onNavigate?: (page: NavPage, subTab?: string) => void;
}

export function HealthCheckTab({ onNavigate }: HealthCheckTabProps) {
  const { diagnostics, loading, error, runCheck } = useDiagnostics();
  return (
    <div className="stack" data-testid="ops-health-page">
      <div className="kk-bar">
        <span className="t-meta">
          {diagnostics ? `上次检查 ${formatShortTime(diagnostics.checked_at)}` : '暂无检查记录'}
        </span>
        <button
          type="button"
          className="btn btn-primary"
          disabled={loading}
          onClick={() => void runCheck()}
          data-testid="run-diagnostics"
        >
          {loading ? <RefreshCw size={14} className="kk-spin" /> : <Stethoscope size={14} />}
          {loading ? '检查中…' : '检查连接'}
        </button>
      </div>
      {error && <Callout role="alert" tone="danger">{error}</Callout>}
      {diagnostics && (
        <Panel aria-busy={loading}>
          <div className="health-grid" data-testid="health-panel">
            {buildProbes(diagnostics).map((p) => (
              <div className="kv u-gap-1" key={p.key}>
                <InlineRow justify="between" gap="2">
                  <span className="t-item">{p.label}</span>
                  <span className={`badge ${p.tone}`}>{p.badge}</span>
                </InlineRow>
                {p.meta && <span className="t-meta mono u-break-word">{p.meta}</span>}
                {p.actionRoute && onNavigate && (
                  <div>
                    <button className="text-button" onClick={() => onNavigate(p.actionRoute!, p.actionTab)}>
                      {p.actionLabel} →
                    </button>
                  </div>
                )}
              </div>
            ))}
          </div>
        </Panel>
      )}
    </div>
  );
}
