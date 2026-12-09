import { useCallback, useEffect, useRef, useState } from 'react';
import { RotateCcw, Save } from 'lucide-react';
import { DirPickerDialog } from '../components/DirPickerDialog';
import { useToast } from '../components/Toast';
import { UpdateSettings } from '../components/UpdateSettings';
import { Button, PageHeader, Panel, Skeleton } from '../components/ui';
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
import { AppearanceSection } from './settings/AppearanceSection';
import { Block, Divider } from './settings/fields';
import { EngineSection } from './settings/EngineSection';
import { MediaSection, parseCapturePercents } from './settings/MediaSection';
import { ScrapeSection } from './settings/ScrapeSection';
import { SecuritySection } from './settings/SecuritySection';
import { StorageSection, type RouteFieldKey } from './settings/StorageSection';

/** 内部 id 保持不变；'update' 与 'security' 共用「安全与更新」面板 */
const SETTINGS_TAB_IDS = [
  'storage',
  'metatube',
  'media',
  'engine',
  'security',
  'appearance',
  'update',
] as const;

export type SettingsTab = (typeof SETTINGS_TAB_IDS)[number];

const SETTINGS_NAV: ReadonlyArray<{ id: SettingsTab; label: string }> = [
  { id: 'storage', label: '存储与路径' },
  { id: 'metatube', label: '刮削源优先级' },
  { id: 'media', label: '封面 · STRM · AI' },
  { id: 'engine', label: '风控与调度' },
  { id: 'appearance', label: '外观与快捷键' },
  { id: 'security', label: '安全与更新' },
];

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

  const updateRef = useRef<HTMLDivElement>(null);

  useEffect(() => {
    setActiveTab(initialTab);
  }, [initialTab]);

  useEffect(() => {
    if (activeTab === 'update') {
      updateRef.current?.scrollIntoView({ block: 'start', behavior: 'smooth' });
    }
  }, [activeTab]);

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
  const navDots: Partial<Record<SettingsTab, boolean>> = {
    security: defaultPassword || hasUpdate,
  };

  const instanceVersion = versionInfo?.current?.version || 'dev';
  const shortCommit = versionInfo?.current?.short_commit;
  const instanceLabel = versionInfo?.in_docker ? 'Docker 容器' : '本地服务';

  const renderConfigPlaceholder = () => {
    if (loadingConfig) {
      return (
        <>
          <Skeleton style={{ height: '11.25rem' }} />
          <Skeleton style={{ height: '15rem' }} />
        </>
      );
    }
    return (
      <div className="opt-row">
        <span className="t-meta">配置尚未加载</span>
        <Button size="sm" onClick={() => void loadConfig()}>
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
      case 'appearance':
        return <AppearanceSection controller={appearance} />;
      case 'security':
      case 'update':
        return (
          <>
            <SecuritySection
              defaultPassword={defaultPassword}
              onRefreshAll={onRefreshAll}
            />
            <Divider />
            <div ref={updateRef} style={{ scrollMarginTop: '5rem' }}>
              <Block title="版本与更新">
                <UpdateSettings
                  versionInfo={versionInfo}
                  updateCheck={updateCheck}
                  liveUpdateState={liveUpdateState}
                  checking={checkingUpdate}
                  onCheck={onCheckUpdate}
                  onRefreshVersion={onRefreshAll}
                />
              </Block>
            </div>
          </>
        );
    }
  };

  const navKey: SettingsTab = activeTab === 'update' ? 'security' : activeTab;
  const navLabel =
    SETTINGS_NAV.find((item) => item.id === navKey)?.label ?? '设置';

  return (
    <div
      className="stack"
      data-testid="settings-page"
      style={isDirty ? { paddingBottom: '4.75rem' } : undefined}
    >
      <PageHeader
        title="设置"
        actions={
          <Button
            variant="primary"
            loading={saving}
            disabled={!config}
            data-testid="settings-save-header"
            onClick={() => void handleSaveConfig()}
          >
            <Save size={14} aria-hidden="true" />
            保存设置
          </Button>
        }
      />

      <div className="settings">
        <section className="panel">
          <nav
            className="panel-body"
            aria-label="设置导航"
            role="tablist"
            aria-orientation="vertical"
            style={{ padding: '0.75rem', gap: '0.125rem' }}
          >
            {SETTINGS_NAV.map((item) => (
              <button
                key={item.id}
                type="button"
                role="tab"
                id={`settings-tab-${item.id}`}
                aria-selected={navKey === item.id}
                aria-controls={`settings-panel-${item.id}`}
                className={`nav-item${navKey === item.id ? ' active' : ''}`}
                onClick={() => setActiveTab(item.id)}
              >
                <span className="nav-text">{item.label}</span>
                {navDots[item.id] ? (
                  <span className="nav-dot" aria-label="待处理" />
                ) : null}
              </button>
            ))}
            <div
              className="t-meta mono trunc"
              style={{ padding: '0.75rem 0.875rem 0.25rem', borderTop: '1px solid var(--line-soft)', marginTop: '0.5rem' }}
              title={instanceLabel}
            >
              {instanceLabel} · {instanceVersion}
              {shortCommit ? ` · ${shortCommit}` : ''}
            </div>
          </nav>
        </section>

        <div
          role="tabpanel"
          id={`settings-panel-${navKey}`}
          aria-labelledby={`settings-tab-${navKey}`}
          style={{ minWidth: 0 }}
        >
          <Panel title={navLabel}>{renderSection(activeTab)}</Panel>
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
