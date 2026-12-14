import { useEffect, useState } from 'react';
import { PageHeader, SectionTabs } from '../components/ui';
import { useDiagnostics } from '../lib/diagnostics';
import type { HealthTabId, NavPage } from '../types/api';
import { BackupPanel } from './ops/BackupPanel';
import { HealthCheckTab } from './ops/HealthCheckTab';

export interface HealthBackupPageProps {
  activeTab?: HealthTabId;
  onTabChange?: (tab: HealthTabId) => void;
  counts?: {
    hasError?: boolean;
  };
  onNavigate?: (page: NavPage, subTab?: string) => void;
  onRefreshAll?: () => Promise<void>;
  autoDiagnose?: boolean;
  onAutoDiagnoseHandled?: () => void;
}

export function HealthBackupPage({
  activeTab,
  onTabChange,
  counts,
  onNavigate,
  onRefreshAll,
  autoDiagnose = false,
  onAutoDiagnoseHandled,
}: HealthBackupPageProps) {
  const { diagnostics } = useDiagnostics();
  const [localTab, setLocalTab] = useState<HealthTabId>(activeTab ?? 'health');
  const currentTab: HealthTabId = activeTab ?? localTab;

  const hasDiagIssue = Boolean(
    diagnostics &&
      diagnostics.checked_at > 0 &&
      (!diagnostics.storage.ok ||
        !diagnostics.ffmpeg.ok ||
        (diagnostics.emby?.enabled && diagnostics.emby.configured && !diagnostics.emby.ok) ||
        (diagnostics.tpdb?.enabled && diagnostics.tpdb.configured && !diagnostics.tpdb.ok)),
  );

  useEffect(() => {
    if (activeTab) setLocalTab(activeTab);
  }, [activeTab]);

  const handleTabChange = (next: HealthTabId) => {
    setLocalTab(next);
    if (onTabChange) onTabChange(next);
    else onNavigate?.('health', next);
  };

  return (
    <div className="stack" data-testid="health-page">
      <PageHeader title="体检与备份" />
      <SectionTabs<HealthTabId>
        id="health"
        label="体检与备份标签"
        active={currentTab}
        onChange={handleTabChange}
        tabs={[
          {
            id: 'health',
            label: '全链路体检',
            dot: Boolean(counts?.hasError || hasDiagIssue),
            dotTone: 'danger',
          },
          { id: 'backup', label: '备份与配置迁移' },
        ]}
      />
      {currentTab === 'health' ? (
        <HealthCheckTab
          onNavigate={onNavigate}
          autoDiagnose={autoDiagnose}
          onAutoDiagnoseHandled={onAutoDiagnoseHandled}
        />
      ) : (
        <BackupPanel embedded onRefreshAll={onRefreshAll} />
      )}
    </div>
  );
}

export default HealthBackupPage;
