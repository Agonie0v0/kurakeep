import { useCallback, useEffect, useRef, useState } from 'react';
import { RotateCcw, Save, Sparkles } from 'lucide-react';
import { useToast } from '../components/Toast';
import { UpdateSettings } from '../components/UpdateSettings';
import {
  Button,
  FloatingSaveBar,
  PageHeader,
  Panel,
  Skeleton,
} from '../components/ui';
import { api } from '../lib/api';
import { cloneCategories, useCategories } from '../lib/categories';
import { changedFields } from '../lib/changedFields';
import { notifyConfigUpdated, onConfigUpdated } from '../lib/configSync';
import { useDiagnostics } from '../lib/diagnostics';
import {
  settingsDestinations,
  type SlimSettingsTab,
} from '../lib/settings-navigation';
import type { AppearanceController } from '../lib/theme';
import '../styles/settings-anchor.css';
import './settings/setup.css';
import type {
  AppConfigPatch,
  NavPage,
  PublicAppConfig,
  RegisterDirtyGuard,
  SettingsSubSectionId,
  SettingsTabId,
  StrmSyncProgress,
  SystemStatus,
  SystemVersionInfo,
  UpdateCheckResponse,
  UpdateState,
} from '../types/api';
import { AppearanceSection } from './settings/AppearanceSection';
import { Block } from './settings/fields';
import {
  DEFAULT_NOTIFY_CONFIG,
  NotifyBarkSection,
  NotifyControlSection,
  NotifyTelegramSection,
  NotifyWebhookSection,
} from './settings/NotifySection';
import { DEFAULT_OPENAPI_CONFIG, OpenApiSection } from './settings/OpenApiSection';
import { SecuritySection } from './settings/SecuritySection';
import { SettingsNavigation } from './settings/SettingsNavigation';
import {
  StorageSection,
  applyCategoriesSync,
  resolveFallbackCategories,
} from './settings/StorageSection';

export type SettingsSubRoute = SettingsTabId;

/** 兼容旧版 SettingsTab 导出 */
export type SettingsTab =
  | 'storage'
  | 'organize'
  | 'scraper'
  | 'streaming'
  | 'media'
  | 'engine'
  | 'notify'
  | 'emby'
  | 'security'
  | 'appearance'
  | 'update'
  | 'system';

interface ResolvedSettingsTarget {
  tab: SlimSettingsTab;
  sub?: SettingsSubSectionId;
}

function resolveSettingsTarget(
  rawTab?: SettingsTabId | SettingsTab,
  rawSub?: SettingsSubSectionId,
): ResolvedSettingsTarget {
  switch (rawTab) {
    case 'notify':
      return { tab: 'notify' };
    case 'security':
      return {
        tab: 'security',
        sub: rawSub === 'openapi' ? 'openapi' : 'account',
      };
    case 'system':
      return { tab: 'security', sub: 'account' };
    case 'appearance':
      return {
        tab: 'appearance',
        sub: rawSub === 'update' ? 'update' : undefined,
      };
    case 'update':
      return { tab: 'appearance', sub: 'update' };
    case 'storage':
    default:
      return { tab: 'storage' };
  }
}

export interface SettingsPageProps {
  activeTab?: SettingsTabId;
  activeSubSection?: SettingsSubSectionId;
  subRoute?: SettingsSubRoute;
  initialTab?: SettingsTab;
  anchorScrollNonce?: number;
  onTabChange?: (tab: SettingsTabId, sub?: SettingsSubSectionId) => void;
  counts?: {
    hasUpdate?: boolean;
    hasCredentialAlert?: boolean;
  };
  appearance: AppearanceController;
  status?: SystemStatus | null;
  liveStrmProgress?: StrmSyncProgress | null;
  onCancelRun?: () => Promise<void>;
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
  openapiWebhookSecret: string;
}

const EMPTY_SECRETS: SecretInputs = {
  cd2Token: '',
  cookies115: '',
  telegramBotToken: '',
  barkKey: '',
  webhookSecret: '',
  openapiWebhookSecret: '',
};

function normalizeSettingsConfig(rawCfg: PublicAppConfig): PublicAppConfig {
  const normalizedCategories = cloneCategories(resolveFallbackCategories(rawCfg));
  return applyCategoriesSync(
    {
      ...rawCfg,
      local_root: rawCfg.local_root ?? '',
      notify: {
        ...DEFAULT_NOTIFY_CONFIG,
        ...(rawCfg.notify ?? {}),
      },
      openapi: {
        ...DEFAULT_OPENAPI_CONFIG,
        ...(rawCfg.openapi ?? {}),
      },
    },
    normalizedCategories,
  );
}

/** 仅提取存储连接字段 */
function editableStoragePatch(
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

/** 仅提取消息通知字段 */
function editableNotifyPatch(
  config: PublicAppConfig,
  secrets: SecretInputs = EMPTY_SECRETS,
): AppConfigPatch {
  const notifyCfg = {
    ...DEFAULT_NOTIFY_CONFIG,
    ...(config.notify ?? {}),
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
  return patch;
}

/** 仅提取 OpenAPI 字段 */
function editableOpenApiPatch(
  config: PublicAppConfig,
  secrets: SecretInputs = EMPTY_SECRETS,
): AppConfigPatch {
  const openapiCfg = {
    ...DEFAULT_OPENAPI_CONFIG,
    ...(config.openapi ?? {}),
  };

  const patch: AppConfigPatch = {
    openapi: {
      enabled: openapiCfg.enabled,
      default_rate_limit_rpm: openapiCfg.default_rate_limit_rpm,
      allow_organize_submit: openapiCfg.allow_organize_submit,
      webhook_url: openapiCfg.webhook_url,
    },
  };

  if (secrets.openapiWebhookSecret.trim() && patch.openapi) {
    patch.openapi.webhook_secret = secrets.openapiWebhookSecret.trim();
  }
  return patch;
}

function editableSettings(
  config: PublicAppConfig,
  secrets: SecretInputs = EMPTY_SECRETS,
): AppConfigPatch {
  return {
    ...editableStoragePatch(config, secrets),
    ...editableNotifyPatch(config, secrets),
    ...editableOpenApiPatch(config, secrets),
  };
}

function serializeStorageSnapshot(
  cfg: PublicAppConfig,
  secrets: SecretInputs,
): string {
  return JSON.stringify({
    patch: editableStoragePatch(cfg, secrets),
    cd2Token: secrets.cd2Token,
    cookies115: secrets.cookies115,
  });
}

function serializeNotifySnapshot(
  cfg: PublicAppConfig,
  secrets: SecretInputs,
): string {
  return JSON.stringify({
    patch: editableNotifyPatch(cfg, secrets),
    telegramBotToken: secrets.telegramBotToken,
    barkKey: secrets.barkKey,
    webhookSecret: secrets.webhookSecret,
  });
}

function serializeOpenApiSnapshot(
  cfg: PublicAppConfig,
  secrets: SecretInputs,
): string {
  return JSON.stringify({
    patch: editableOpenApiPatch(cfg, secrets),
    openapiWebhookSecret: secrets.openapiWebhookSecret,
  });
}

function changedSettings(
  before: AppConfigPatch,
  after: AppConfigPatch,
): AppConfigPatch {
  const patch = changedFields(before, after);
  for (const section of ['notify', 'openapi'] as const) {
    const updated = patch[section];
    if (updated) {
      const nestedDiff = changedFields(before[section], updated);
      if (Object.keys(nestedDiff).length > 0) {
        patch[section] = nestedDiff;
      } else {
        delete patch[section];
      }
    }
  }
  return patch;
}

export function SettingsPage({
  activeTab,
  activeSubSection,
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

  const resolved = resolveSettingsTarget(
    activeTab ?? subRoute ?? initialTab,
    activeSubSection,
  );
  const routeTab: SlimSettingsTab = resolved.tab;
  const effectiveSub: SettingsSubSectionId | undefined = resolved.sub;

  const [config, setConfig] = useState<PublicAppConfig | null>(null);
  const [baselineConfig, setBaselineConfig] = useState<PublicAppConfig | null>(
    null,
  );
  const [loadingConfig, setLoadingConfig] = useState(true);
  const [saving, setSaving] = useState(false);
  const [secrets, setSecrets] = useState<SecretInputs>(EMPTY_SECRETS);

  const applyConfigSnapshot = useCallback(
    (rawCfg: PublicAppConfig) => {
      const nextDraft = normalizeSettingsConfig(rawCfg);
      const nextBase = normalizeSettingsConfig(rawCfg);
      setConfig(nextDraft);
      setBaselineConfig(nextBase);
      setSecrets(EMPTY_SECRETS);
      syncGlobalCategories(cloneCategories(resolveFallbackCategories(nextBase)));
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
    if (anchorScrollNonce > 0) window.scrollTo({ top: 0 });
  }, [routeTab, effectiveSub, anchorScrollNonce]);

  const handleTabChange = useCallback(
    (next: SlimSettingsTab, sub?: SettingsSubSectionId) => {
      if (onTabChange) {
        onTabChange(next, sub);
      } else if (onNavigate) {
        onNavigate('settings', sub ? `${next}&sub=${sub}` : next);
      }
    },
    [onTabChange, onNavigate],
  );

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
      toast.error(
        '保存设置失败',
        err instanceof Error ? err.message : undefined,
      );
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
          : normalizeSettingsConfig(fresh),
      );
      setBaselineConfig((prev) =>
        prev
          ? {
              ...prev,
              backend: switchedBackend ? fresh.backend : prev.backend,
              cookies_115_set: fresh.cookies_115_set,
              cookies_115_masked: fresh.cookies_115_masked,
            }
          : normalizeSettingsConfig(fresh),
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
      serializeNotifySnapshot(config, secrets) !==
        serializeNotifySnapshot(baselineConfig, EMPTY_SECRETS),
  );
  const openapiDirty = Boolean(
    config &&
      baselineConfig &&
      serializeOpenApiSnapshot(config, secrets) !==
        serializeOpenApiSnapshot(baselineConfig, EMPTY_SECRETS),
  );

  const isDirty = storageDirty || notifyDirty || openapiDirty;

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

  const hasCredentialAlert = Boolean(
    counts?.hasCredentialAlert || defaultCredentials || defaultPassword,
  );
  const hasUpdate = Boolean(counts?.hasUpdate || updateCheck?.update_available);

  const activeItem =
    settingsDestinations.find(
      (item) => item.tab === routeTab && item.sub === effectiveSub,
    ) ??
    settingsDestinations.find((item) => item.tab === routeTab) ??
    settingsDestinations[0];

  const indicators: Record<string, boolean> = {
    storage: storageDirty,
    notify: notifyDirty,
    openapi: openapiDirty,
    account: hasCredentialAlert,
    update: hasUpdate,
  };

  const dirtySources: Array<{
    tab: SlimSettingsTab;
    sub?: SettingsSubSectionId;
    label: string;
  }> = [
    ...(storageDirty ? [{ tab: 'storage' as const, label: '存储连接' }] : []),
    ...(notifyDirty ? [{ tab: 'notify' as const, label: '消息通知' }] : []),
    ...(openapiDirty
      ? [{ tab: 'security' as const, sub: 'openapi' as const, label: '对外 API' }]
      : []),
  ];

  const currentViewHasOwnDirty =
    (activeItem.key === 'storage' && storageDirty) ||
    (activeItem.key === 'notify' && notifyDirty) ||
    (activeItem.key === 'openapi' && openapiDirty);

  const jumpTarget = !currentViewHasOwnDirty ? dirtySources[0] ?? null : null;
  const dirtyText =
    !currentViewHasOwnDirty || dirtySources.length > 1
      ? `${dirtySources.map((s) => s.label).join(' / ')}有未保存更改`
      : '有未保存更改';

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
      className={`settings-anchor-page prism-reading-shell prism-view-glide${
        isDirty ? ' is-dirty' : ''
      }`}
      data-testid="settings-page"
    >
      <PageHeader
        title="系统设置"
        className="settings-heading"
        meta={activeItem.label}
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

      <div className="settings-layout">
        <SettingsNavigation
          activeItem={activeItem}
          indicators={indicators}
          onSelect={handleTabChange}
        />

        <div className="settings-main-stack">
          {/* 1. 存储连接 */}
          {routeTab === 'storage' ? (
            <section
              id="settings-panel-storage"
              aria-label={activeItem.label}
              className="stack"
            >
              {config ? (
                <StorageSection
                  config={config}
                  baselineBackend={baselineConfig?.backend ?? config.backend}
                  cd2TokenInput={secrets.cd2Token}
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
              ) : (
                renderSectionPlaceholder()
              )}
            </section>
          ) : null}

          {/* 2. 消息通知 */}
          {routeTab === 'notify' ? (
            <section
              id="settings-panel-notify"
              aria-label={activeItem.label}
              className="stack"
            >
              {config ? (
                <>
                  <div className="settings-grid-2">
                    <Panel className="crystal-lens">
                      <NotifyControlSection
                        config={config}
                        telegramBotTokenInput={secrets.telegramBotToken}
                        barkKeyInput={secrets.barkKey}
                        webhookSecretInput={secrets.webhookSecret}
                        onChange={setConfig}
                      />
                    </Panel>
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
                  </div>
                  <div className="settings-grid-2">
                    <Panel className="crystal-lens">
                      <NotifyBarkSection
                        config={config}
                        barkKeyInput={secrets.barkKey}
                        onChange={setConfig}
                        onBarkKeyChange={(barkKey) =>
                          setSecrets((s) => ({ ...s, barkKey }))
                        }
                      />
                    </Panel>
                    <Panel className="crystal-lens">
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

          {/* 3. 对外 API & 4. 账号安全 */}
          {routeTab === 'security' ? (
            <section
              id="settings-panel-security"
              aria-label={activeItem.label}
              className="stack"
            >
              {activeItem.key === 'account' ? (
                <div
                  id="settings-account-block"
                  className="settings-section-anchor"
                >
                  <SecuritySection
                    username={username}
                    defaultPassword={defaultPassword}
                    defaultCredentials={defaultCredentials}
                    onRefreshAll={onRefreshAll}
                  />
                </div>
              ) : (
                <div
                  id="settings-openapi-block"
                  className="settings-section-anchor"
                >
                  {config ? (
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
                    renderSectionPlaceholder()
                  )}
                </div>
              )}
            </section>
          ) : null}

          {/* 5. 外观隐私 & 6. 版本更新 */}
          {routeTab === 'appearance' ? (
            <section
              id="settings-panel-appearance"
              aria-label={activeItem.label}
              className="stack"
            >
              {activeItem.key === 'appearance' ? (
                <Panel className="crystal-lens">
                  <AppearanceSection controller={appearance} />
                </Panel>
              ) : (
                <div
                  id="settings-update-block"
                  className="settings-section-anchor"
                >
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
              )}
            </section>
          ) : null}
        </div>
      </div>

      <FloatingSaveBar
        open={isDirty}
        label={dirtyText}
        ariaLabel="未保存更改"
      >
        {jumpTarget ? (
          <Button
            size="sm"
            variant="ghost"
            disabled={saving}
            onClick={() => handleTabChange(jumpTarget.tab, jumpTarget.sub)}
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
      </FloatingSaveBar>
    </div>
  );
}
