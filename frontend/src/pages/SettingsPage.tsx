import { useCallback, useEffect, useState } from 'react';
import {
  ArrowUpCircle,
  Gauge,
  HardDrive,
  KeyRound,
  Palette,
  RotateCcw,
  Save,
  Server,
  Sparkles,
} from 'lucide-react';
import { AppearanceSettings } from '../components/AppearanceSettings';
import { DirPickerDialog } from '../components/DirPickerDialog';
import { useToast } from '../components/Toast';
import { UpdateSettings } from '../components/UpdateSettings';
import { WorkspaceTabs } from '../components/WorkspaceTabs';
import { Button, Skeleton } from '../components/ui';
import { api } from '../lib/api';
import type { AppearanceController } from '../lib/theme';
import type {
  AppConfigPatch,
  NavPage,
  PublicAppConfig,
  SystemStatus,
  SystemVersionInfo,
  UpdateCheckResponse,
  UpdateState,
} from '../types/api';
import { EngineSection } from './settings/EngineSection';
import { MediaSection, parseCapturePercents } from './settings/MediaSection';
import { ScrapeSection } from './settings/ScrapeSection';
import { SecuritySection } from './settings/SecuritySection';
import { StorageSection, type RouteFieldKey } from './settings/StorageSection';

const SETTINGS_TABS = [
  ['storage', '存储', HardDrive],
  ['metatube', '刮削', Server],
  ['media', '封面与 AI', Sparkles],
  ['engine', '风控', Gauge],
  ['security', '安全', KeyRound],
  ['appearance', '外观', Palette],
  ['update', '更新', ArrowUpCircle],
] as const;

export type SettingsTab = (typeof SETTINGS_TABS)[number][0];

export interface SettingsPageProps {
  initialTab?: SettingsTab;
  appearance: AppearanceController;
  status: SystemStatus | null;
  versionInfo: SystemVersionInfo | null;
  updateCheck: UpdateCheckResponse | null;
  liveUpdateState: UpdateState | null;
  checkingUpdate: boolean;
  onCheckUpdate: (force: boolean) => Promise<void>;
  onRefreshAll: () => Promise<void>;
  onNavigate?: (page: NavPage, subTab?: string) => void;
  defaultPassword?: boolean;
}

function serializeSnapshot(
  cfg: PublicAppConfig,
  cd2Token: string,
  cookies115: string,
  metatubeToken: string,
  aiApiKey: string,
  capturePercentsRaw: string,
): string {
  return JSON.stringify({
    cfg,
    cd2Token,
    cookies115,
    metatubeToken,
    aiApiKey,
    capturePercentsRaw,
  });
}

export function SettingsPage({
  initialTab = 'storage',
  appearance,
  status,
  versionInfo,
  updateCheck,
  liveUpdateState,
  checkingUpdate,
  onCheckUpdate,
  onRefreshAll,
  onNavigate,
  defaultPassword = false,
}: SettingsPageProps) {
  const toast = useToast();
  const [activeTab, setActiveTab] = useState<SettingsTab>(initialTab);
  const [config, setConfig] = useState<PublicAppConfig | null>(null);
  const [baselineConfig, setBaselineConfig] = useState<PublicAppConfig | null>(
    null,
  );
  const [baselinePercents, setBaselinePercents] = useState('15, 30, 50');
  const [loadingConfig, setLoadingConfig] = useState(true);
  const [saving, setSaving] = useState(false);

  const [cd2TokenInput, setCd2TokenInput] = useState('');
  const [cookies115Input, setCookies115Input] = useState('');
  const [metatubeTokenInput, setMetatubeTokenInput] = useState('');
  const [aiApiKeyInput, setAiApiKeyInput] = useState('');
  const [capturePercentsText, setCapturePercentsText] = useState('15, 30, 50');

  const [pickerTarget, setPickerTarget] = useState<{
    key: RouteFieldKey;
    label: string;
  } | null>(null);

  useEffect(() => {
    setActiveTab(initialTab);
  }, [initialTab]);

  const applyConfigSnapshot = useCallback((cfg: PublicAppConfig) => {
    const percents = cfg.cover?.capture_percents?.length
      ? cfg.cover.capture_percents.join(', ')
      : '15, 30, 50';
    setConfig(cfg);
    setBaselineConfig(cfg);
    setBaselinePercents(percents);
    setCapturePercentsText(percents);
    setCd2TokenInput('');
    setCookies115Input('');
    setMetatubeTokenInput('');
    setAiApiKeyInput('');
  }, []);

  const loadConfig = useCallback(async () => {
    setLoadingConfig(true);
    try {
      applyConfigSnapshot(await api.getConfig());
    } catch (err) {
      toast.error(
        '加载系统配置失败',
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

  const handleSaveConfig = async () => {
    if (!config) return;
    setSaving(true);
    const patch: AppConfigPatch = {
      backend: config.backend,
      cd2_address: config.cd2_address,
      mixed_inbox: config.mixed_inbox,
      jav_inbox: config.jav_inbox,
      cn_inbox: config.cn_inbox,
      jav_library: config.jav_library,
      cn_library: config.cn_library,
      metatube: {
        enabled: config.metatube.enabled,
        base_url: config.metatube.base_url,
        timeout_sec: config.metatube.timeout_sec,
        translate_title: config.metatube.translate_title,
        translate_target: config.metatube.translate_target,
        provider_priority: config.metatube.provider_priority,
        on_scrape_fail: config.metatube.on_scrape_fail,
      },
      engine: config.engine,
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
    if (cd2TokenInput.trim()) patch.cd2_token = cd2TokenInput.trim();
    if (cookies115Input.trim()) patch.cookies_115 = cookies115Input.trim();
    if (metatubeTokenInput.trim() && patch.metatube) {
      patch.metatube.token = metatubeTokenInput.trim();
    }
    if (aiApiKeyInput.trim() && patch.ai) {
      patch.ai.api_key = aiApiKeyInput.trim();
    }

    try {
      applyConfigSnapshot(await api.updateConfig(patch));
      await onRefreshAll();
      toast.success('系统设置已保存');
    } catch (err) {
      toast.error('保存设置失败', err instanceof Error ? err.message : undefined);
    } finally {
      setSaving(false);
    }
  };

  const isDirty = Boolean(
    config &&
      baselineConfig &&
      serializeSnapshot(
        config,
        cd2TokenInput,
        cookies115Input,
        metatubeTokenInput,
        aiApiKeyInput,
        capturePercentsText,
      ) !== serializeSnapshot(baselineConfig, '', '', '', '', baselinePercents),
  );

  const hasUpdate = Boolean(updateCheck?.update_available);
  const navDots: Partial<Record<SettingsTab, boolean>> | undefined =
    defaultPassword || hasUpdate
      ? {
          ...(defaultPassword ? { security: true } : {}),
          ...(hasUpdate ? { update: true } : {}),
        }
      : undefined;

  const instanceVersion = versionInfo?.current?.version || 'dev';
  const shortCommit = versionInfo?.current?.short_commit;
  const instanceLabel = versionInfo?.in_docker ? 'Docker 容器' : '本地服务';

  const renderConfigPlaceholder = () => {
    if (loadingConfig) {
      return (
        <div className="kk-stack">
          <Skeleton style={{ height: '11.25rem' }} />
          <Skeleton style={{ height: '15rem' }} />
        </div>
      );
    }
    return (
      <div className="kk-card kk-section-body kk-bar">
        <span className="kk-bar-meta">配置尚未加载</span>
        <Button size="xs" variant="secondary" onClick={() => void loadConfig()}>
          重新加载
        </Button>
      </div>
    );
  };

  const renderSection = (tab: SettingsTab) => {
    switch (tab) {
      case 'storage':
        return config ? (
          <StorageSection
            config={config}
            status={status}
            cd2TokenInput={cd2TokenInput}
            cookies115Input={cookies115Input}
            onChange={setConfig}
            onCd2TokenChange={setCd2TokenInput}
            onCookies115Change={setCookies115Input}
            onPickDir={(key, label) => setPickerTarget({ key, label })}
            onNavigate={onNavigate}
          />
        ) : (
          renderConfigPlaceholder()
        );
      case 'metatube':
        return config ? (
          <ScrapeSection
            config={config}
            metatubeTokenInput={metatubeTokenInput}
            onChange={setConfig}
            onTokenChange={setMetatubeTokenInput}
          />
        ) : (
          renderConfigPlaceholder()
        );
      case 'media':
        return config ? (
          <MediaSection
            config={config}
            capturePercentsText={capturePercentsText}
            aiApiKeyInput={aiApiKeyInput}
            ffmpegAvailable={Boolean(versionInfo?.ffmpeg_available)}
            onChange={setConfig}
            onCapturePercentsChange={setCapturePercentsText}
            onAiApiKeyChange={setAiApiKeyInput}
          />
        ) : (
          renderConfigPlaceholder()
        );
      case 'engine':
        return config ? (
          <EngineSection config={config} onChange={setConfig} />
        ) : (
          renderConfigPlaceholder()
        );
      case 'security':
        return (
          <SecuritySection
            defaultPassword={defaultPassword}
            onRefreshAll={onRefreshAll}
          />
        );
      case 'appearance':
        return <AppearanceSettings controller={appearance} />;
      case 'update':
        return (
          <UpdateSettings
            versionInfo={versionInfo}
            updateCheck={updateCheck}
            liveUpdateState={liveUpdateState}
            checking={checkingUpdate}
            onCheck={onCheckUpdate}
            onRefreshVersion={onRefreshAll}
          />
        );
    }
  };

  return (
    <div className="settings-workspace">
      <aside className="settings-nav-rail" aria-label="设置导航">
        <div className="settings-nav-head">
          <strong>系统设置</strong>
        </div>

        <WorkspaceTabs
          id="settings"
          label="设置分类"
          orientation="vertical"
          tabs={SETTINGS_TABS}
          active={activeTab}
          change={setActiveTab}
          dots={navDots}
        />

        <div className="settings-nav-foot">
          <div className="settings-nav-status">
            <span className="settings-nav-status-dot" aria-hidden="true" />
            <span>{instanceLabel}</span>
          </div>
          <div className="settings-nav-meta kk-mono kk-truncate">
            {instanceVersion}
            {shortCommit ? ` · ${shortCommit}` : ''}
          </div>
        </div>
      </aside>

      <section
        className="view settings-panel-host"
        role="tabpanel"
        id={`settings-panel-${activeTab}`}
        aria-labelledby={`settings-tab-${activeTab}`}
        style={isDirty ? { paddingBottom: '4.75rem' } : undefined}
      >
        {renderSection(activeTab)}
      </section>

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
              还原
            </Button>
            <Button
              size="sm"
              variant="primary"
              loading={saving}
              data-testid="settings-save"
              onClick={() => void handleSaveConfig()}
            >
              <Save size={14} aria-hidden="true" />
              保存
            </Button>
          </div>
        </div>
      ) : null}

      {config ? (
        <DirPickerDialog
          open={pickerTarget !== null}
          title={pickerTarget ? `选择${pickerTarget.label}` : '选择目录'}
          initialRef={pickerTarget ? config[pickerTarget.key] : ''}
          backend={config.backend}
          onClose={() => setPickerTarget(null)}
          onSelect={(ref) => {
            if (!pickerTarget) return;
            setConfig({ ...config, [pickerTarget.key]: ref });
          }}
        />
      ) : null}
    </div>
  );
}
