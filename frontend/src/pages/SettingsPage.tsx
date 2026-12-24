import { useCallback, useEffect, useRef, useState } from 'react';
import { RotateCcw, Save, Sparkles } from 'lucide-react';
import { useToast } from '../components/Toast';
import { UpdateSettings } from '../components/UpdateSettings';
import { Button, InlineRow, PageHeader, Panel, SectionTabs, Skeleton } from '../components/ui';
import { changedFields } from '../lib/changedFields';
import { api } from '../lib/api';
import { useCategories } from '../lib/categories';
import { notifyConfigUpdated, onConfigUpdated } from '../lib/configSync';
import { useDiagnostics } from '../lib/diagnostics';
import type { AppearanceController } from '../lib/theme';
import '../styles/settings-anchor.css';
import './settings/setup.css';
import type {
  AppConfigPatch,
  NavPage,
  PublicAppConfig,
  RegisterDirtyGuard,
  SettingsTabId,
  SystemVersionInfo,
  UpdateCheckResponse,
  UpdateState,
} from '../types/api';
import { AppearanceSection } from './settings/AppearanceSection';
import {
  DEFAULT_EMBY_CONFIG,
  EmbyMappingsSection,
  EmbyServerSection,
  EmbyWebhookSection,
} from './settings/EmbySection';
import { Block, Divider } from './settings/fields';
import {
  DEFAULT_NOTIFY_CONFIG,
  NotifyBarkSection,
  NotifyControlSection,
  NotifyTelegramSection,
  NotifyWebhookSection,
} from './settings/NotifySection';
import { SecuritySection } from './settings/SecuritySection';
import {
  StorageSection,
  hasDriveAccess,
  hasOrganizingFolders,
  resolveFallbackCategories,
} from './settings/StorageSection';

export type SettingsSubRoute = SettingsTabId;

/** 兼容旧版 SettingsTab 导出 */
export type SettingsTab =
  | 'storage'
  | 'media'
  | 'engine'
  | 'notify'
  | 'emby'
  | 'security'
  | 'appearance'
  | 'update'
  | 'system';

function mapTabToSubRoute(tab?: SettingsTab): SettingsSubRoute {
  switch (tab) {
    case 'appearance':
      return 'appearance';
    case 'notify':
    case 'emby':
      return 'notify';
    case 'security':
    case 'update':
    case 'system':
      return 'system';
    case 'storage':
    case 'engine':
    case 'media':
    default:
      return 'storage';
  }
}

export interface SettingsPageProps {
  activeTab?: SettingsTabId;
  subRoute?: SettingsSubRoute;
  initialTab?: SettingsTab;
  anchorScrollNonce?: number;
  onTabChange?: (tab: SettingsTabId) => void;
  counts?: {
    hasUpdate?: boolean;
    hasCredentialAlert?: boolean;
  };
  appearance: AppearanceController;
  versionInfo: SystemVersionInfo | null;
  updateCheck: UpdateCheckResponse | null;
  liveUpdateState: UpdateState | null;
  checkingUpdate: boolean;
  onCheckUpdate: (force: boolean) => Promise<void>;
  onRefreshAll: () => Promise<void>;
  onNavigate?: (page: NavPage, subTab?: string) => void;
  onOpenSetupWizard?: () => void;
  registerDirtyGuard?: RegisterDirtyGuard;
  username?: string;
  defaultPassword?: boolean;
  defaultCredentials?: boolean;
}

interface SecretInputs {
  cd2Token: string;
  cookies115: string;
  telegramBotToken: string;
  barkKey: string;
  webhookSecret: string;
  embyApiKey: string;
  openapiWebhookSecret: string;
}

const EMPTY_SECRETS: SecretInputs = {
  cd2Token: '',
  cookies115: '',
  telegramBotToken: '',
  barkKey: '',
  webhookSecret: '',
  embyApiKey: '',
  openapiWebhookSecret: '',
};

/**
 * 仅提取 SettingsPage 自身编辑的存储连接、通知与 Emby 字段，
 * 绝不回传 categories / routes / scraper / translator / openapi / media / replacement / engine 字段。
 */
function editableStorageSettings(
  config: PublicAppConfig,
  secrets: SecretInputs = EMPTY_SECRETS,
): AppConfigPatch {
  const patch: AppConfigPatch = {
    backend: config.backend,
    cd2_address: config.cd2_address,
    local_root: config.local_root ?? '',
  };
  if (secrets.cd2Token.trim()) patch.cd2_token = secrets.cd2Token.trim();
  if (secrets.cookies115.trim()) patch.cookies_115 = secrets.cookies115.trim();
  return patch;
}

function editableNotifyEmbySettings(
  config: PublicAppConfig,
  secrets: SecretInputs = EMPTY_SECRETS,
): AppConfigPatch {
  const notifyCfg = {
    ...DEFAULT_NOTIFY_CONFIG,
    ...(config.notify ?? {}),
  };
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

  const patch: AppConfigPatch = {
    notify: {
      enabled: notifyCfg.enabled,
      notify_on_success: notifyCfg.notify_on_success,
      notify_on_error: notifyCfg.notify_on_error,
      skip_empty_run: notifyCfg.skip_empty_run,
      skip_dry_run: notifyCfg.skip_dry_run,
      proxy_url: notifyCfg.proxy_url,
      telegram_enabled: notifyCfg.telegram_enabled,
      telegram_chat_id: notifyCfg.telegram_chat_id,
      telegram_base_url: notifyCfg.telegram_base_url,
      telegram_polling_enabled: notifyCfg.telegram_polling_enabled,
      telegram_allowed_chat_ids: notifyCfg.telegram_allowed_chat_ids,
      bark_enabled: notifyCfg.bark_enabled,
      bark_url: notifyCfg.bark_url,
      webhook_enabled: notifyCfg.webhook_enabled,
      webhook_url: notifyCfg.webhook_url,
    },
    emby: {
      enabled: embyCfg.enabled,
      base_url: embyCfg.base_url,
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

  if (secrets.telegramBotToken.trim() && patch.notify) {
    patch.notify.telegram_bot_token = secrets.telegramBotToken.trim();
  }
  if (secrets.barkKey.trim() && patch.notify) {
    patch.notify.bark_key = secrets.barkKey.trim();
  }
  if (secrets.webhookSecret.trim() && patch.notify) {
    patch.notify.webhook_secret = secrets.webhookSecret.trim();
  }
  if (secrets.embyApiKey.trim() && patch.emby) {
    patch.emby.api_key = secrets.embyApiKey.trim();
  }
  if (secrets.openapiWebhookSecret.trim()) {
    patch.openapi = {
      webhook_secret: secrets.openapiWebhookSecret.trim(),
    };
  }
  return patch;
}

function editableSettings(
  config: PublicAppConfig,
  secrets: SecretInputs = EMPTY_SECRETS,
): AppConfigPatch {
  return {
    ...editableStorageSettings(config, secrets),
    ...editableNotifyEmbySettings(config, secrets),
  };
}

function serializeStorageSnapshot(
  cfg: PublicAppConfig,
  secrets: SecretInputs,
): string {
  return JSON.stringify({
    patch: editableStorageSettings(cfg, secrets),
    cd2Token: secrets.cd2Token,
    cookies115: secrets.cookies115,
  });
}

function serializeNotifyEmbySnapshot(
  cfg: PublicAppConfig,
  secrets: SecretInputs,
): string {
  return JSON.stringify({
    patch: editableNotifyEmbySettings(cfg, secrets),
    telegramBotToken: secrets.telegramBotToken,
    barkKey: secrets.barkKey,
    webhookSecret: secrets.webhookSecret,
    embyApiKey: secrets.embyApiKey,
    openapiWebhookSecret: secrets.openapiWebhookSecret,
  });
}

function changedSettings(before: AppConfigPatch, after: AppConfigPatch): AppConfigPatch {
  const patch = changedFields(before, after);
  for (const section of ['notify', 'emby', 'openapi'] as const) {
    const updated = patch[section];
    if (updated) patch[section] = changedFields(before[section], updated);
  }
  return patch;
}

export function SettingsPage({
  activeTab,
  subRoute,
  initialTab,
  anchorScrollNonce = 0,
  onTabChange,
  counts,
  appearance,
  versionInfo,
  updateCheck,
  liveUpdateState,
  checkingUpdate,
  onCheckUpdate,
  onRefreshAll,
  onNavigate,
  onOpenSetupWizard,
  registerDirtyGuard,
  username,
  defaultPassword = false,
  defaultCredentials = false,
}: SettingsPageProps) {
  const toast = useToast();
  const { setCategories: syncGlobalCategories } = useCategories();
  const { refreshCached: refreshDiagnosticsCache } = useDiagnostics();
  const routeTab: SettingsTabId = activeTab ?? subRoute ?? mapTabToSubRoute(initialTab);

  const [config, setConfig] = useState<PublicAppConfig | null>(null);
  const [baselineConfig, setBaselineConfig] = useState<PublicAppConfig | null>(
    null,
  );
  const [loadingConfig, setLoadingConfig] = useState(true);
  const [saving, setSaving] = useState(false);

  const [secrets, setSecrets] = useState<SecretInputs>(EMPTY_SECRETS);

  const applyConfigSnapshot = useCallback(
    (rawCfg: PublicAppConfig) => {
      const normalizedCategories = resolveFallbackCategories(rawCfg);
      const cfg: PublicAppConfig = {
        ...rawCfg,
        local_root: rawCfg.local_root ?? '',
        categories: normalizedCategories,
      };
      setConfig(cfg);
      setBaselineConfig(cfg);
      setSecrets(EMPTY_SECRETS);
      syncGlobalCategories(normalizedCategories);
    },
    [syncGlobalCategories],
  );

  const loadConfig = useCallback(async () => {
    setLoadingConfig(true);
    try {
      applyConfigSnapshot(await api.getConfig());
    } catch (err) {
      toast.error(
        '读取设置失败',
        err instanceof Error ? err.message : undefined,
      );
    } finally {
      setLoadingConfig(false);
    }
  }, [applyConfigSnapshot, toast]);

  useEffect(() => {
    void loadConfig();
  }, [loadConfig]);

  useEffect(() => {
    if (anchorScrollNonce > 0) {
      window.scrollTo({ top: 0 });
    }
  }, [routeTab, anchorScrollNonce]);

  const handleTabChange = (next: SettingsTabId) => {
    if (onTabChange) onTabChange(next);
    else onNavigate?.('settings', next);
  };

  const handleDiscard = () => {
    if (!baselineConfig) return;
    applyConfigSnapshot(baselineConfig);
  };

  const handleSaveConfig = async () => {
    if (!config || !baselineConfig || saving) return;
    const patch = changedSettings(
      editableSettings(baselineConfig),
      editableSettings(config, secrets),
    );
    if (Object.keys(patch).length === 0) {
      handleDiscard();
      return;
    }
    setSaving(true);
    try {
      applyConfigSnapshot(await api.updateConfig(patch));
      notifyConfigUpdated('settings');
      await Promise.allSettled([onRefreshAll(), refreshDiagnosticsCache()]);
      toast.success('设置已保存');
    } catch (err) {
      toast.error('保存设置失败', err instanceof Error ? err.message : undefined);
    } finally {
      setSaving(false);
    }
  };

  const handleP115QRSuccess = async (switchedBackend: boolean) => {
    setSecrets((s) => ({ ...s, cookies115: '' }));
    try {
      const fresh = await api.getConfig();
      setConfig((prev) =>
        prev
          ? {
              ...prev,
              backend: switchedBackend ? fresh.backend : prev.backend,
              cookies_115_set: fresh.cookies_115_set,
              cookies_115_masked: fresh.cookies_115_masked,
            }
          : fresh,
      );
      setBaselineConfig((prev) =>
        prev
          ? {
              ...prev,
              backend: switchedBackend ? fresh.backend : prev.backend,
              cookies_115_set: fresh.cookies_115_set,
              cookies_115_masked: fresh.cookies_115_masked,
            }
          : fresh,
      );
      notifyConfigUpdated('settings');
      await Promise.allSettled([onRefreshAll(), refreshDiagnosticsCache()]);
    } catch (err) {
      toast.error(
        '刷新配置失败',
        err instanceof Error ? err.message : undefined,
      );
    }
  };

  const storageDirty = Boolean(
    config &&
      baselineConfig &&
      serializeStorageSnapshot(config, secrets) !==
        serializeStorageSnapshot(baselineConfig, EMPTY_SECRETS),
  );
  const notifyDirty = Boolean(
    config &&
      baselineConfig &&
      serializeNotifyEmbySnapshot(config, secrets) !==
        serializeNotifyEmbySnapshot(baselineConfig, EMPTY_SECRETS),
  );
  const isDirty = storageDirty || notifyDirty;

  const isDirtyRef = useRef(isDirty);
  isDirtyRef.current = isDirty;
  const savingRef = useRef(saving);
  savingRef.current = saving;

  useEffect(() => {
    if (!registerDirtyGuard) return;
    return registerDirtyGuard('settings', () => isDirtyRef.current);
  }, [registerDirtyGuard]);

  useEffect(() => {
    return onConfigUpdated((source) => {
      if (source === 'settings' || isDirtyRef.current || savingRef.current) return;
      void loadConfig();
    });
  }, [loadConfig]);

  const showSystemDot = Boolean(
    counts?.hasUpdate ||
      counts?.hasCredentialAlert ||
      updateCheck?.update_available ||
      defaultCredentials ||
      defaultPassword,
  );

  const dirtySources = [
    storageDirty ? '存储' : '',
    notifyDirty ? '集成' : '',
  ].filter(Boolean);
  const dirtyText =
    routeTab === 'appearance' || routeTab === 'system'
      ? `${dirtySources.join(' / ')}设置中有未保存更改`
      : dirtySources.length > 1
        ? `${dirtySources.join(' / ')}设置中有未保存更改`
        : '有未保存更改';
  const jumpTargetTab: SettingsTabId | null =
    routeTab === 'appearance' || routeTab === 'system'
      ? storageDirty
        ? 'storage'
        : notifyDirty
          ? 'notify'
          : null
      : null;

  const renderSectionPlaceholder = () => {
    if (loadingConfig) {
      return (
        <div className="settings-grid-2">
          <Panel className="crystal-lens">
            <Skeleton size="title" width="sm" />
            <Skeleton size="panel" />
          </Panel>
          <Panel className="crystal-lens">
            <Skeleton size="title" width="sm" />
            <Skeleton size="tall" />
          </Panel>
        </div>
      );
    }
    return (
      <Panel className="crystal-lens">
        <div className="opt-row">
          <span className="t-meta">配置尚未加载</span>
          <Button size="sm" onClick={() => void loadConfig()}>
            重新加载
          </Button>
        </div>
      </Panel>
    );
  };

  return (
    <div
      className={`stack settings-single prism-view-glide${isDirty ? ' is-dirty' : ''}`}
      data-testid="settings-page"
    >
      <PageHeader
        title="系统设置"
        actions={
          onOpenSetupWizard ? (
            <Button
              size="sm"
              data-testid="settings-open-setup-wizard"
              onClick={() => {
                if (isDirty) {
                  toast.warning('请先保存或撤销当前设置更改');
                  return;
                }
                onOpenSetupWizard();
              }}
            >
              <Sparkles size={14} aria-hidden="true" />
              首次配置引导
            </Button>
          ) : undefined
        }
      />

      <SectionTabs<SettingsTabId>
        id="settings"
        label="系统设置分区"
        className="prism-seg-glass"
        active={routeTab}
        onChange={handleTabChange}
        tabs={[
          {
            id: 'storage',
            label: '云盘与分类',
            dot: storageDirty,
            dotTone: 'warn',
          },
          {
            id: 'notify',
            label: '通知与 Emby',
            dot: notifyDirty,
            dotTone: 'warn',
          },
          { id: 'appearance', label: '主题与外观' },
          {
            id: 'system',
            label: '账号与版本',
            dot: showSystemDot,
            dotTone: 'warn',
          },
        ]}
      />

      {routeTab === 'storage' ? (
        <section
          id="settings-panel-storage"
          role="tabpanel"
          aria-labelledby="settings-tab-storage"
          className="stack"
        >
          {config ? (
            <>
              <Panel className="crystal-lens">
                <StorageSection
                  config={config}
                  baselineBackend={baselineConfig?.backend ?? config.backend}
                  cd2TokenInput={secrets.cd2Token}
                  onArticle={() => {
                    if (isDirty) toast.warning('请先保存或撤销设置更改');
                    else onNavigate?.('organize', 'article');
                  }}
                  onOpenRoutes={() => {
                    if (isDirty) toast.warning('请先保存或撤销设置更改');
                    else onNavigate?.('organize', 'routes');
                  }}
                  cookies115Input={secrets.cookies115}
                  onChange={setConfig}
                  onCd2TokenChange={(cd2Token) =>
                    setSecrets((s) => ({ ...s, cd2Token }))
                  }
                  onCookies115Change={(cookies115) =>
                    setSecrets((s) => ({ ...s, cookies115 }))
                  }
                  onP115QRSuccess={handleP115QRSuccess}
                />
              </Panel>

              {onNavigate ? (
                <InlineRow gap="2" wrap data-testid="settings-shortcuts">
                  <Button size="sm" onClick={() => onNavigate('scraper', 'sources')}>
                    刮削中心
                  </Button>
                  <Button size="sm" onClick={() => onNavigate('scraper', 'media')}>
                    输出与水印
                  </Button>
                  <Button size="sm" onClick={() => onNavigate('strm', 'sync')}>
                    STRM 与直链
                  </Button>
                  <Button size="sm" onClick={() => onNavigate('maintenance', 'replacement')}>
                    智能洗版
                  </Button>
                  <Button size="sm" onClick={() => onNavigate('organize', 'schedule')}>
                    定时计划
                  </Button>
                </InlineRow>
              ) : null}

              {onNavigate && hasDriveAccess(config) && hasOrganizingFolders(config) && !isDirty && (
                <div className="setup-next">
                  <Button variant="primary" onClick={() => onNavigate('organize', 'run')}>
                    前往整理中心
                  </Button>
                </div>
              )}
            </>
          ) : (
            renderSectionPlaceholder()
          )}
        </section>
      ) : null}

      {routeTab === 'notify' ? (
        <section
          id="settings-panel-notify"
          role="tabpanel"
          aria-labelledby="settings-tab-notify"
          className="stack"
        >
          {config ? (
            <>
              <div className="settings-grid-2">
                <Panel className="crystal-lens">
                  <EmbyServerSection
                    config={config}
                    embyApiKeyInput={secrets.embyApiKey}
                    onChange={setConfig}
                    onEmbyApiKeyChange={(embyApiKey) =>
                      setSecrets((s) => ({ ...s, embyApiKey }))
                    }
                  />
                  <Divider />
                  <EmbyWebhookSection
                    config={config}
                    openapiWebhookSecretInput={secrets.openapiWebhookSecret}
                    onChange={setConfig}
                    onOpenapiWebhookSecretChange={(openapiWebhookSecret) =>
                      setSecrets((s) => ({ ...s, openapiWebhookSecret }))
                    }
                  />
                  <Divider />
                  <details className="setup-fold">
                    <summary>Emby 目录对应关系</summary>
                    <EmbyMappingsSection config={config} onChange={setConfig} />
                  </details>
                </Panel>
                <Panel className="crystal-lens">
                  <NotifyControlSection
                    config={config}
                    telegramBotTokenInput={secrets.telegramBotToken}
                    barkKeyInput={secrets.barkKey}
                    webhookSecretInput={secrets.webhookSecret}
                    onChange={setConfig}
                  />
                </Panel>
              </div>
              <div className="settings-grid-2">
                <Panel className="crystal-lens">
                  <NotifyTelegramSection
                    config={config}
                    telegramBotTokenInput={secrets.telegramBotToken}
                    onChange={setConfig}
                    onTelegramBotTokenChange={(telegramBotToken) =>
                      setSecrets((s) => ({ ...s, telegramBotToken }))
                    }
                  />
                </Panel>
                <Panel className="crystal-lens">
                  <NotifyBarkSection
                    config={config}
                    barkKeyInput={secrets.barkKey}
                    onChange={setConfig}
                    onBarkKeyChange={(barkKey) =>
                      setSecrets((s) => ({ ...s, barkKey }))
                    }
                  />
                  <Divider />
                  <NotifyWebhookSection
                    config={config}
                    webhookSecretInput={secrets.webhookSecret}
                    onChange={setConfig}
                    onWebhookSecretChange={(webhookSecret) =>
                      setSecrets((s) => ({ ...s, webhookSecret }))
                    }
                  />
                </Panel>
              </div>
            </>
          ) : (
            renderSectionPlaceholder()
          )}
        </section>
      ) : null}

      {routeTab === 'appearance' ? (
        <section
          id="settings-panel-appearance"
          role="tabpanel"
          aria-labelledby="settings-tab-appearance"
        >
          <Panel className="crystal-lens">
            <AppearanceSection controller={appearance} />
          </Panel>
        </section>
      ) : null}

      {routeTab === 'system' ? (
        <section
          id="settings-panel-system"
          role="tabpanel"
          aria-labelledby="settings-tab-system"
        >
          <div className="settings-grid-2">
            <Panel className="crystal-lens">
              <SecuritySection
                username={username}
                defaultPassword={defaultPassword}
                defaultCredentials={defaultCredentials}
                onRefreshAll={onRefreshAll}
              />
            </Panel>
            <Panel className="crystal-lens">
              <Block title="版本与更新">
                <UpdateSettings
                  versionInfo={versionInfo}
                  updateCheck={updateCheck}
                  liveUpdateState={liveUpdateState}
                  checking={checkingUpdate}
                  onCheck={onCheckUpdate}
                />
              </Block>
            </Panel>
          </div>
        </section>
      ) : null}

      {isDirty ? (
        <div className="kk-dirty-bar" role="region" aria-label="未保存更改">
          <span className="kk-dirty-bar-text">{dirtyText}</span>
          <div className="kk-dirty-bar-actions">
            {jumpTargetTab ? (
              <Button
                size="sm"
                variant="ghost"
                disabled={saving}
                onClick={() => handleTabChange(jumpTargetTab)}
              >
                查看更改项
              </Button>
            ) : null}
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
              data-testid="settings-save"
              onClick={() => void handleSaveConfig()}
            >
              <Save size={14} aria-hidden="true" />
              保存设置
            </Button>
          </div>
        </div>
      ) : null}
    </div>
  );
}
