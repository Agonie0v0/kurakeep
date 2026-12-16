import { useEffect, useState } from 'react';
import { PageHeader, SectionTabs } from '../components/ui';
import type { GovernanceTabId, NavPage } from '../types/api';
import { DeadlinksTab } from './governance/DeadlinksTab';
import { DuplicatesTab } from './governance/DuplicatesTab';
import { EmbyTab } from './governance/EmbyTab';
import { ReplacementTab } from './governance/ReplacementTab';
import { RewashTab } from './governance/RewashTab';
import '../styles/stitch-media-sandbox.css';
import '../styles/stitch-ingest.css';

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
      <PageHeader title="媒体库维护" />
      <SectionTabs<GovernanceTabId>
        id="governance"
        label="媒体库维护标签"
        active={currentTab}
        onChange={handleTabChange}
        tabs={[
          { id: 'duplicates', label: '重复文件', badge: counts?.dupCount },
          { id: 'replacement', label: '智能洗版' },
          { id: 'rewash', label: '批量重命名' },
          { id: 'deadlinks', label: '失效文件', badge: counts?.deadlinkCount },
          { id: 'emby', label: 'Emby 同步', badge: counts?.embyPendingCount },
        ]}
      />
      {currentTab === 'duplicates' ? (
        <DuplicatesTab onCountChange={(dupCount) => onCountsChange?.({ dupCount })} />
      ) : null}
      {currentTab === 'replacement' ? (
        <ReplacementTab onNavigate={onNavigate} />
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
