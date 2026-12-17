import { useEffect, useState } from 'react';
import { PageHeader, SectionTabs, Segmented } from '../components/ui';
import type { MaintenanceTabId, NavPage } from '../types/api';
import { BackfillView } from './library/BackfillView';
import { DeadlinksTab } from './governance/DeadlinksTab';
import { DuplicatesTab } from './governance/DuplicatesTab';
import { EmbyTab } from './governance/EmbyTab';
import { ReplacementTab } from './governance/ReplacementTab';
import { RewashTab } from './governance/RewashTab';
import '../styles/pro-media.css';
import '../styles/stitch-media-sandbox.css';
import '../styles/stitch-ingest.css';

export type GovernanceSubRoute = MaintenanceTabId;
type CleanupSubTab = 'duplicates' | 'deadlinks';

export interface GovernancePageProps {
  activeTab?: MaintenanceTabId;
  subRoute?: GovernanceSubRoute;
  onTabChange?: (tab: MaintenanceTabId) => void;
  counts?: {
    dupCount?: number;
    deadlinkCount?: number;
    embyPendingCount?: number;
  };
  onNavigate?: (page: NavPage, subTab?: string) => void;
  onOpenLibraryMissing?: (kind: string) => void;
  onCountsChange?: (counts: {
    dupCount?: number;
    deadlinkCount?: number;
    embyPendingCount?: number;
  }) => void;
  onRefreshAll?: () => Promise<void>;
}

export function GovernancePage({
  activeTab,
  subRoute,
  onTabChange,
  counts,
  onNavigate,
  onOpenLibraryMissing,
  onCountsChange,
}: GovernancePageProps) {
  const [localTab, setLocalTab] = useState<MaintenanceTabId>(
    activeTab ?? subRoute ?? 'backfill',
  );
  const [cleanupTab, setCleanupTab] = useState<CleanupSubTab>('duplicates');
  const currentTab: MaintenanceTabId = activeTab ?? subRoute ?? localTab;

  useEffect(() => {
    if (activeTab) setLocalTab(activeTab);
    else if (subRoute) setLocalTab(subRoute);
  }, [activeTab, subRoute]);

  const handleTabChange = (next: MaintenanceTabId) => {
    setLocalTab(next);
    if (onTabChange) onTabChange(next);
    else onNavigate?.('maintenance', next);
  };

  const cleanupBadge = (counts?.dupCount ?? 0) + (counts?.deadlinkCount ?? 0);

  return (
    <div className="stack" data-testid="governance-page">
      <PageHeader
        title="补齐与洗版"
        meta="Pro 资源补齐、智能洗版与媒体库维护闭环"
      />
      <SectionTabs<MaintenanceTabId>
        id="maintenance"
        label="补齐与洗版标签"
        active={currentTab}
        onChange={handleTabChange}
        tabs={[
          { id: 'backfill', label: '缺失补齐' },
          { id: 'replacement', label: '智能洗版' },
          {
            id: 'cleanup',
            label: '重复与死链',
            badge: cleanupBadge > 0 ? cleanupBadge : undefined,
          },
          { id: 'rewash', label: '二次洗版' },
          { id: 'emby', label: 'Emby 同步', badge: counts?.embyPendingCount },
        ]}
      />

      {currentTab === 'backfill' ? (
        <section className="panel emby-library-panel" aria-label="缺失补齐">
          <BackfillView
            onOpenMissingKind={(kind) => {
              if (onOpenLibraryMissing) onOpenLibraryMissing(kind);
              else onNavigate?.('library', 'pro');
            }}
          />
        </section>
      ) : null}

      {currentTab === 'replacement' ? (
        <ReplacementTab onNavigate={onNavigate} />
      ) : null}

      {currentTab === 'cleanup' ? (
        <div className="stack" data-testid="maintenance-cleanup-tab">
          <div className="u-flex u-items-center u-justify-between u-gap-2 u-wrap">
            <Segmented<CleanupSubTab>
              ariaLabel="重复与死链子功能"
              value={cleanupTab}
              onChange={setCleanupTab}
              options={[
                {
                  value: 'duplicates',
                  label: (
                    <span className="u-inline-flex u-items-center u-gap-1">
                      重复影片
                      {(counts?.dupCount ?? 0) > 0 ? (
                        <span className="badge b-warn tnum">{counts?.dupCount}</span>
                      ) : null}
                    </span>
                  ),
                },
                {
                  value: 'deadlinks',
                  label: (
                    <span className="u-inline-flex u-items-center u-gap-1">
                      死链清理
                      {(counts?.deadlinkCount ?? 0) > 0 ? (
                        <span className="badge b-warn tnum">{counts?.deadlinkCount}</span>
                      ) : null}
                    </span>
                  ),
                },
              ]}
            />
          </div>
          {cleanupTab === 'duplicates' ? (
            <DuplicatesTab onCountChange={(dupCount) => onCountsChange?.({ dupCount })} />
          ) : (
            <DeadlinksTab
              onCountChange={(deadlinkCount) => onCountsChange?.({ deadlinkCount })}
            />
          )}
        </div>
      ) : null}

      {currentTab === 'rewash' ? <RewashTab /> : null}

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
