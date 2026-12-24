import { useEffect, useState } from 'react';
import { Button, PageHeader, SectionTabs, Segmented } from '../components/ui';
import { formatNavHash } from '../components/Navigation';
import type {
  CleanupTabId,
  GovernanceTabId,
  MaintenanceTabId,
  NavPage,
  RegisterDirtyGuard,
} from '../types/api';
import { BackfillView } from './library/BackfillView';
import { DeadlinksTab } from './governance/DeadlinksTab';
import { DuplicatesTab } from './governance/DuplicatesTab';
import { EmbyTab } from './governance/EmbyTab';
import { ReplacementTab } from './governance/ReplacementTab';
import { RewashTab } from './governance/RewashTab';
import '../styles/media-library.css';
import '../styles/settings-anchor.css';
import '../styles/stitch-media-sandbox.css';
import '../styles/stitch-ingest.css';

export type GovernanceSubRoute = MaintenanceTabId | GovernanceTabId;
type CleanupSubTab = CleanupTabId;

export interface GovernancePageProps {
  activeTab?: MaintenanceTabId | GovernanceTabId;
  subRoute?: GovernanceSubRoute;
  initialCleanupTab?: CleanupSubTab;
  subTab?: string;
  onTabChange?: (tab: MaintenanceTabId) => void;
  registerDirtyGuard?: RegisterDirtyGuard;
  counts?: {
    dupCount?: number;
    deadlinkCount?: number;
    embyPendingCount?: number;
  };
  onNavigate?: (page: NavPage, subTab?: string) => void;
  onOpenLibraryMissing?: (
    kind: string,
    scope?: { rootId?: number; categoryId?: string },
  ) => void;
  onCountsChange?: (counts: {
    dupCount?: number;
    deadlinkCount?: number;
    embyPendingCount?: number;
  }) => void;
  onRefreshAll?: () => Promise<void>;
}

function resolveMaintenanceTab(
  tab?: MaintenanceTabId | GovernanceTabId,
): MaintenanceTabId | undefined {
  if (!tab) return undefined;
  if (tab === 'duplicates' || tab === 'deadlinks') return 'cleanup';
  return tab;
}

function resolveCleanupSubTab(
  activeTab?: MaintenanceTabId | GovernanceTabId,
  subRoute?: GovernanceSubRoute,
  initialCleanupTab?: CleanupSubTab,
  subTab?: string,
): CleanupSubTab | undefined {
  if (initialCleanupTab === 'duplicates' || initialCleanupTab === 'deadlinks') {
    return initialCleanupTab;
  }
  const cleanSub = (subTab || '').trim().toLowerCase();
  if (cleanSub === 'deadlinks' || cleanSub === 'duplicates') {
    return cleanSub;
  }
  if (activeTab === 'deadlinks' || subRoute === 'deadlinks') return 'deadlinks';
  if (activeTab === 'duplicates' || subRoute === 'duplicates') return 'duplicates';
  if (typeof window !== 'undefined') {
    const hash = window.location.hash.toLowerCase();
    if (hash.includes('deadlinks')) return 'deadlinks';
  }
  return undefined;
}

export function GovernancePage({
  activeTab,
  subRoute,
  initialCleanupTab,
  subTab,
  onTabChange,
  registerDirtyGuard,
  counts,
  onNavigate,
  onOpenLibraryMissing,
  onCountsChange,
}: GovernancePageProps) {
  const [localTab, setLocalTab] = useState<MaintenanceTabId>(
    () => resolveMaintenanceTab(activeTab ?? subRoute) ?? 'backfill',
  );
  const [cleanupTab, setCleanupTab] = useState<CleanupSubTab>(
    () =>
      resolveCleanupSubTab(activeTab, subRoute, initialCleanupTab, subTab) ??
      'duplicates',
  );
  const currentTab: MaintenanceTabId =
    resolveMaintenanceTab(activeTab ?? subRoute) ?? localTab;

  useEffect(() => {
    const mapped = resolveMaintenanceTab(activeTab ?? subRoute);
    if (mapped) setLocalTab(mapped);
    const nextCleanup = resolveCleanupSubTab(
      activeTab,
      subRoute,
      initialCleanupTab,
      subTab,
    );
    if (nextCleanup) setCleanupTab(nextCleanup);
  }, [activeTab, subRoute, initialCleanupTab, subTab]);

  useEffect(() => {
    const onHashChange = () => {
      const hash = window.location.hash.toLowerCase();
      if (hash.includes('deadlinks')) {
        setCleanupTab('deadlinks');
      } else if (hash.includes('duplicates')) {
        setCleanupTab('duplicates');
      }
    };
    window.addEventListener('hashchange', onHashChange);
    return () => window.removeEventListener('hashchange', onHashChange);
  }, []);

  const handleTabChange = (next: MaintenanceTabId) => {
    setLocalTab(next);
    if (onTabChange) onTabChange(next);
    else onNavigate?.('maintenance', next);
  };

  const handleCleanupTabChange = (nextCleanup: CleanupSubTab) => {
    setCleanupTab(nextCleanup);
    const subArg = nextCleanup === 'deadlinks' ? 'deadlinks' : 'cleanup:duplicates';
    if (onNavigate) {
      onNavigate('maintenance', subArg);
      return;
    }
    if (typeof window !== 'undefined') {
      window.history.replaceState(null, '', formatNavHash('maintenance', subArg));
    }
  };

  const cleanupBadge = (counts?.dupCount ?? 0) + (counts?.deadlinkCount ?? 0);

  return (
    <div className="stack prism-view-glide" data-testid="governance-page">
      <PageHeader
        title="媒体维护"
        actions={onNavigate && currentTab === 'emby' && (
          <Button size="sm" onClick={() => onNavigate('settings', 'streaming&sub=emby')}>
            Emby 连接设置
          </Button>
        )}
        views={
          <SectionTabs<MaintenanceTabId>
            id="maintenance"
            label="媒体维护标签"
            active={currentTab}
            onChange={handleTabChange}
            tabs={[
              { id: 'backfill', label: '缺失补齐' },
              { id: 'replacement', label: '画质升级' },
              {
                id: 'cleanup',
                label: '重复与死链',
                badge: cleanupBadge > 0 ? cleanupBadge : undefined,
              },
              { id: 'rewash', label: '批量重命名' },
              { id: 'emby', label: 'Emby 同步', badge: counts?.embyPendingCount },
            ]}
          />
        }
      />

      {currentTab === 'backfill' ? (
        <section className="panel crystal-lens emby-library-panel" aria-label="缺失补齐">
          <BackfillView
            onOpenMissingKind={(kind, scope) => {
              if (onOpenLibraryMissing) onOpenLibraryMissing(kind, scope);
              else onNavigate?.('library', 'posters');
            }}
          />
        </section>
      ) : null}

      {currentTab === 'replacement' ? (
        <ReplacementTab
          onNavigate={onNavigate}
          registerDirtyGuard={registerDirtyGuard}
        />
      ) : null}

      {currentTab === 'cleanup' ? (
        <div className="stack" data-testid="maintenance-cleanup-tab">
          <div className="u-flex u-items-center u-between u-gap-2 u-wrap">
            <Segmented<CleanupSubTab>
              ariaLabel="重复与死链子功能"
              className="prism-seg-glass"
              value={cleanupTab}
              onChange={handleCleanupTabChange}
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
