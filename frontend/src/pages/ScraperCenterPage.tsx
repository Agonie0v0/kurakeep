import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import {
  Activity,
  CheckCircle2,
  Radar,
  RefreshCw,
  RotateCcw,
  Save,
  Sparkles,
  XCircle,
} from 'lucide-react';
import { useToast } from '../components/Toast';
import {
  Badge,
  Button,
  Callout,
  ConfirmDialog,
  InlineRow,
  PageHeader,
  Panel,
  SectionTabs,
  Skeleton,
  Stack,
} from '../components/ui';
import { api } from '../lib/api';
import { changedFields } from '../lib/changedFields';
import { notifyConfigUpdated, onConfigUpdated } from '../lib/configSync';
import { useDiagnostics } from '../lib/diagnostics';
import type {
  AppConfigPatch,
  ArtworkConfig,
  NavPage,
  PublicAppConfig,
  RegisterDirtyGuard,
  ScraperProviderTestResult,
  ScraperTabId,
  SystemVersionInfo,
} from '../types/api';
import { ScraperSearchLab } from './ScraperLabPage';
import {
  DEFAULT_ARTWORK_CONFIG,
  MediaAiSection,
  MediaArtworkSection,
  MediaCoverSection,
  parseCapturePercents,
} from './settings/MediaSection';
import { DEFAULT_OPENAPI_CONFIG, OpenApiSection } from './settings/OpenApiSection';
import {
  DEFAULT_BUILTIN_PROVIDERS,
  DEFAULT_SCRAPER_CONFIG,
  DEFAULT_TPDB_CONFIG,
  DEFAULT_TRANSLATOR_CONFIG,
  EMPTY_PROVIDER_SECRET,
  ScrapeSection,
  buildScraperDraftPatch,
  buildTranslatorDraftPatch,
  type ProviderSecretInputs,
} from './settings/ScrapeSection';
import './settings/setup.css';
import '../styles/stitch-media-sandbox.css';

export interface ScraperCenterPageProps {
  activeTab: ScraperTabId;
  onTabChange: (tab: ScraperTabId) => void;
  versionInfo?: SystemVersionInfo | null;
  onNavigate: (page: NavPage, subTab?: string) => void;
  onRefreshAll: () => Promise<void>;
  registerDirtyGuard?: RegisterDirtyGuard;
}

interface ScraperSecrets {
  providerSecrets: Record<string, ProviderSecretInputs>;
  tpdbApiKey: string;
  translatorApiKey: string;
  openapiWebhookSecret: string;
  aiApiKey: string;
}

const EMPTY_SCRAPER_SECRETS: ScraperSecrets = {
  providerSecrets: {},
  tpdbApiKey: '',
  translatorApiKey: '',
  openapiWebhookSecret: '',
  aiApiKey: '',
};

type ScraperCenterPatch = Pick<
  AppConfigPatch,
  'scraper' | 'tpdb' | 'translator' | 'artwork' | 'cover' | 'ai' | 'openapi'
>;

function normalizeScraperConfig(rawCfg: PublicAppConfig): PublicAppConfig {
  return {
    ...rawCfg,
    tpdb: {
      ...DEFAULT_TPDB_CONFIG,
      ...(rawCfg.tpdb ?? {}),
    },
    scraper: {
      ...DEFAULT_SCRAPER_CONFIG,
      ...(rawCfg.scraper ?? {}),
      providers: {
        ...DEFAULT_BUILTIN_PROVIDERS,
        ...(rawCfg.scraper?.providers ?? {}),
      },
      field_priorities: rawCfg.scraper?.field_priorities ?? {},
      custom_plugins: rawCfg.scraper?.custom_plugins ?? [],
      actor_alias_map: rawCfg.scraper?.actor_alias_map ?? {},
      tag_alias_map: rawCfg.scraper?.tag_alias_map ?? {},
      tag_blacklist: rawCfg.scraper?.tag_blacklist ?? [],
    },
    translator: {
      ...DEFAULT_TRANSLATOR_CONFIG,
      ...(rawCfg.translator ?? {}),
      glossary: rawCfg.translator?.glossary ?? {},
      custom_headers: rawCfg.translator?.custom_headers ?? {},
    },
    artwork: {
      ...DEFAULT_ARTWORK_CONFIG,
      ...(rawCfg.artwork ?? {}),
      watermark_custom_rules:
        rawCfg.artwork?.watermark_custom_rules ?? DEFAULT_ARTWORK_CONFIG.watermark_custom_rules,
    },
    openapi: {
      ...DEFAULT_OPENAPI_CONFIG,
      ...(rawCfg.openapi ?? {}),
    },
  };
}

function buildCenterPatchSnapshot(
  config: PublicAppConfig,
  capturePercentsText: string,
  secrets: ScraperSecrets = EMPTY_SCRAPER_SECRETS,
): ScraperCenterPatch {
  const tpdbCfg = {
    ...DEFAULT_TPDB_CONFIG,
    ...(config.tpdb ?? {}),
  };
  const scraperCfg = {
    ...DEFAULT_SCRAPER_CONFIG,
    ...(config.scraper ?? {}),
  };
  const translatorCfg = {
    ...DEFAULT_TRANSLATOR_CONFIG,
    ...(config.translator ?? {}),
  };
  const artworkCfg = {
    ...DEFAULT_ARTWORK_CONFIG,
    ...(config.artwork ?? {}),
    watermark_custom_rules:
      config.artwork?.watermark_custom_rules ?? DEFAULT_ARTWORK_CONFIG.watermark_custom_rules,
  };
  const openapiCfg = {
    ...DEFAULT_OPENAPI_CONFIG,
    ...(config.openapi ?? {}),
  };

  const effectiveProviderSecrets: Record<string, ProviderSecretInputs> = {
    ...secrets.providerSecrets,
    ...(secrets.tpdbApiKey.trim()
      ? {
          TPDB: {
            ...(secrets.providerSecrets.TPDB ?? EMPTY_PROVIDER_SECRET),
            api_key: secrets.tpdbApiKey.trim(),
          },
        }
      : {}),
  };

  const patch: ScraperCenterPatch = {
    scraper: buildScraperDraftPatch(scraperCfg, effectiveProviderSecrets),
    translator: buildTranslatorDraftPatch(translatorCfg, secrets.translatorApiKey),
    artwork: artworkCfg,
    openapi: {
      enabled: openapiCfg.enabled,
      default_rate_limit_rpm: openapiCfg.default_rate_limit_rpm,
      allow_organize_submit: openapiCfg.allow_organize_submit,
      webhook_url: openapiCfg.webhook_url,
    },
    tpdb: {
      enabled: tpdbCfg.enabled,
      base_url: tpdbCfg.base_url.trim(),
      timeout_sec: tpdbCfg.timeout_sec,
    },
    ai: {
      enabled: config.ai.enabled,
      base_url: config.ai.base_url,
      model: config.ai.model,
      assist_jav_number: config.ai.assist_jav_number,
    },
    cover: {
      ...config.cover,
      capture_percents: parseCapturePercents(capturePercentsText),
    },
  };

  if (secrets.tpdbApiKey.trim() && patch.tpdb) {
    patch.tpdb.api_key = secrets.tpdbApiKey.trim();
  }
  if (secrets.openapiWebhookSecret.trim() && patch.openapi) {
    patch.openapi.webhook_secret = secrets.openapiWebhookSecret.trim();
  }
  if (secrets.aiApiKey.trim() && patch.ai) {
    patch.ai.api_key = secrets.aiApiKey.trim();
  }
  return patch;
}

function diffScraperCenterPatch(
  before: ScraperCenterPatch,
  after: ScraperCenterPatch,
): AppConfigPatch {
  const patch = changedFields(before, after);
  for (const section of [
    'scraper',
    'tpdb',
    'translator',
    'artwork',
    'cover',
    'ai',
    'openapi',
  ] as const) {
    const updated = patch[section];
    if (updated) {
      patch[section] = changedFields(before[section], updated);
    }
  }
  return patch;
}

function serializeCenterState(
  cfg: PublicAppConfig,
  capturePercentsText: string,
  secrets: ScraperSecrets,
): string {
  return JSON.stringify(buildCenterPatchSnapshot(cfg, capturePercentsText, secrets));
}

interface ConstellationNode {
  id: string;
  label: string;
  enabled: boolean;
  rank: number;
  baseUrl: string;
  kind: 'builtin' | 'plugin';
  x: number;
  y: number;
  orbit: 'inner' | 'outer';
}

function buildConstellationNodes(config: PublicAppConfig): ConstellationNode[] {
  const scraper = config.scraper;
  const providersMap = scraper.providers ?? {};
  const priority = Array.isArray(scraper.provider_priority) ? scraper.provider_priority : [];
  const customPlugins = Array.isArray(scraper.custom_plugins) ? scraper.custom_plugins : [];

  const seen = new Set<string>();
  const raw: Array<{
    id: string;
    label: string;
    enabled: boolean;
    baseUrl: string;
    kind: 'builtin' | 'plugin';
  }> = [];

  for (const id of priority) {
    const clean = id.trim();
    if (!clean || seen.has(clean)) continue;
    const entry = providersMap[clean];
    const plugin = customPlugins.find((p) => p.id === clean || p.name === clean);
    if (entry) {
      seen.add(clean);
      raw.push({
        id: clean,
        label: clean,
        enabled: Boolean(entry.enabled),
        baseUrl: entry.base_url || '',
        kind: 'builtin',
      });
    } else if (plugin) {
      seen.add(clean);
      raw.push({
        id: plugin.id || clean,
        label: plugin.name || plugin.id || clean,
        enabled: Boolean(plugin.enabled),
        baseUrl: plugin.url_template || '',
        kind: 'plugin',
      });
    }
  }

  for (const [id, entry] of Object.entries(providersMap)) {
    if (seen.has(id)) continue;
    seen.add(id);
    raw.push({
      id,
      label: id,
      enabled: Boolean(entry.enabled),
      baseUrl: entry.base_url || '',
      kind: 'builtin',
    });
  }

  for (const plugin of customPlugins) {
    const pid = (plugin.id || plugin.name || '').trim();
    if (!pid || seen.has(pid)) continue;
    seen.add(pid);
    raw.push({
      id: pid,
      label: plugin.name || pid,
      enabled: Boolean(plugin.enabled),
      baseUrl: plugin.url_template || '',
      kind: 'plugin',
    });
  }

  const cx = 180;
  const cy = 108;
  const innerNodes = raw.filter((n) => n.enabled);
  const outerNodes = raw.filter((n) => !n.enabled);

  const out: ConstellationNode[] = [];
  const placeRing = (
    list: typeof raw,
    rx: number,
    ry: number,
    orbit: 'inner' | 'outer',
    phaseOffset: number,
  ) => {
    const count = Math.max(1, list.length);
    list.forEach((item, idx) => {
      const angle = phaseOffset + (Math.PI * 2 * idx) / count;
      const x = Math.round(cx + Math.cos(angle) * rx);
      const y = Math.round(cy + Math.sin(angle) * ry);
      const rank = raw.findIndex((r) => r.id === item.id) + 1;
      out.push({
        ...item,
        rank,
        x,
        y,
        orbit,
      });
    });
  };

  placeRing(innerNodes, 96, 56, 'inner', -Math.PI / 2);
  placeRing(outerNodes, 146, 82, 'outer', -Math.PI / 3);

  return out.sort((a, b) => a.rank - b.rank);
}

function ScraperConstellationPanel({
  config,
  secrets,
  compact = false,
}: {
  config: PublicAppConfig;
  secrets: ScraperSecrets;
  compact?: boolean;
}) {
  const toast = useToast();
  const nodes = useMemo(() => buildConstellationNodes(config), [config]);
  const [selectedId, setSelectedId] = useState<string>('');
  const [testingId, setTestingId] = useState<string | null>(null);
  const [sweeping, setSweeping] = useState(false);
  const [resultsByProvider, setResultsByProvider] = useState<
    Record<string, ScraperProviderTestResult>
  >({});

  const effectiveSelectedId = useMemo(() => {
    if (selectedId && nodes.some((n) => n.id === selectedId)) return selectedId;
    const firstEnabled = nodes.find((n) => n.enabled);
    return firstEnabled?.id ?? nodes[0]?.id ?? '';
  }, [nodes, selectedId]);

  const selectedNode = useMemo(
    () => nodes.find((n) => n.id === effectiveSelectedId) ?? null,
    [nodes, effectiveSelectedId],
  );
  const selectedResult = effectiveSelectedId
    ? resultsByProvider[effectiveSelectedId]
    : undefined;

  const activeCount = useMemo(
    () => nodes.filter((n) => n.enabled).length,
    [nodes],
  );

  const buildScraperOverride = useCallback(() => {
    const effectiveProviderSecrets: Record<string, ProviderSecretInputs> = {
      ...secrets.providerSecrets,
      ...(secrets.tpdbApiKey.trim()
        ? {
            TPDB: {
              ...(secrets.providerSecrets.TPDB ?? EMPTY_PROVIDER_SECRET),
              api_key: secrets.tpdbApiKey.trim(),
            },
          }
        : {}),
    };
    return buildScraperDraftPatch(config.scraper, effectiveProviderSecrets);
  }, [config.scraper, secrets]);

  const handleTestNode = useCallback(
    async (node: ConstellationNode) => {
      setSelectedId(node.id);
      if (!node.enabled) {
        toast.info(`${node.label} 当前未启用`, '请在下方数据源列表中开启后再测速');
        return;
      }
      if (testingId || sweeping) return;
      setTestingId(node.id);
      try {
        const res = await api.testScraper({
          provider: node.id,
          scraper: buildScraperOverride(),
        });
        const hit =
          res.result ??
          res.results?.find(
            (r) => r.provider.toLowerCase() === node.id.toLowerCase(),
          ) ??
          res.results?.[0];
        if (hit) {
          setResultsByProvider((prev) => ({ ...prev, [node.id]: hit }));
          if (hit.ok) {
            toast.success(
              `${node.label} 星轨探测命中 (${hit.latency_ms}ms)`,
              hit.title || hit.message || undefined,
            );
          } else {
            toast.warning(`${node.label} 探测异常`, hit.message || res.message);
          }
        } else if (res.ok) {
          toast.success(`${node.label} 探测通过`, res.message);
        } else {
          toast.warning(`${node.label} 探测未通过`, res.message);
        }
      } catch (err) {
        const msg = err instanceof Error ? err.message : '测速失败';
        setResultsByProvider((prev) => ({
          ...prev,
          [node.id]: {
            provider: node.id,
            ok: false,
            message: msg,
            latency_ms: 0,
            candidates: 0,
          },
        }));
        toast.error(`${node.label} 星轨测速失败`, msg);
      } finally {
        setTestingId(null);
      }
    },
    [buildScraperOverride, sweeping, testingId, toast],
  );

  const handleSweepAll = useCallback(async () => {
    if (sweeping || testingId) return;
    if (activeCount === 0) {
      toast.warning('暂无已启用的刮削数据源');
      return;
    }
    setSweeping(true);
    try {
      const res = await api.testScraper({
        scraper: buildScraperOverride(),
      });
      const nextMap: Record<string, ScraperProviderTestResult> = {};
      for (const r of res.results ?? []) {
        const matched = nodes.find(
          (n) => n.id.toLowerCase() === r.provider.toLowerCase(),
        );
        nextMap[matched?.id ?? r.provider] = r;
      }
      if (Object.keys(nextMap).length > 0) {
        setResultsByProvider((prev) => ({ ...prev, ...nextMap }));
      }
      const passed = res.passed ?? (res.results ?? []).filter((r) => r.ok).length;
      const tested = res.tested ?? (res.results ?? []).length;
      if (res.ok || passed > 0) {
        toast.success(`全源星轨巡检完成：${passed}/${tested} 通过`, res.message || undefined);
      } else {
        toast.warning('全源星轨巡检未通过', res.message);
      }
    } catch (err) {
      toast.error('全源星轨巡检失败', err instanceof Error ? err.message : undefined);
    } finally {
      setSweeping(false);
    }
  }, [activeCount, buildScraperOverride, nodes, sweeping, testingId, toast]);

  return (
    <section
      className={`crystal-lens prism-constellation-card${compact ? ' is-compact' : ''}`}
      aria-label="多源融合星轨态势"
      data-testid="scraper-constellation-panel"
    >
      <div className="prism-constellation-head">
        <div className="prism-constellation-title">
          <Sparkles size={16} className="u-accent" aria-hidden="true" />
          <strong>PRISM 多源融合星轨</strong>
          <Badge variant={config.scraper.enabled ? 'ok' : 'warn'}>
            {config.scraper.enabled
              ? `${activeCount} / ${nodes.length} 源在线`
              : '刮削引擎已停用'}
          </Badge>
        </div>
        <InlineRow gap="2" wrap>
          <Button
            size="sm"
            variant="primary"
            loading={sweeping}
            disabled={sweeping || testingId !== null || activeCount === 0}
            onClick={() => void handleSweepAll()}
            data-testid="constellation-sweep-btn"
          >
            <Radar size={13} aria-hidden="true" />
            全源星轨测速
          </Button>
        </InlineRow>
      </div>

      <div className="prism-constellation-grid">
        {/* 左侧：实时轨道星座 SVG */}
        <div className={`prism-orbit-box${sweeping ? ' is-sweeping' : ''}`}>
          <svg
            viewBox="0 0 360 216"
            className="prism-orbit-svg"
            role="img"
            aria-label={`刮削数据源轨道图，已启用 ${activeCount} 个源`}
          >
            <defs>
              <radialGradient id="prism-core-grad">
                <stop offset="0%" stopColor="var(--dyn-c)" />
                <stop offset="100%" stopColor="var(--dyn-b)" />
              </radialGradient>
              <linearGradient id="prism-beam-grad" x1="0" y1="0" x2="1" y2="1">
                <stop offset="0%" stopColor="var(--dyn-a)" />
                <stop offset="52%" stopColor="var(--dyn-c)" />
                <stop offset="100%" stopColor="var(--dyn-b)" />
              </linearGradient>
            </defs>

            {/* 双层星轨椭圆 */}
            <ellipse
              cx="180"
              cy="108"
              rx="146"
              ry="82"
              fill="none"
              stroke="var(--prism-hairline-hi)"
              strokeDasharray="4 6"
            />
            <ellipse
              cx="180"
              cy="108"
              rx="96"
              ry="56"
              fill="none"
              stroke="var(--prism-hairline)"
            />

            {/* 旋转微尘粒子 */}
            <g className="prism-orbit-ring-anim">
              <circle cx="180" cy="52" r="2.8" fill="var(--dyn-a)" />
              <circle cx="276" cy="108" r="2.8" fill="var(--dyn-c)" />
              <circle cx="84" cy="108" r="2.4" fill="var(--dyn-b)" />
            </g>

            {/* 节点连线与能量光束 */}
            {nodes.map((node, idx) => {
              const isSelected = node.id === effectiveSelectedId;
              const isBusy = sweeping || testingId === node.id;
              const res = resultsByProvider[node.id];
              const strokeColor = !node.enabled
                ? 'var(--prism-hairline)'
                : res && !res.ok
                  ? 'var(--danger)'
                  : isSelected || isBusy
                    ? 'url(#prism-beam-grad)'
                    : 'var(--prism-hairline-hi)';
              return (
                <g key={`beam-${node.id}`}>
                  <line
                    x1="180"
                    y1="108"
                    x2={node.x}
                    y2={node.y}
                    stroke={strokeColor}
                    strokeWidth={isSelected || isBusy ? 2.1 : 1.1}
                    strokeDasharray={node.enabled ? undefined : '3 4'}
                    opacity={node.enabled ? 0.92 : 0.45}
                  />
                  {node.enabled ? (
                    <circle
                      r={isSelected || isBusy ? 2.6 : 2.0}
                      fill={
                        res && !res.ok
                          ? 'var(--danger)'
                          : isSelected
                            ? 'var(--dyn-c)'
                            : 'var(--dyn-b)'
                      }
                      opacity="0.9"
                    >
                      <animateMotion
                        dur={`${(isBusy ? 0.95 : 1.9 + (idx % 5) * 0.28).toFixed(2)}s`}
                        repeatCount="indefinite"
                        path={`M ${node.x} ${node.y} L 180 108`}
                      />
                    </circle>
                  ) : null}
                </g>
              );
            })}

            {/* 中央 PRISM 融合核心 */}
            <circle cx="180" cy="108" r="22" fill="url(#prism-core-grad)" opacity="0.18" />
            <circle cx="180" cy="108" r="11" fill="url(#prism-core-grad)" />
            <text
              x="180"
              y="134"
              textAnchor="middle"
              fill="var(--muted)"
              fontSize="8.5"
              fontWeight="700"
              fontFamily="var(--mono)"
            >
              FUSION CORE
            </text>

            {/* 可点击的真实数据源节点 */}
            {nodes.map((node) => {
              const isSelected = node.id === effectiveSelectedId;
              const isBusy = testingId === node.id;
              const res = resultsByProvider[node.id];
              const fillColor = !node.enabled
                ? 'var(--muted)'
                : res
                  ? res.ok
                    ? 'var(--ok)'
                    : 'var(--danger)'
                  : isSelected
                    ? 'var(--dyn-c)'
                    : 'var(--dyn-b)';
              return (
                <g
                  key={`node-${node.id}`}
                  className={`prism-sat-node${node.enabled ? ' is-on' : ' is-off'}${
                    isSelected ? ' is-selected' : ''
                  }`}
                  role="button"
                  tabIndex={0}
                  aria-label={`测试并聚焦数据源 ${node.label}（${node.enabled ? '已启用' : '已停用'}）`}
                  data-testid={`constellation-node-${node.id}`}
                  onClick={() => void handleTestNode(node)}
                  onKeyDown={(e) => {
                    if (e.key === 'Enter' || e.key === ' ') {
                      e.preventDefault();
                      void handleTestNode(node);
                    }
                  }}
                >
                  {node.enabled ? (
                    <circle
                      className="prism-sat-halo"
                      cx={node.x}
                      cy={node.y}
                      r={isSelected || isBusy ? 9 : 6}
                      fill="none"
                      stroke={fillColor}
                      strokeWidth="1.5"
                    />
                  ) : null}
                  <circle
                    cx={node.x}
                    cy={node.y}
                    r={isSelected ? 6.2 : node.enabled ? 4.8 : 3.6}
                    fill={fillColor}
                    opacity={node.enabled ? 1 : 0.5}
                  />
                  <text
                    x={node.x}
                    y={node.y - 10}
                    textAnchor="middle"
                    fill={node.enabled ? 'var(--ink)' : 'var(--muted)'}
                    fontSize={isSelected ? '9.5' : '8.5'}
                    fontWeight={isSelected ? '750' : '650'}
                    fontFamily="var(--mono)"
                  >
                    {node.label.length > 10 ? `${node.label.slice(0, 9)}…` : node.label}
                  </text>
                </g>
              );
            })}
          </svg>
        </div>

        {/* 右侧：选中星轨节点遥测卡片 + 节点快捷胶囊 */}
        <div className="prism-constellation-telemetry">
          {selectedNode ? (
            <div className="prism-telemetry-box">
              <div className="u-flex u-between u-items-center u-gap-2 u-wrap">
                <InlineRow gap="2" wrap>
                  <span className="badge b-accent mono">#{selectedNode.rank}</span>
                  <strong className="t-item mono">{selectedNode.label}</strong>
                  <Badge variant={selectedNode.enabled ? 'ok' : 'neutral'}>
                    {selectedNode.enabled ? '已启用' : '已停用'}
                  </Badge>
                  {selectedNode.kind === 'plugin' ? <Badge variant="brand">自定义插件</Badge> : null}
                </InlineRow>
                <Button
                  size="sm"
                  variant="secondary"
                  loading={testingId === selectedNode.id}
                  disabled={!selectedNode.enabled || sweeping || testingId !== null}
                  onClick={() => void handleTestNode(selectedNode)}
                  data-testid="constellation-test-selected-btn"
                >
                  <Activity size={13} aria-hidden="true" />
                  单源测速
                </Button>
              </div>

              {selectedNode.baseUrl ? (
                <div className="t-meta mono trunc" title={selectedNode.baseUrl}>
                  {selectedNode.baseUrl}
                </div>
              ) : (
                <div className="t-meta">使用内置默认端点 / 本地规则</div>
              )}

              {selectedResult ? (
                <div className="prism-telemetry-result">
                  <InlineRow gap="2" wrap>
                    {selectedResult.ok ? (
                      <Badge variant="ok">
                        <CheckCircle2 size={11} aria-hidden="true" />
                        连通正常
                      </Badge>
                    ) : (
                      <Badge variant="danger">
                        <XCircle size={11} aria-hidden="true" />
                        探测失败
                      </Badge>
                    )}
                    {selectedResult.latency_ms > 0 ? (
                      <span className="badge mono tnum">{selectedResult.latency_ms}ms</span>
                    ) : null}
                    {selectedResult.candidates > 0 ? (
                      <span className="badge mono tnum">候选 {selectedResult.candidates}</span>
                    ) : null}
                  </InlineRow>
                  <div className="t-meta u-break-word">
                    {selectedResult.title || selectedResult.message || '探测已完成'}
                  </div>
                </div>
              ) : (
                <div className="t-meta">
                  点击轨道星点或右侧「单源测速」即可实时探测节点连通性与响应耗时。
                </div>
              )}
            </div>
          ) : null}

          <div className="prism-constellation-pills" role="list" aria-label="数据源节点列表">
            {nodes.map((node) => {
              const res = resultsByProvider[node.id];
              const isSel = node.id === effectiveSelectedId;
              return (
                <button
                  key={node.id}
                  type="button"
                  className={`prism-sat-pill${isSel ? ' is-selected' : ''}${
                    node.enabled ? '' : ' is-off'
                  }`}
                  onClick={() => void handleTestNode(node)}
                >
                  <span
                    className={`prism-sat-dot${
                      !node.enabled
                        ? ' is-off'
                        : res
                          ? res.ok
                            ? ' is-ok'
                            : ' is-err'
                          : ' is-live'
                    }`}
                    aria-hidden="true"
                  />
                  <span className="mono">{node.label}</span>
                  {res && res.latency_ms > 0 ? (
                    <span className="t-meta mono tnum">{res.latency_ms}ms</span>
                  ) : null}
                </button>
              );
            })}
          </div>
        </div>
      </div>
    </section>
  );
}

function WatermarkLivePreview({ artwork }: { artwork: ArtworkConfig }) {
  const enabledBadges = Array.isArray(artwork.watermark_badges)
    ? artwork.watermark_badges
    : [];
  const customRules = (artwork.watermark_custom_rules ?? []).filter(
    (r) => r.enabled && r.label.trim() !== '',
  );
  const pos = artwork.watermark_position || 'top_left';
  const style = artwork.watermark_style || 'pill';

  const posClass =
    pos === 'top_right'
      ? 'is-tr'
      : pos === 'bottom_left'
        ? 'is-bl'
        : pos === 'bottom_right'
          ? 'is-br'
          : 'is-tl';

  return (
    <div className="crystal-lens prism-wm-preview-card" data-testid="scraper-watermark-preview">
      <div className="u-flex u-between u-items-center u-gap-2 u-mb-3">
        <div className="u-flex u-items-center u-gap-2">
          <Sparkles size={15} className="u-accent" aria-hidden="true" />
          <strong className="t-item">实时角标水印预览</strong>
        </div>
        <Badge variant={artwork.watermark_enabled ? 'ok' : 'neutral'}>
          {artwork.watermark_enabled ? `${pos} · ${style}` : '水印已关闭'}
        </Badge>
      </div>

      <div className="prism-wm-stage">
        <div className="prism-wm-poster">
          <div className="prism-wm-poster-bg" aria-hidden="true" />
          <div className="prism-wm-poster-caption">
            <span className="mono">SONE-204</span>
            <small>PRISM 4K HDR</small>
          </div>
          {artwork.watermark_enabled ? (
            <div className={`prism-wm-overlay ${posClass} is-style-${style}`}>
              {enabledBadges.map((b) => (
                <span key={b} className={`prism-wm-chip is-badge-${b.toLowerCase()} mono`}>
                  {b}
                </span>
              ))}
              {customRules.map((rule, idx) => (
                <span
                  key={`${rule.label}-${idx}`}
                  className="prism-wm-chip mono"
                  style={rule.color ? { background: rule.color, color: '#fff' } : undefined}
                >
                  {rule.label.trim().toUpperCase()}
                </span>
              ))}
              {enabledBadges.length === 0 && customRules.length === 0 ? (
                <span className="prism-wm-chip mono">未勾选角标</span>
              ) : null}
            </div>
          ) : null}
        </div>
      </div>
    </div>
  );
}

export function ScraperCenterPage({
  activeTab,
  onTabChange,
  versionInfo,
  onNavigate,
  onRefreshAll,
  registerDirtyGuard,
}: ScraperCenterPageProps) {
  const toast = useToast();
  const { refreshCached: refreshDiagnosticsCache } = useDiagnostics();

  const [config, setConfig] = useState<PublicAppConfig | null>(null);
  const [baselineConfig, setBaselineConfig] = useState<PublicAppConfig | null>(null);
  const [capturePercentsText, setCapturePercentsText] = useState('15, 30, 50');
  const [baselinePercents, setBaselinePercents] = useState('15, 30, 50');
  const [secrets, setSecrets] = useState<ScraperSecrets>(EMPTY_SCRAPER_SECRETS);
  const [loadingConfig, setLoadingConfig] = useState(true);
  const [saving, setSaving] = useState(false);
  const [confirmRefreshOpen, setConfirmRefreshOpen] = useState(false);
  const [snapshotRevision, setSnapshotRevision] = useState(0);

  const applyConfigSnapshot = useCallback((rawCfg: PublicAppConfig) => {
    const normalized = normalizeScraperConfig(rawCfg);
    const percents = normalized.cover?.capture_percents?.length
      ? normalized.cover.capture_percents.join(', ')
      : '15, 30, 50';
    setConfig(normalized);
    setBaselineConfig(normalized);
    setCapturePercentsText(percents);
    setBaselinePercents(percents);
    setSecrets(EMPTY_SCRAPER_SECRETS);
    setSnapshotRevision((rev) => rev + 1);
  }, []);

  const loadConfig = useCallback(async () => {
    setLoadingConfig(true);
    try {
      applyConfigSnapshot(await api.getConfig());
    } catch (err) {
      toast.error(
        '读取刮削配置失败',
        err instanceof Error ? err.message : undefined,
      );
    } finally {
      setLoadingConfig(false);
    }
  }, [applyConfigSnapshot, toast]);

  useEffect(() => {
    void loadConfig();
  }, [loadConfig]);

  const handleDiscard = () => {
    if (!baselineConfig) return;
    applyConfigSnapshot(baselineConfig);
  };

  const handleSave = async () => {
    if (!config || !baselineConfig || saving) return;
    const patch = diffScraperCenterPatch(
      buildCenterPatchSnapshot(baselineConfig, baselinePercents),
      buildCenterPatchSnapshot(config, capturePercentsText, secrets),
    );
    if (Object.keys(patch).length === 0) {
      handleDiscard();
      return;
    }
    setSaving(true);
    try {
      applyConfigSnapshot(await api.updateConfig(patch));
      notifyConfigUpdated('scraper-center');
      await Promise.allSettled([onRefreshAll(), refreshDiagnosticsCache()]);
      toast.success('刮削中心配置已保存');
    } catch (err) {
      toast.error(
        '保存刮削配置失败',
        err instanceof Error ? err.message : undefined,
      );
    } finally {
      setSaving(false);
    }
  };

  const isDirty = Boolean(
    config &&
      baselineConfig &&
      serializeCenterState(config, capturePercentsText, secrets) !==
        serializeCenterState(baselineConfig, baselinePercents, EMPTY_SCRAPER_SECRETS),
  );
  const isDirtyRef = useRef(isDirty);
  isDirtyRef.current = isDirty;
  const savingRef = useRef(saving);
  savingRef.current = saving;

  useEffect(() => {
    if (!registerDirtyGuard) return;
    return registerDirtyGuard('scraper', () => isDirtyRef.current);
  }, [registerDirtyGuard]);

  useEffect(() => {
    return onConfigUpdated((source) => {
      if (source === 'scraper-center' || isDirtyRef.current || savingRef.current) return;
      void loadConfig();
    });
  }, [loadConfig]);

  const showDirtyBar = isDirty && activeTab !== 'search';

  const enabledProvidersCount = config
    ? Object.values(config.scraper?.providers ?? {}).filter((p) => p.enabled).length
    : 0;
  const translatorEnabled = Boolean(config?.translator?.enabled);
  const openApiEnabled = Boolean(config?.openapi?.enabled);

  const renderPlaceholder = () => {
    if (loadingConfig) {
      return (
        <div className="settings-grid-2">
          <Panel>
            <Skeleton size="title" width="sm" />
            <Skeleton size="panel" />
          </Panel>
          <Panel>
            <Skeleton size="title" width="sm" />
            <Skeleton size="tall" />
          </Panel>
        </div>
      );
    }
    return (
      <Panel>
        <div className="opt-row">
          <span className="t-meta">刮削配置尚未加载</span>
          <Button size="sm" onClick={() => void loadConfig()}>
            重新加载
          </Button>
        </div>
      </Panel>
    );
  };

  return (
    <div
      className={`stack scraper-center-page prism-view-glide${showDirtyBar ? ' is-dirty' : ''}`}
      data-testid="scraper-center-page"
    >
      <PageHeader
        title="刮削中心"
        actions={
          <InlineRow gap="2" wrap>
            {config && !config.scraper.enabled ? (
              <Badge variant="warn">多源刮削已停用</Badge>
            ) : null}
            <Button
              size="sm"
              variant="ghost"
              loading={loadingConfig}
              onClick={() => {
                if (isDirty) setConfirmRefreshOpen(true);
                else void loadConfig();
              }}
            >
              <RefreshCw size={14} aria-hidden="true" />
              刷新
            </Button>
          </InlineRow>
        }
      />

      <SectionTabs<ScraperTabId>
        id="scraper"
        label="刮削中心分区"
        active={activeTab}
        onChange={onTabChange}
        tabs={[
          { id: 'sources', label: '数据源与优先级', badge: enabledProvidersCount },
          { id: 'search', label: '番号直搜' },
          { id: 'translate', label: '翻译与映射', dot: translatorEnabled, dotTone: 'ok' },
          { id: 'media', label: '输出与水印' },
          { id: 'openapi', label: '对外 API', dot: openApiEnabled, dotTone: 'ok' },
        ]}
      />

      {activeTab === 'search' ? (
        <Stack gap="3">
          {isDirty ? (
            <Callout
              tone="warn"
              title="刮削中心存在未保存配置"
              actions={
                <InlineRow gap="2">
                  <Button
                    size="xs"
                    variant="secondary"
                    disabled={saving}
                    onClick={handleDiscard}
                  >
                    撤销更改
                  </Button>
                  <Button
                    size="xs"
                    variant="primary"
                    loading={saving}
                    onClick={() => void handleSave()}
                  >
                    保存配置
                  </Button>
                </InlineRow>
              }
            >
              测试将使用已保存配置（可直接点击保存使当前修改生效）。
            </Callout>
          ) : null}
          {config ? (
            <ScraperConstellationPanel config={config} secrets={secrets} compact />
          ) : null}
          <ScraperSearchLab embedded onNavigate={onNavigate} />
        </Stack>
      ) : null}

      {activeTab === 'sources' ? (
        config ? (
          <Stack gap="4">
            <ScraperConstellationPanel config={config} secrets={secrets} />
            <Panel className="crystal-lens">
              <ScrapeSection
                mode="sources"
                config={config}
                resetKey={snapshotRevision}
                providerSecrets={secrets.providerSecrets}
                tpdbApiKeyInput={secrets.tpdbApiKey}
                translatorApiKeyInput={secrets.translatorApiKey}
                onChange={setConfig}
                onProviderSecretChange={(providerId, field, val) =>
                  setSecrets((s) => ({
                    ...s,
                    providerSecrets: {
                      ...s.providerSecrets,
                      [providerId]: {
                        ...(s.providerSecrets[providerId] ?? EMPTY_PROVIDER_SECRET),
                        [field]: val,
                      },
                    },
                  }))
                }
                onTpdbApiKeyChange={(tpdbApiKey) =>
                  setSecrets((s) => ({ ...s, tpdbApiKey }))
                }
                onTranslatorApiKeyChange={(translatorApiKey) =>
                  setSecrets((s) => ({ ...s, translatorApiKey }))
                }
              />
            </Panel>
          </Stack>
        ) : (
          renderPlaceholder()
        )
      ) : null}

      {activeTab === 'translate' ? (
        config ? (
          <Panel className="crystal-lens">
            <ScrapeSection
              mode="translate"
              config={config}
              resetKey={snapshotRevision}
              providerSecrets={secrets.providerSecrets}
              tpdbApiKeyInput={secrets.tpdbApiKey}
              translatorApiKeyInput={secrets.translatorApiKey}
              onChange={setConfig}
              onProviderSecretChange={(providerId, field, val) =>
                setSecrets((s) => ({
                  ...s,
                  providerSecrets: {
                    ...s.providerSecrets,
                    [providerId]: {
                      ...(s.providerSecrets[providerId] ?? EMPTY_PROVIDER_SECRET),
                      [field]: val,
                    },
                  },
                }))
              }
              onTpdbApiKeyChange={(tpdbApiKey) =>
                setSecrets((s) => ({ ...s, tpdbApiKey }))
              }
              onTranslatorApiKeyChange={(translatorApiKey) =>
                setSecrets((s) => ({ ...s, translatorApiKey }))
              }
            />
          </Panel>
        ) : (
          renderPlaceholder()
        )
      ) : null}

      {activeTab === 'media' ? (
        config ? (
          <Stack gap="4">
            {versionInfo && !versionInfo.ffmpeg_available ? (
              <Badge variant="warn">未检测到 FFmpeg，无法从视频提取封面</Badge>
            ) : null}
            <div className="settings-grid-2">
              <Panel className="crystal-lens">
                <MediaArtworkSection
                  config={config}
                  onChange={setConfig}
                  onNavigate={onNavigate}
                />
              </Panel>
              <div className="settings-col">
                <WatermarkLivePreview artwork={config.artwork} />
                <Panel className="crystal-lens">
                  <MediaCoverSection
                    config={config}
                    capturePercentsText={capturePercentsText}
                    ffmpegAvailable={Boolean(versionInfo?.ffmpeg_available)}
                    onChange={setConfig}
                    onCapturePercentsChange={setCapturePercentsText}
                  />
                </Panel>
                <Panel className="crystal-lens">
                  <MediaAiSection
                    config={config}
                    aiApiKeyInput={secrets.aiApiKey}
                    onChange={setConfig}
                    onAiApiKeyChange={(aiApiKey) =>
                      setSecrets((s) => ({ ...s, aiApiKey }))
                    }
                  />
                </Panel>
              </div>
            </div>
          </Stack>
        ) : (
          renderPlaceholder()
        )
      ) : null}

      {activeTab === 'openapi' ? (
        config ? (
          <Panel className="crystal-lens">
            <OpenApiSection
              config={config}
              webhookSecretInput={secrets.openapiWebhookSecret}
              onChange={setConfig}
              onWebhookSecretChange={(openapiWebhookSecret) =>
                setSecrets((s) => ({ ...s, openapiWebhookSecret }))
              }
            />
          </Panel>
        ) : (
          renderPlaceholder()
        )
      ) : null}

      {showDirtyBar ? (
        <div className="kk-dirty-bar" role="region" aria-label="刮削中心未保存更改">
          <span className="kk-dirty-bar-text">刮削中心有未保存更改</span>
          <div className="kk-dirty-bar-actions">
            <Button
              size="sm"
              variant="secondary"
              disabled={saving}
              onClick={handleDiscard}
            >
              <RotateCcw size={14} aria-hidden="true" />
              撤销更改
            </Button>
            <Button
              size="sm"
              variant="primary"
              loading={saving}
              data-testid="scraper-center-save"
              onClick={() => void handleSave()}
            >
              <Save size={14} aria-hidden="true" />
              保存配置
            </Button>
          </div>
        </div>
      ) : null}

      <ConfirmDialog
        open={confirmRefreshOpen}
        title="放弃未保存的更改并刷新？"
        tone="warning"
        confirmLabel="放弃并刷新"
        description="刷新配置将从服务端重新读取并覆盖当前未保存的草稿。"
        onCancel={() => setConfirmRefreshOpen(false)}
        onConfirm={() => {
          setConfirmRefreshOpen(false);
          void loadConfig();
        }}
      />
    </div>
  );
}

export default ScraperCenterPage;
