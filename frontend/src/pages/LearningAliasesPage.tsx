import { useCallback, useEffect, useState } from 'react';
import { PageHeader, SectionTabs } from '../components/ui';
import type { LearningTabId, NavPage } from '../types/api';
import { AliasesTab } from './rules/AliasesTab';
import { LearnTab } from './rules/LearnTab';

export interface LearningAliasesPageProps {
  activeTab?: LearningTabId;
  onTabChange?: (tab: LearningTabId) => void;
  counts?: {
    learnCount?: number;
  };
  onLearnCountChange?: (count: number) => void;
  onNavigate?: (page: NavPage, subTab?: string) => void;
}

export function LearningAliasesPage({
  activeTab,
  onTabChange,
  counts,
  onLearnCountChange,
  onNavigate,
}: LearningAliasesPageProps) {
  const [localTab, setLocalTab] = useState<LearningTabId>(activeTab ?? 'learn');
  const [localLearnCount, setLocalLearnCount] = useState(
    counts?.learnCount ?? 0,
  );
  const currentTab: LearningTabId = activeTab ?? localTab;

  useEffect(() => {
    if (activeTab) setLocalTab(activeTab);
  }, [activeTab]);

  const handleTabChange = (next: LearningTabId) => {
    setLocalTab(next);
    if (onTabChange) onTabChange(next);
    else onNavigate?.('learning', next);
  };

  const handleLearnCountChange = useCallback(
    (count: number) => {
      setLocalLearnCount(count);
      onLearnCountChange?.(count);
    },
    [onLearnCountChange],
  );

  const learnCount = counts?.learnCount ?? localLearnCount;

  return (
    <div className="stack" data-testid="learning-page">
      <PageHeader title="学习与别名" />
      <SectionTabs<LearningTabId>
        id="learning"
        label="学习与别名标签"
        active={currentTab}
        onChange={handleTabChange}
        tabs={[
          { id: 'learn', label: '学习建议', badge: learnCount },
          { id: 'aliases', label: '别名映射' },
        ]}
      />
      {currentTab === 'learn' ? (
        <LearnTab onCountChange={handleLearnCountChange} />
      ) : (
        <AliasesTab />
      )}
    </div>
  );
}

export default LearningAliasesPage;
