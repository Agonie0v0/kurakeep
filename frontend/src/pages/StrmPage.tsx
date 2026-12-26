import { useCallback, useEffect, useRef, useState } from 'react';
import { RotateCcw, Save } from 'lucide-react';
import { useToast } from '../components/Toast';
import {
  Badge,
  Button,
  FloatingSaveBar,
  PageHeader,
  Panel,
  SectionTabs,
  Skeleton,
} from '../components/ui';
import { api } from '../lib/api';
import { changedFields } from '../lib/changedFields';
import { notifyConfigUpdated, onConfigUpdated } from '../lib/configSync';
import { useDiagnostics } from '../lib/diagnostics';
import type {
  AppConfigPatch,
  NavPage,
  PublicAppConfig,
  PublicStrmConfig,
  RegisterDirtyGuard,
  StrmSyncProgress,
  StrmTabId,
  SystemStatus,
} from '../types/api';
import { StrmFilesTab } from './governance/StrmFilesTab';
import { StrmSyncTab } from './governance/StrmSyncTab';
import {
  DEFAULT_STRM_CONFIG,
  StrmSection,
  buildStrmDraftPatch,
  normalizeStrmConfig,
} from './settings/StrmSection';
import '../styles/settings-anchor.css';
import '../styles/stitch-media-sandbox.css';
import './settings/setup.css';

export interface StrmPageProps {
  activeTab: StrmTabId;
  onTabChange: (tab: StrmTabId) => void;
  status?: SystemStatus | null;
  liveStrmProgress?: StrmSyncProgress | null;
  onCancelRun?: () => Promise<void>;
  onNavigate: (page: NavPage, subTab?: string) => void;
  onRefreshAll: () => Promise<void>;
  registerDirtyGuard?: RegisterDirtyGuard;
}

function normalizeStrmAppConfig(rawCfg: PublicAppConfig): PublicAppConfig {
  return {
    ...rawCfg,
    strm: normalizeStrmConfig(rawCfg.strm ?? DEFAULT_STRM_CONFIG),
  };
}

function serializeStrmState(cfg: PublicAppConfig): string {
  return JSON.stringify(buildStrmDraftPatch(normalizeStrmConfig(cfg.strm)));
}

export function StrmPage({
  activeTab,
  onTabChange,
  status,
  liveStrmProgress,
  onCancelRun,
  onNavigate,
  onRefreshAll,
  registerDirtyGuard,
}: StrmPageProps) {
  const toast = useToast();
  const { refreshCached: refreshDiagnosticsCache } = useDiagnostics();

  const [config, setConfig] = useState<PublicAppConfig | null>(null);
  const [baselineConfig, setBaselineConfig] = useState<PublicAppConfig | null>(null);
  const [loadingConfig, setLoadingConfig] = useState(true);
  const [saving, setSaving] = useState(false);

  const applyConfigSnapshot = useCallback((rawCfg: PublicAppConfig) => {
    const normalized = normalizeStrmAppConfig(rawCfg);
    setConfig(normalized);
    setBaselineConfig(normalized);
  }, []);

  const loadConfig = useCallback(async () => {
    setLoadingConfig(true);
    try {
      applyConfigSnapshot(await api.getConfig());
    } catch (err) {
      toast.error(
        '读取 STRM 配置失败',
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

  const handleStrmSecretRotated = (nextStrm: PublicStrmConfig) => {
    const mergeSecretMeta = (
      prev: PublicAppConfig | null,
    ): PublicAppConfig | null => {
      if (!prev) return prev;
      return {
        ...prev,
        strm: {
          ...normalizeStrmConfig(prev.strm),
          sign_secret_set: nextStrm.sign_secret_set,
          sign_secret_masked: nextStrm.sign_secret_masked,
        },
      };
    };
    setConfig(mergeSecretMeta);
    setBaselineConfig(mergeSecretMeta);
    notifyConfigUpdated('strm-page');
    void refreshDiagnosticsCache();
  };

  const handleSave = async () => {
    if (!config || !baselineConfig || saving) return;
    const beforePatch = buildStrmDraftPatch(normalizeStrmConfig(baselineConfig.strm));
    const afterPatch = buildStrmDraftPatch(normalizeStrmConfig(config.strm));
    const strmDiff = changedFields(beforePatch, afterPatch);
    if (Object.keys(strmDiff).length === 0) {
      handleDiscard();
      return;
    }
    const patch: AppConfigPatch = { strm: strmDiff };
    setSaving(true);
    try {
      applyConfigSnapshot(await api.updateConfig(patch));
      notifyConfigUpdated('strm-page');
      await Promise.allSettled([onRefreshAll(), refreshDiagnosticsCache()]);
      toast.success('STRM 与 302 配置已保存');
    } catch (err) {
      toast.error(
        '保存 STRM 配置失败',
        err instanceof Error ? err.message : undefined,
      );
    } finally {
      setSaving(false);
    }
  };

  const isDirty = Boolean(
    config &&
      baselineConfig &&
      serializeStrmState(config) !== serializeStrmState(baselineConfig),
  );
  const isDirtyRef = useRef(isDirty);
  isDirtyRef.current = isDirty;
  const savingRef = useRef(saving);
  savingRef.current = saving;

  useEffect(() => {
    if (!registerDirtyGuard) return;
    return registerDirtyGuard('strm', () => isDirtyRef.current);
  }, [registerDirtyGuard]);

  useEffect(() => {
    return onConfigUpdated((source) => {
      if (source === 'strm-page' || isDirtyRef.current || savingRef.current) return;
      void loadConfig();
    });
  }, [loadConfig]);

  const isConfigTab = activeTab === 'config';
  const isFilesTab = activeTab === 'files';
  const showDirtyBar = isDirty && isConfigTab;
  const strmEnabled = Boolean(config?.strm?.enabled);

  return (
    <div
      className={`stack prism-view-glide${showDirtyBar ? ' is-dirty' : ''}`}
      data-testid="strm-page"
    >
      <PageHeader
        title="STRM 同步"
        views={
          <SectionTabs<StrmTabId>
            id="strm"
            label="STRM 功能切换"
            active={activeTab}
            onChange={onTabChange}
            tabs={[
              { id: 'sync', label: '同步与状态' },
              { id: 'files', label: '本地 STRM 管理' },
              {
                id: 'config',
                label: 'STRM 与 302 配置',
                dot: isDirty,
                dotTone: 'warn',
              },
            ]}
          />
        }
        actions={
          config ? (
            <Badge variant={strmEnabled ? 'ok' : 'neutral'}>
              {strmEnabled ? 'STRM 已启用' : 'STRM 未启用'}
            </Badge>
          ) : undefined
        }
      />

      {isConfigTab ? (
        <div className="prism-reading-shell" data-testid="strm-config-panel">
          {config ? (
            <Panel className="crystal-lens">
              <StrmSection
                config={config}
                onChange={setConfig}
                onNavigate={onNavigate}
                onStrmSecretRotated={handleStrmSecretRotated}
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
                <span className="t-meta">STRM 配置尚未加载</span>
                <Button size="sm" onClick={() => void loadConfig()}>
                  重新加载
                </Button>
              </div>
            </Panel>
          )}
        </div>
      ) : isFilesTab ? (
        <StrmFilesTab
          onNavigate={onNavigate}
          onOpenConfig={() => onTabChange('config')}
        />
      ) : (
        <StrmSyncTab
          config={config}
          onNavigate={onNavigate}
          onOpenConfig={() => onTabChange('config')}
          status={status}
          liveProgress={liveStrmProgress}
          onCancelRun={onCancelRun}
        />
      )}

      <FloatingSaveBar
        open={showDirtyBar}
        label="STRM 与 302 配置有未保存更改"
        ariaLabel="STRM 配置未保存更改"
      >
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
          data-testid="strm-config-save"
          onClick={() => void handleSave()}
        >
          <Save size={14} aria-hidden="true" />
          保存配置
        </Button>
      </FloatingSaveBar>
    </div>
  );
}

export default StrmPage;
