import { useCallback, useEffect, useRef, useState } from 'react';
import {
  CheckCircle2,
  RefreshCw,
  RotateCcw,
  Save,
  Settings as SettingsIcon,
  Tv,
} from 'lucide-react';
import { useToast } from '../../components/Toast';
import {
  Badge,
  Button,
  Callout,
  Cluster,
  EmptyState,
  FloatingSaveBar,
  KpiStrip,
  Panel,
  Segmented,
  Skeleton,
  TableWrap,
} from '../../components/ui';
import { api } from '../../lib/api';
import { changedFields } from '../../lib/changedFields';
import { notifyConfigUpdated, onConfigUpdated } from '../../lib/configSync';
import { useDiagnostics } from '../../lib/diagnostics';
import { formatShortTime } from '../../lib/format';
import type {
  AppConfigPatch,
  EmbyStatusResponse,
  NavPage,
  PublicAppConfig,
  RegisterDirtyGuard,
} from '../../types/api';
import {
  DEFAULT_EMBY_CONFIG,
  EmbyMappingsSection,
  EmbyServerSection,
  EmbyWebhookSection,
} from '../settings/EmbySection';
import { DEFAULT_OPENAPI_CONFIG } from '../settings/OpenApiSection';
import { Divider } from '../settings/fields';
import '../settings/setup.css';
import { getErrorMessage } from './shared';

export interface EmbyTabProps {
  onNavigate?: (page: NavPage, subTab?: string) => void;
  onCountChange?: (count: number) => void;
  onRefreshAll?: () => Promise<void>;
  registerDirtyGuard?: RegisterDirtyGuard;
}

type EmbySubMode = 'sync' | 'config';

function normalizeEmbyAppConfig(rawCfg: PublicAppConfig): PublicAppConfig {
  return {
    ...rawCfg,
    emby: {
      ...DEFAULT_EMBY_CONFIG,
      ...(rawCfg.emby ?? {}),
      path_mappings: Array.isArray(rawCfg.emby?.path_mappings)
        ? rawCfg.emby.path_mappings.map((m) => ({ ...m }))
        : [],
    },
    openapi: {
      ...DEFAULT_OPENAPI_CONFIG,
      ...(rawCfg.openapi ?? {}),
    },
  };
}

function buildEmbyConfigPatch(
  config: PublicAppConfig,
  embyApiKeyInput = '',
  openapiWebhookSecretInput = '',
): Pick<AppConfigPatch, 'emby' | 'openapi'> {
  const embyCfg = {
    ...DEFAULT_EMBY_CONFIG,
    ...(config.emby ?? {}),
    path_mappings: Array.isArray(config.emby?.path_mappings)
      ? config.emby.path_mappings
          .map((m) => ({
            cloud_prefix: m.cloud_prefix.trim(),
            emby_prefix: m.emby_prefix.trim(),
          }))
          .filter((m) => m.cloud_prefix || m.emby_prefix)
      : [],
  };

  const patch: Pick<AppConfigPatch, 'emby' | 'openapi'> = {
    emby: {
      enabled: embyCfg.enabled,
      base_url: embyCfg.base_url.trim(),
      path_mappings: embyCfg.path_mappings,
      refresh_delay_sec: embyCfg.refresh_delay_sec,
      verify_delay_min: embyCfg.verify_delay_min,
      webhook_delete_enabled: Boolean(embyCfg.webhook_delete_enabled ?? false),
      webhook_delete_max_ops:
        typeof embyCfg.webhook_delete_max_ops === 'number' &&
        Number.isFinite(embyCfg.webhook_delete_max_ops) &&
        embyCfg.webhook_delete_max_ops >= 1
          ? Math.min(100, Math.round(embyCfg.webhook_delete_max_ops))
          : 10,
    },
  };

  if (embyApiKeyInput.trim() && patch.emby) {
    patch.emby.api_key = embyApiKeyInput.trim();
  }
  if (openapiWebhookSecretInput.trim()) {
    patch.openapi = {
      webhook_secret: openapiWebhookSecretInput.trim(),
    };
  }
  return patch;
}

function serializeEmbyConfig(
  cfg: PublicAppConfig,
  embyApiKeyInput: string,
  openapiWebhookSecretInput: string,
): string {
  return JSON.stringify({
    patch: buildEmbyConfigPatch(cfg, embyApiKeyInput, openapiWebhookSecretInput),
    embyApiKeyInput,
    openapiWebhookSecretInput,
  });
}

export function EmbyTab({
  onCountChange,
  onRefreshAll,
  registerDirtyGuard,
}: EmbyTabProps) {
  const toast = useToast();
  const { refreshCached: refreshDiagnosticsCache } = useDiagnostics();
  const onCountChangeRef = useRef(onCountChange);
  onCountChangeRef.current = onCountChange;

  const [mode, setMode] = useState<EmbySubMode>('sync');
  const [statusData, setStatusData] = useState<EmbyStatusResponse | null>(null);
  const [loading, setLoading] = useState(true);
  const [verifying, setVerifying] = useState<'verify' | 'refresh' | number | null>(null);

  // Emby 原地配置状态
  const [config, setConfig] = useState<PublicAppConfig | null>(null);
  const [baselineConfig, setBaselineConfig] = useState<PublicAppConfig | null>(null);
  const [embyApiKeyInput, setEmbyApiKeyInput] = useState('');
  const [openapiWebhookSecretInput, setOpenapiWebhookSecretInput] = useState('');
  const [loadingConfig, setLoadingConfig] = useState(true);
  const [savingConfig, setSavingConfig] = useState(false);

  const applyConfigSnapshot = useCallback((rawCfg: PublicAppConfig) => {
    const normalized = normalizeEmbyAppConfig(rawCfg);
    setConfig(normalized);
    setBaselineConfig(normalized);
    setEmbyApiKeyInput('');
    setOpenapiWebhookSecretInput('');
  }, []);

  const loadConfig = useCallback(async () => {
    setLoadingConfig(true);
    try {
      applyConfigSnapshot(await api.getConfig());
    } catch (err) {
      toast.error('读取 Emby 配置失败', getErrorMessage(err));
    } finally {
      setLoadingConfig(false);
    }
  }, [applyConfigSnapshot, toast]);

  const loadStatus = useCallback(async () => {
    setLoading(true);
    try {
      const res = await api.getEmbyStatus();
      const items = Array.isArray(res.items) ? res.items : [];
      setStatusData({ ...res, items });
      onCountChangeRef.current?.((res.pending ?? 0) + (res.missing ?? 0));
    } catch (err) {
      toast.error('读取 Emby 同步状态失败', getErrorMessage(err));
    } finally {
      setLoading(false);
    }
  }, [toast]);

  useEffect(() => {
    void loadStatus();
    void loadConfig();
  }, [loadStatus, loadConfig]);

  const isDirty = Boolean(
    config &&
      baselineConfig &&
      serializeEmbyConfig(config, embyApiKeyInput, openapiWebhookSecretInput) !==
        serializeEmbyConfig(baselineConfig, '', ''),
  );
  const isDirtyRef = useRef(isDirty);
  isDirtyRef.current = isDirty;
  const savingRef = useRef(savingConfig);
  savingRef.current = savingConfig;

  useEffect(() => {
    if (!registerDirtyGuard) return;
    return registerDirtyGuard('maintenance:emby', () => isDirtyRef.current);
  }, [registerDirtyGuard]);

  useEffect(() => {
    return onConfigUpdated((source) => {
      if (source === 'emby-tab' || isDirtyRef.current || savingRef.current) return;
      void loadConfig();
      void loadStatus();
    });
  }, [loadConfig, loadStatus]);

  const handleDiscardConfig = () => {
    if (!baselineConfig) return;
    applyConfigSnapshot(baselineConfig);
  };

  const handleSaveConfig = async () => {
    if (!config || !baselineConfig || savingConfig) return;
    const before = buildEmbyConfigPatch(baselineConfig, '', '');
    const after = buildEmbyConfigPatch(
      config,
      embyApiKeyInput,
      openapiWebhookSecretInput,
    );
    const patch: AppConfigPatch = {};
    const embyDiff = changedFields(before.emby ?? {}, after.emby ?? {});
    if (embyDiff && Object.keys(embyDiff).length > 0) {
      patch.emby = embyDiff;
    }
    if (after.openapi && Object.keys(after.openapi).length > 0) {
      patch.openapi = after.openapi;
    }
    if (Object.keys(patch).length === 0) {
      handleDiscardConfig();
      return;
    }

    setSavingConfig(true);
    try {
      applyConfigSnapshot(await api.updateConfig(patch));
      notifyConfigUpdated('emby-tab');
      await Promise.allSettled([
        loadStatus(),
        refreshDiagnosticsCache(),
        ...(onRefreshAll ? [onRefreshAll()] : []),
      ]);
      toast.success('Emby 连接与映射配置已保存');
    } catch (err) {
      toast.error('保存 Emby 配置失败', getErrorMessage(err));
    } finally {
      setSavingConfig(false);
    }
  };

  const handleVerify = async (opts: { historyIds?: number[]; refresh: boolean }) => {
    const key = opts.historyIds?.[0] ?? (opts.refresh ? 'refresh' : 'verify');
    setVerifying(key);
    try {
      const res = await api.verifyEmby({
        history_ids: opts.historyIds,
        refresh: opts.refresh,
      });
      toast.success(
        opts.refresh ? '已刷新 Emby 目录' : '已检查 Emby 同步状态',
        `检查 ${res.checked} 条：已同步 ${res.synced} · 未匹配 ${res.missing}`,
      );
      await loadStatus();
    } catch (err) {
      toast.error('检查 Emby 失败', getErrorMessage(err));
    } finally {
      setVerifying(null);
    }
  };

  const showDirtyBar = isDirty && mode === 'config';

  return (
    <div
      className={`stack${showDirtyBar ? ' is-dirty' : ''}`}
      data-testid="gov-emby-page"
    >
      <div className="u-flex u-items-center u-between u-gap-2 u-wrap">
        <Segmented<EmbySubMode>
          ariaLabel="Emby 联动功能切换"
          className="prism-seg-glass"
          value={mode}
          onChange={setMode}
          options={[
            { value: 'sync', label: '同步验收' },
            {
              value: 'config',
              label: isDirty ? 'Emby 连接与映射 · 未保存' : 'Emby 连接与映射',
            },
          ]}
        />
        {mode === 'sync' && statusData?.configured ? (
          <div className="kk-bar-group">
            <Button
              size="sm"
              loading={verifying === 'verify'}
              disabled={verifying !== null}
              onClick={() => void handleVerify({ refresh: false })}
            >
              <RefreshCw size={14} aria-hidden="true" />
              检查同步状态
            </Button>
            <Button
              size="sm"
              variant="primary"
              loading={verifying === 'refresh'}
              disabled={verifying !== null}
              onClick={() => void handleVerify({ refresh: true })}
            >
              <Tv size={14} aria-hidden="true" />
              刷新并检查
            </Button>
          </div>
        ) : null}
      </div>

      {mode === 'config' ? (
        <div className="prism-reading-shell" data-testid="emby-config-panel">
          {config ? (
            <Panel className="crystal-lens">
              <EmbyServerSection
                config={config}
                embyApiKeyInput={embyApiKeyInput}
                onChange={setConfig}
                onEmbyApiKeyChange={setEmbyApiKeyInput}
              />
              <Divider />
              <EmbyMappingsSection config={config} onChange={setConfig} />
              <Divider />
              <EmbyWebhookSection
                config={config}
                openapiWebhookSecretInput={openapiWebhookSecretInput}
                onChange={setConfig}
                onOpenapiWebhookSecretChange={setOpenapiWebhookSecretInput}
              />
            </Panel>
          ) : loadingConfig ? (
            <Panel className="crystal-lens">
              <Skeleton size="title" width="sm" />
              <Skeleton size="tall" />
            </Panel>
          ) : (
            <Panel className="crystal-lens">
              <div className="opt-row">
                <span className="t-meta">Emby 配置尚未加载</span>
                <Button size="sm" onClick={() => void loadConfig()}>
                  重新加载
                </Button>
              </div>
            </Panel>
          )}
        </div>
      ) : loading ? (
        <div className="stack">
          <Skeleton size="banner" panel />
          <Skeleton size="tall" panel />
        </div>
      ) : !statusData || !statusData.configured ? (
        <Panel className="crystal-lens">
          <EmptyState
            icon={<Tv size={20} />}
            title="尚未连接 Emby"
            description="配置 Emby 服务器地址、API Key 与目录对应关系后，即可自动刷新媒体库并校验同步状态。"
            actions={
              <Button size="sm" variant="primary" onClick={() => setMode('config')}>
                <SettingsIcon size={14} aria-hidden="true" />
                配置 Emby 连接与映射
              </Button>
            }
          />
        </Panel>
      ) : (
        <>
          <Panel className="crystal-lens" flush>
            <KpiStrip
              items={[
                {
                  key: 'synced',
                  label: 'Emby 已同步',
                  value: <span className="u-ok">{statusData.synced}</span>,
                },
                {
                  key: 'pending',
                  label: '等待同步',
                  value: <span className="u-warn">{statusData.pending}</span>,
                },
                {
                  key: 'missing',
                  label: '尚未匹配',
                  value: <span className="u-danger">{statusData.missing}</span>,
                },
              ]}
            />
          </Panel>

          {statusData.missing > 0 ? (
            <Callout
              tone="info"
              title="如何排查「未匹配」记录？"
              actions={
                <Button
                  size="sm"
                  variant="secondary"
                  onClick={() => setMode('config')}
                >
                  <SettingsIcon size={13} aria-hidden="true" />
                  检查 Emby 目录映射
                </Button>
              }
            >
              若影片已在 Emby 媒体库中显示但仍标记「未匹配」，请先点击右上角「刷新并检查」重新核验；若仍未命中，请检查 Emby 媒体库是否已扫描到对应 STRM/挂载目录，或在「Emby 连接与映射」中配置正确的目录对应关系。
            </Callout>
          ) : null}

          <Panel
            title="待同步与未匹配"
            badge={<span className="badge tnum">{statusData.items.length} 条</span>}
            className="crystal-lens"
            flush
          >
            {statusData.items.length === 0 ? (
              <div className="panel-body">
                <EmptyState
                  compact
                  icon={<CheckCircle2 size={20} />}
                  title="暂无待同步或未匹配的影片"
                />
              </div>
            ) : (
              <TableWrap>
                <table className="tbl">
                  <thead>
                    <tr>
                      <th>入库条目</th>
                      <th>云端目标路径</th>
                      <th>同步状态</th>
                      <th>最近检查</th>
                      <th className="u-right">操作</th>
                    </tr>
                  </thead>
                  <tbody>
                    {statusData.items.map((item) => {
                      const st = item.emby_status || 'pending';
                      return (
                        <tr key={item.id}>
                          <td>
                            <Cluster gap="1">
                              {item.jav_number ? (
                                <span className="badge mono">{item.jav_number}</span>
                              ) : null}
                              <span className="t-item">{item.jav_title || item.original_name}</span>
                            </Cluster>
                          </td>
                          <td className="mono t-meta u-break-all">
                            {item.target_dir || '—'}
                          </td>
                          <td>
                            {st === 'synced' ? (
                              <Badge variant="ok">已同步</Badge>
                            ) : st === 'missing' ? (
                              <Badge variant="danger">未匹配</Badge>
                            ) : (
                              <Badge variant="warn">待同步</Badge>
                            )}
                          </td>
                          <td className="mono t-meta tnum u-nowrap">
                            {formatShortTime(item.last_checked_at || item.ts)}
                          </td>
                          <td className="u-right">
                            <Button
                              size="sm"
                              loading={verifying === item.id}
                              disabled={verifying !== null}
                              onClick={() =>
                                void handleVerify({ historyIds: [item.id], refresh: true })
                              }
                            >
                              刷新目录
                            </Button>
                          </td>
                        </tr>
                      );
                    })}
                  </tbody>
                </table>
              </TableWrap>
            )}
          </Panel>
        </>
      )}

      <FloatingSaveBar
        open={showDirtyBar}
        label="Emby 连接与映射配置有未保存更改"
        ariaLabel="Emby 配置未保存更改"
      >
        <Button
          size="sm"
          variant="secondary"
          disabled={savingConfig}
          onClick={handleDiscardConfig}
        >
          <RotateCcw size={14} aria-hidden="true" />
          撤销更改
        </Button>
        <Button
          size="sm"
          variant="primary"
          loading={savingConfig}
          data-testid="emby-config-save"
          onClick={() => void handleSaveConfig()}
        >
          <Save size={14} aria-hidden="true" />
          保存 Emby 配置
        </Button>
      </FloatingSaveBar>
    </div>
  );
}
