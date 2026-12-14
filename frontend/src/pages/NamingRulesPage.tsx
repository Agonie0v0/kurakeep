import { useEffect, useState } from 'react';
import { PageHeader, SectionTabs } from '../components/ui';
import type { NamingTabId, NavPage, WordsConfig } from '../types/api';
import { BlacklistView } from './inbox/BlacklistView';
import { NamingRulesTab } from './sandbox/NamingRulesTab';

export interface NamingRulesPageProps {
  activeTab?: NamingTabId;
  draftWords?: WordsConfig | null;
  onWordsDraftChange?: (words: WordsConfig | null) => void;
  onTabChange?: (tab: NamingTabId) => void;
  onNavigate?: (page: NavPage, subTab?: string) => void;
}

export function NamingRulesPage({
  activeTab,
  draftWords,
  onWordsDraftChange,
  onTabChange,
  onNavigate,
}: NamingRulesPageProps) {
  const [localTab, setLocalTab] = useState<NamingTabId>(activeTab ?? 'words');
  const currentTab: NamingTabId = activeTab ?? localTab;

  useEffect(() => {
    if (activeTab) setLocalTab(activeTab);
  }, [activeTab]);

  const handleTabChange = (next: NamingTabId) => {
    setLocalTab(next);
    if (onTabChange) onTabChange(next);
    else onNavigate?.('naming', next);
  };

  return (
    <div className="stack" data-testid="naming-page">
      <PageHeader title="命名规则" />
      <SectionTabs<NamingTabId>
        id="naming"
        label="命名规则标签"
        active={currentTab}
        onChange={handleTabChange}
        tabs={[
          { id: 'words', label: '模板与词表' },
          { id: 'blacklist', label: '来源黑名单' },
        ]}
      />
      {currentTab === 'words' ? (
        <div className="stack" data-testid="rules-words-page">
          <NamingRulesTab
            draftWords={draftWords}
            onWordsDraftChange={onWordsDraftChange}
            onNavigate={onNavigate}
          />
        </div>
      ) : (
        <BlacklistView embedded />
      )}
    </div>
  );
}

export default NamingRulesPage;
