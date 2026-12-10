import { useEffect, useState } from 'react';
import { PageHeader, SectionTabs } from '../components/ui';
import type { GovernanceTabId, NavPage } from '../types/api';
import { DeadlinksTab } from './governance/DeadlinksTab';
import { DuplicatesTab } from './governance/DuplicatesTab';
import { EmbyTab } from './governance/EmbyTab';
import { RewashTab } from './governance/RewashTab';

export type GovernanceSubRoute = GovernanceTabId;

export interface GovernancePageProps {
  activeTab?: GovernanceTabId;
  subRoute?: GovernanceSubRoute;
  onTabChange?: (tab: GovernanceTabId) => void;
  counts?: {
    dupCount?: number;
    deadlinkCount?: number;
    embyPendingCount?: number;
  };
  onNavigate?: (page: NavPage, subTab?: string) => void;
  onCountsChange?: (counts: {
    dupCount?: number;
    deadlinkCount?: number;
    embyPendingCount?: number;
  }) => void;
}

export function GovernancePage({
  activeTab,
  subRoute,
  onTabChange,
  counts,
  onNavigate,
  onCountsChange,
}: GovernancePageProps) {
  const [localTab, setLocalTab] = useState<GovernanceTabId>(
    activeTab ?? subRoute ?? 'duplicates',
  );
  const currentTab: GovernanceTabId = activeTab ?? subRoute ?? localTab;

  useEffect(() => {
    if (activeTab) setLocalTab(activeTab);
    else if (subRoute) setLocalTab(subRoute);
  }, [activeTab, subRoute]);

  const handleTabChange = (next: GovernanceTabId) => {
    setLocalTab(next);
    if (onTabChange) onTabChange(next);
    else onNavigate?.('governance', next);
  };

  return (
    <div className="stack" data-testid="governance-page">
      <PageHeader
        title="治理"
        meta="指纹查重、存量回洗、死链巡检与 Emby 入库验收"
      />
      <SectionTabs<GovernanceTabId>
        id="governance"
        label="媒体库治理标签"
        active={currentTab}
        onChange={handleTabChange}
        tabs={[
          { id: 'duplicates', label: '重复检测', badge: counts?.dupCount },
          { id: 'rewash', label: '存量库回洗' },
          { id: 'deadlinks', label: '死链巡检', badge: counts?.deadlinkCount },
          { id: 'emby', label: 'Emby 入库验收', badge: counts?.embyPendingCount },
        ]}
      />
      {currentTab === 'duplicates' ? (
        <DuplicatesTab onCountChange={(dupCount) => onCountsChange?.({ dupCount })} />
      ) : null}
      {currentTab === 'rewash' ? <RewashTab /> : null}
      {currentTab === 'deadlinks' ? (
        <DeadlinksTab
          onCountChange={(deadlinkCount) => onCountsChange?.({ deadlinkCount })}
        />
      ) : null}
      {currentTab === 'emby' ? (
        <EmbyTab
          onNavigate={onNavigate}
          onCountChange={(embyPendingCount) => onCountsChange?.({ embyPendingCount })}
        />
      ) : null}
    </div>
  );
}

export default GovernancePage;
