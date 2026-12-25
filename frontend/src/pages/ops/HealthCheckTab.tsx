import { useEffect, useState } from 'react';
import { Download, Radar, RefreshCw, Stethoscope } from 'lucide-react';
import { Callout, InlineRow, Panel, Stack } from '../../components/ui';
import { api } from '../../lib/api';
import { useDiagnostics } from '../../lib/diagnostics';
import { formatShortTime } from '../../lib/format';
import type {
  BackfillSummary,
  DiagnosticsResponse,
  NavPage,
  NavSubTab,
  ScrapeJob,
} from '../../types/api';

interface Probe {
  key: string;
  label: string;
  badge: string;
  tone: string;
  meta: string;
  actionRoute?: NavPage;
  actionTab?: NavSubTab | string;
  actionLabel?: string;
}

const ms = (n: number | undefined) => (n && n > 0 ? `${n} ms` : '');
const join = (...parts: Array<string | undefined>) =>
  parts.filter(Boolean).join(' · ');

function buildProbes(d: DiagnosticsResponse): Probe[] {
  const aiBadge = !d.ai.enabled
    ? { badge: '未启用', tone: '' }
    : d.ai.configured
      ? { badge: '就绪', tone: 'b-ok' }
      : { badge: '未配置', tone: 'b-warn' };

  const scraperBadge = !d.scraper.enabled
    ? { badge: '未启用', tone: '' }
    : d.scraper.ok
      ? { badge: '在线', tone: 'b-ok' }
      : { badge: '异常', tone: 'b-danger' };

  const translatorBadge = !d.translator.enabled
    ? { badge: '未开启', tone: '' }
    : d.translator.configured
      ? { badge: '就绪', tone: 'b-ok' }
      : { badge: '待配置', tone: 'b-warn' };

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
        actionRoute: 'maintenance',
        actionTab: 'emby',
        actionLabel: 'Emby 联动',
      }
    : {
        key: 'emby',
        label: 'Emby',
        badge: '未开启',
        tone: '',
        meta: '',
        actionRoute: 'maintenance',
        actionTab: 'emby',
        actionLabel: 'Emby 联动',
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
        actionRoute: 'scraper',
        actionTab: 'sources',
        actionLabel: '资料源设置',
      }
    : null;

  const strmProbe: Probe | null = d.strm
    ? {
        key: 'strm',
        label: '原生 STRM',
        badge: !d.strm.enabled ? '未启用' : d.strm.ok ? '就绪' : '异常',
        tone: !d.strm.enabled ? '' : d.strm.ok ? 'b-ok' : 'b-danger',
        meta: join(d.strm.output_root, d.strm.message),
        actionRoute: 'strm',
        actionTab: d.strm.enabled ? 'sync' : 'config',
        actionLabel: 'STRM 与直链',
      }
    : null;

  const storageLabel =
    d.storage.backend === 'local'
      ? '本地存储'
      : `云盘${d.storage.backend ? ` ${d.storage.backend.toUpperCase()}` : ''}`;

  return [
    {
      key: 'storage',
      label: storageLabel,
      badge: d.storage.ok ? '在线' : '异常',
      tone: d.storage.ok ? 'b-ok' : 'b-danger',
      meta: join(ms(d.storage.latency_ms), d.storage.message),
      actionRoute: 'settings',
      actionTab: 'storage',
      actionLabel: '存储设置',
    },
    {
      key: 'scraper',
      label: '内置多源刮削',
      ...scraperBadge,
      meta: join(
        `${d.scraper.providers_count} 个已启用源`,
        d.scraper.custom_plugins > 0 ? `${d.scraper.custom_plugins} 个插件` : '',
        ms(d.scraper.latency_ms),
        d.scraper.message,
      ),
      actionRoute: 'scraper',
      actionTab: 'sources',
      actionLabel: '刮削设置',
    },
    {
      key: 'translator',
      label: '翻译引擎',
      ...translatorBadge,
      meta: join(d.translator.provider, d.translator.target_lang, d.translator.message),
      actionRoute: 'scraper',
      actionTab: 'translate',
      actionLabel: '翻译设置',
    },
    {
      key: 'openapi',
      label: 'Open API',
      badge: d.openapi.enabled ? '已启用' : '未开启',
      tone: d.openapi.enabled ? 'b-ok' : '',
      meta: join(
        `有效密钥 ${d.openapi.active_keys} 个`,
        d.openapi.allow_organize_submit ? '允许触发整理' : '仅元数据查询',
        d.openapi.webhook_configured ? '已配置回调' : '',
      ),
      actionRoute: 'settings',
      actionTab: 'security&sub=openapi',
      actionLabel: '对外 API',
    },
    ...(tpdbProbe ? [tpdbProbe] : []),
    {
      key: 'ffmpeg',
      label: 'FFmpeg',
      badge: d.ffmpeg.ok ? '就绪' : '不可用',
      tone: d.ffmpeg.ok ? 'b-ok' : 'b-danger',
      meta: d.ffmpeg.message,
      actionRoute: 'scraper',
      actionTab: 'media',
      actionLabel: '封面设置',
    },
    {
      key: 'ai',
      label: 'AI 助手',
      ...aiBadge,
      meta: join(d.ai.model, d.ai.message),
      actionRoute: 'scraper',
      actionTab: 'media',
      actionLabel: 'AI 设置',
    },
    notifyProbe,
    embyProbe,
    ...(strmProbe ? [strmProbe] : []),
    {
      key: 'scheduler',
      label: '定时整理',
      badge: d.scheduler.enabled ? '已启用' : '手动模式',
      tone: d.scheduler.enabled ? 'b-ok' : '',
      meta: join(
        d.scheduler.last_run_at ? `上次 ${formatShortTime(d.scheduler.last_run_at)}` : '',
        d.scheduler.next_run_at ? `下次 ${formatShortTime(d.scheduler.next_run_at)}` : '',
      ),
      actionRoute: 'organize',
      actionTab: 'run',
      actionLabel: '定时计划',
    },
  ];
}

export interface HealthCheckTabProps {
  onNavigate?: (page: NavPage, subTab?: string) => void;
}

export function HealthCheckTab({ onNavigate }: HealthCheckTabProps) {
  const { diagnostics, loading, error, runCheck } = useDiagnostics();
  const [backfill, setBackfill] = useState<BackfillSummary | null>(null);
  const [jobs, setJobs] = useState<ScrapeJob[]>([]);

  useEffect(() => {
    let active = true;
    void api.getBackfillSummary().then((sum) => {
      if (active) setBackfill(sum);
    }).catch(() => {});
    void api.listScrapeJobs({ limit: 100 }).then((res) => {
      if (active) setJobs(Array.isArray(res.items) ? res.items : []);
    }).catch(() => {});
    return () => { active = false; };
  }, [diagnostics?.checked_at]);

  const jobCounts = {
    total: jobs.length,
    running: jobs.filter((j) => j.status === 'running' || j.status === 'pending').length,
    done: jobs.filter((j) => j.status === 'done').length,
    partial: jobs.filter((j) => j.status === 'partial_assets').length,
    failed: jobs.filter((j) => j.status === 'failed' || j.status === 'needs_review').length,
  };

  return (
    <div
      className="stack"
      style={{ maxWidth: 1320, width: '100%', marginInline: 'auto' }}
      data-testid="ops-health-page"
    >
      <div className="kk-bar">
        <span className="t-meta">
          {diagnostics ? `上次检查 ${formatShortTime(diagnostics.checked_at)}` : '暂无检查记录'}
        </span>
        <div className="kk-bar-group">
          <a
            href={api.exportDiagnosticsUrl()}
            download="kurakeep-diagnostics.json"
            className="btn"
            data-testid="export-diagnostics"
          >
            <Download size={14} aria-hidden="true" />
            导出脱敏诊断信息
          </a>
          <button
            type="button"
            className="btn"
            disabled={loading}
            onClick={() => void runCheck(true)}
            data-testid="probe-all-scrapers"
          >
            <Radar size={14} aria-hidden="true" />
            探活全部数据源
          </button>
          <button
            type="button"
            className="btn btn-primary"
            disabled={loading}
            onClick={() => void runCheck(false)}
            data-testid="run-diagnostics"
          >
            {loading ? <RefreshCw size={14} className="kk-spin" /> : <Stethoscope size={14} />}
            {loading ? '检查中…' : '检查连接'}
          </button>
        </div>
      </div>
      {error && <Callout role="alert" tone="danger">{error}</Callout>}
      {diagnostics && (
        <Panel className="crystal-lens" aria-busy={loading}>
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
      {diagnostics?.scraper_providers && diagnostics.scraper_providers.length > 0 && (
        <Panel title="内置刮削源连通性明细" className="crystal-lens">
          <div className="health-grid" data-testid="scraper-providers-health">
            {diagnostics.scraper_providers.map((sp) => (
              <div className="kv u-gap-1" key={sp.provider}>
                <InlineRow justify="between" gap="2">
                  <span className="t-item mono">{sp.provider}</span>
                  <span className={`badge ${sp.ok ? 'b-ok' : 'b-danger'}`}>
                    {sp.ok ? '正常' : '异常'}
                  </span>
                </InlineRow>
                <span className="t-meta mono u-break-word">
                  {join(ms(sp.latency_ms), sp.sample_number, sp.title || sp.message)}
                </span>
              </div>
            ))}
          </div>
        </Panel>
      )}
      {backfill && (
        <Panel
          title="媒体补齐与刮削任务统计"
          className="crystal-lens"
          actions={
            onNavigate ? (
              <button type="button" className="text-button" onClick={() => onNavigate('library')}>
                前往媒体库 →
              </button>
            ) : undefined
          }
        >
          <Stack gap="3">
            <div className="health-grid" data-testid="health-backfill-stats">
              <div className="kv u-gap-1">
                <span className="t-label">索引媒体</span>
                <span className="t-item mono">{backfill.total_items} 部（缺核心资源 {backfill.items_missing_core} 部）</span>
              </div>
              <div className="kv u-gap-1">
                <span className="t-label">刮削 / 补齐任务</span>
                <span className="t-item mono">
                  共 {jobCounts.total} · 完成 {jobCounts.done} · 进行中 {jobCounts.running} · 部分 {jobCounts.partial} · 异常 {jobCounts.failed}
                </span>
              </div>
            </div>
            {Object.keys(backfill.missing_by_kind ?? {}).length > 0 && (
              <InlineRow gap="2" wrap>
                {Object.entries(backfill.missing_by_kind).map(([kind, count]) => (
                  <span key={kind} className="badge mono">
                    缺 {kind}: {count}
                  </span>
                ))}
              </InlineRow>
            )}
          </Stack>
        </Panel>
      )}
    </div>
  );
}
