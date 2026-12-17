import { useCallback, useEffect, useState } from 'react';
import { ArrowRight, Radar, RotateCcw, Save, ShieldCheck, Zap } from 'lucide-react';
import { DirPickerDialog } from '../components/DirPickerDialog';
import { useToast } from '../components/Toast';
import { UpdateSettings } from '../components/UpdateSettings';
import { Button, InlineRow, PageHeader, Panel, Skeleton } from '../components/ui';
import { changedFields } from '../lib/changedFields';
import { api } from '../lib/api';
import { useCategories } from '../lib/categories';
import { useDiagnostics } from '../lib/diagnostics';
import type { AppearanceController } from '../lib/theme';
import '../styles/settings-anchor.css';
import './settings/setup.css';
import type {
  AppConfigPatch,
  NavPage,
  PublicAppConfig,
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
  applyCategoriesSync,
  resolveFallbackCategories,
  type PickDirHandler,
  type RouteFieldKey,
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

type AnchorSectionId =
  | 'sec-storage'
  | 'sec-emby'
  | 'sec-appearance'
  | 'sec-system';

interface AnchorNavItem {
  id: AnchorSectionId;
  label: string;
  tab: SettingsTabId;
}

const ANCHOR_ITEMS: readonly AnchorNavItem[] = [
  { id: 'sec-storage', label: '云盘与分类', tab: 'storage' },
  { id: 'sec-emby', label: '通知与 Emby', tab: 'notify' },
  { id: 'sec-appearance', label: '主题与外观', tab: 'appearance' },
  { id: 'sec-system', label: '账号与版本', tab: 'system' },
];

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

function mapTabToAnchor(tab?: SettingsTab | SettingsTabId): AnchorSectionId {
  switch (tab) {
    case 'appearance':
      return 'sec-appearance';
    case 'notify':
    case 'emby':
      return 'sec-emby';
    case 'security':
    case 'update':
    case 'system':
      return 'sec-system';
    case 'storage':
    case 'engine':
    case 'media':
    default:
      return 'sec-storage';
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
}

const EMPTY_SECRETS: SecretInputs = {
  cd2Token: '',
  cookies115: '',
  telegramBotToken: '',
  barkKey: '',
  webhookSecret: '',
  embyApiKey: '',
};

/**
 * 仅提取 SettingsPage 自身编辑的存储、分类、通知与 Emby 字段，
 * 绝不回传 scraper / translator / openapi / media / replacement / engine 字段。
 */
function editableSettings(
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

  const categoriesPayload = resolveFallbackCategories(config);
  const syncedConfig = applyCategoriesSync(config, categoriesPayload);

  const patch: AppConfigPatch = {
    backend: config.backend,
    cd2_address: config.cd2_address,
    local_root: config.local_root,
    mixed_inbox: config.mixed_inbox,
    jav_inbox: syncedConfig.jav_inbox,
    cn_inbox: syncedConfig.cn_inbox,
    jav_library: syncedConfig.jav_library,
    cn_library: syncedConfig.cn_library,
    categories: categoriesPayload,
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
    },
  };

  if (secrets.cd2Token.trim()) patch.cd2_token = secrets.cd2Token.trim();
  if (secrets.cookies115.trim()) patch.cookies_115 = secrets.cookies115.trim();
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
  return patch;
}

function serializeEditableSnapshot(
  cfg: PublicAppConfig,
  secrets: SecretInputs,
): string {
  return JSON.stringify({
    patch: editableSettings(cfg, secrets),
    secrets,
  });
}

function changedSettings(before: AppConfigPatch, after: AppConfigPatch): AppConfigPatch {
  const patch = changedFields(before, after);
  for (const section of ['notify', 'emby'] as const) {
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
  username,
  defaultPassword = false,
  defaultCredentials = false,
}: SettingsPageProps) {
  const toast = useToast();
  const { setCategories: syncGlobalCategories } = useCategories();
  const { refreshCached: refreshDiagnosticsCache } = useDiagnostics();
  const routeTab = activeTab ?? subRoute ?? mapTabToSubRoute(initialTab);
  const activeAnchor = mapTabToAnchor(routeTab);

  const [config, setConfig] = useState<PublicAppConfig | null>(null);
  const [baselineConfig, setBaselineConfig] = useState<PublicAppConfig | null>(
    null,
  );
  const [loadingConfig, setLoadingConfig] = useState(true);
  const [saving, setSaving] = useState(false);

  const [secrets, setSecrets] = useState<SecretInputs>(EMPTY_SECRETS);

  const [pickerTarget, setPickerTarget] = useState<{
    initialRef: string;
    label: string;
    onSelect: (ref: string) => void;
  } | null>(null);

  const applyConfigSnapshot = useCallback(
    (rawCfg: PublicAppConfig) => {
      const normalizedCategories = resolveFallbackCategories(rawCfg);
      const cfg: PublicAppConfig = applyCategoriesSync(
        {
          ...rawCfg,
          local_root: rawCfg.local_root ?? '',
        },
        normalizedCategories,
      );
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
    window.scrollTo({ top: 0 });
    const button = document.querySelector<HTMLElement>('.settings-anchor-btn[aria-current="true"]');
    if (button && button.parentElement) {
      const nav = button.parentElement;
      if (nav.scrollWidth > nav.clientWidth) {
        nav.scrollLeft = button.offsetLeft - (nav.clientWidth - button.clientWidth) / 2;
      }
    }
  }, [routeTab, anchorScrollNonce]);

  const handleAnchorClick = (item: AnchorNavItem) => {
    if (onTabChange) onTabChange(item.tab);
    else onNavigate?.('settings', item.tab);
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
      await Promise.allSettled([onRefreshAll(), refreshDiagnosticsCache()]);
      toast.success('设置已保存');
    } catch (err) {
      toast.error('保存设置失败', err instanceof Error ? err.message : undefined);
    } finally {
      setSaving(false);
    }
  };

  const isDirty = Boolean(
    config &&
      baselineConfig &&
      serializeEditableSnapshot(config, secrets) !==
        serializeEditableSnapshot(baselineConfig, EMPTY_SECRETS),
  );

  const showSystemDot = Boolean(
    counts?.hasUpdate ||
      counts?.hasCredentialAlert ||
      updateCheck?.update_available ||
      defaultCredentials ||
      defaultPassword,
  );

  const renderSectionPlaceholder = () => {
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
      className={`settings-anchor-page${isDirty ? ' is-dirty' : ''}`}
      data-testid="settings-page"
    >
      <PageHeader
        title="系统设置"
        meta="云盘连接与分类目录、通知与 Emby、外观主题与账号安全"
      />

      <div className="settings-layout">
        <nav className="settings-anchor-nav" aria-label="设置分区">
          {ANCHOR_ITEMS.map((item) => {
            const isCurrent = activeAnchor === item.id;
            return (
              <button
                key={item.id}
                type="button"
                className="settings-anchor-btn"
                data-anchor={item.id}
                aria-current={isCurrent ? 'true' : undefined}
                onClick={() => handleAnchorClick(item)}
              >
                <span>{item.label}</span>
                {item.id === 'sec-system' && showSystemDot ? (
                  <span
                    className="settings-anchor-dot"
                    aria-label="有新版本或需更改默认密码"
                  />
                ) : null}
              </button>
            );
          })}
        </nav>

        <div className="settings-main-stack">
          <section
            id="sec-storage"
            className="settings-section-anchor"
            aria-label="云盘与分类"
            hidden={activeAnchor !== 'sec-storage'}
          >
            {config ? (
              <>
                <Panel>
                  <StorageSection
                    config={config}
                    cd2TokenInput={secrets.cd2Token}
                    onArticle={() => {
                      if (isDirty) toast.warning('请先保存或撤销设置更改');
                      else onNavigate?.('organize', 'article');
                    }}
                    cookies115Input={secrets.cookies115}
                    onChange={setConfig}
                    onCd2TokenChange={(cd2Token) =>
                      setSecrets((s) => ({ ...s, cd2Token }))
                    }
                    onCookies115Change={(cookies115) =>
                      setSecrets((s) => ({ ...s, cookies115 }))
                    }
                    onPickDir={((fieldPath, label, options) => {
                      const hasUnsavedStorageCreds = Boolean(
                        baselineConfig &&
                          (config.backend !== baselineConfig.backend ||
                            config.cd2_address.trim() !==
                              baselineConfig.cd2_address.trim() ||
                            (config.local_root ?? '').trim() !==
                              (baselineConfig.local_root ?? '').trim() ||
                            secrets.cd2Token.trim() !== '' ||
                            secrets.cookies115.trim() !== ''),
                      );
                      if (!hasUnsavedStorageCreds && !hasDriveAccess(config)) {
                        toast.warning('请先连接云盘');
                        return;
                      }
                      if (hasUnsavedStorageCreds) {
                        toast.warning(
                          '请先保存云盘设置',
                          '保存后即可选择目录。',
                        );
                        return;
                      }
                      const initialRef =
                        options?.initialRef ??
                        (fieldPath in config
                          ? String(config[fieldPath as RouteFieldKey] ?? '')
                          : '');
                      const onSelect =
                        options?.onSelected ??
                        ((ref: string) => {
                          if (fieldPath in config) {
                            setConfig((prev) =>
                              prev ? { ...prev, [fieldPath as RouteFieldKey]: ref } : prev,
                            );
                          }
                        });
                      setPickerTarget({ initialRef, label, onSelect });
                    }) satisfies PickDirHandler}
                  />
                </Panel>

                {onNavigate ? (
                  <div className="settings-grid-2" data-testid="settings-pro-links">
                    <Panel title="刮削与媒体输出">
                      <p className="t-meta u-m-0">
                        多源刮削优先级、字段级融合、AI 翻译、封面/NFO/水印与 OpenAPI 已独立为「刮削中心」。
                      </p>
                      <InlineRow gap="2" wrap>
                        <Button
                          size="sm"
                          variant="primary"
                          onClick={() => onNavigate('scraper', 'sources')}
                        >
                          <Radar size={14} aria-hidden="true" />
                          前往刮削中心
                          <ArrowRight size={13} aria-hidden="true" />
                        </Button>
                        <Button
                          size="sm"
                          onClick={() => onNavigate('scraper', 'media')}
                        >
                          输出与水印
                        </Button>
                      </InlineRow>
                    </Panel>
                    <Panel title="整理计划与洗版策略">
                      <p className="t-meta u-m-0">
                        定时调度与风控已并入「整理中心」，智能洗版策略与缺失补齐请前往「补齐与洗版」。
                      </p>
                      <InlineRow gap="2" wrap>
                        <Button
                          size="sm"
                          variant="primary"
                          onClick={() => onNavigate('maintenance', 'replacement')}
                        >
                          <ShieldCheck size={14} aria-hidden="true" />
                          补齐与洗版
                          <ArrowRight size={13} aria-hidden="true" />
                        </Button>
                        <Button
                          size="sm"
                          onClick={() => onNavigate('organize', 'schedule')}
                        >
                          <Zap size={14} aria-hidden="true" />
                          整理计划
                        </Button>
                      </InlineRow>
                    </Panel>
                  </div>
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

          <section
            id="sec-emby"
            className="settings-section-anchor"
            aria-label="通知与 Emby"
            hidden={activeAnchor !== 'sec-emby'}
          >
            {config ? (
              <>
                <div className="settings-grid-2">
                  <Panel>
                    <EmbyServerSection
                      config={config}
                      embyApiKeyInput={secrets.embyApiKey}
                      onChange={setConfig}
                      onEmbyApiKeyChange={(embyApiKey) =>
                        setSecrets((s) => ({ ...s, embyApiKey }))
                      }
                    />
                    <Divider />
                    <details className="setup-fold">
                      <summary>Emby 目录对应关系</summary>
                      <EmbyMappingsSection config={config} onChange={setConfig} />
                    </details>
                  </Panel>
                  <Panel>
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
                  <Panel>
                    <NotifyTelegramSection
                      config={config}
                      telegramBotTokenInput={secrets.telegramBotToken}
                      onChange={setConfig}
                      onTelegramBotTokenChange={(telegramBotToken) =>
                        setSecrets((s) => ({ ...s, telegramBotToken }))
                      }
                    />
                  </Panel>
                  <Panel>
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

          <section
            id="sec-appearance"
            hidden={activeAnchor !== 'sec-appearance'}
            className="settings-section-anchor"
            aria-label="主题与外观"
          >
            <Panel>
              <AppearanceSection controller={appearance} />
            </Panel>
          </section>

          <section
            id="sec-system"
            className="settings-section-anchor"
            aria-label="账号与版本"
            hidden={activeAnchor !== 'sec-system'}
          >
            <div className="settings-grid-2">
              <Panel>
                <SecuritySection
                  username={username}
                  defaultPassword={defaultPassword}
                  defaultCredentials={defaultCredentials}
                  onRefreshAll={onRefreshAll}
                />
              </Panel>
              <Panel>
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
        </div>
      </div>

      {isDirty ? (
        <div className="kk-dirty-bar" role="region" aria-label="未保存更改">
          <span className="kk-dirty-bar-text">有未保存更改</span>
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
              data-testid="settings-save"
              onClick={() => void handleSaveConfig()}
            >
              <Save size={14} aria-hidden="true" />
              保存设置
            </Button>
          </div>
        </div>
      ) : null}

      {config ? (
        <DirPickerDialog
          open={pickerTarget !== null}
          title={pickerTarget ? `选择${pickerTarget.label}` : '选择目录'}
          initialRef={pickerTarget ? pickerTarget.initialRef : ''}
          backend={config.backend}
          onClose={() => setPickerTarget(null)}
          onSelect={(ref) => {
            if (!pickerTarget) return;
            pickerTarget.onSelect(ref);
            setPickerTarget(null);
          }}
        />
      ) : null}
    </div>
  );
}
