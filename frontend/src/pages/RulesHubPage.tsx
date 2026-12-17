import { useCallback, useEffect, useState } from 'react';
import { PageHeader, SectionTabs, Segmented } from '../components/ui';
import { resolveNavRoute } from '../components/Navigation';
import type { NavPage, RulesTabId, WordsConfig } from '../types/api';
import { BlacklistView } from './inbox/BlacklistView';
import { AliasesTab } from './rules/AliasesTab';
import { LearnTab } from './rules/LearnTab';
import { ReplayTab } from './rules/ReplayTab';
import { NamingRulesTab } from './sandbox/NamingRulesTab';
import { SandboxTestTab } from './sandbox/SandboxTestTab';

export interface RulesHubPageProps {
  activeTab?: RulesTabId;
  onTabChange?: (tab: RulesTabId) => void;
  draftWords?: WordsConfig | null;
  onWordsDraftChange?: (words: WordsConfig | null) => void;
  counts?: {
    learnCount?: number;
  };
  onLearnCountChange?: (count: number) => void;
  onNavigate?: (page: NavPage, subTab?: string) => void;
}

type LearningSubView = 'learn' | 'aliases';

export function RulesHubPage({
  activeTab,
  onTabChange,
  draftWords: externalDraftWords,
  onWordsDraftChange,
  counts,
  onLearnCountChange,
  onNavigate,
}: RulesHubPageProps) {
  const [localTab, setLocalTab] = useState<RulesTabId>(activeTab ?? 'sandbox');
  const [localDraftWords, setLocalDraftWords] = useState<WordsConfig | null>(null);
  const [localLearnCount, setLocalLearnCount] = useState<number>(
    counts?.learnCount ?? 0,
  );
  const [learningView, setLearningView] = useState<LearningSubView>('learn');

  const currentTab: RulesTabId = activeTab ?? localTab;
  const draftWords =
    externalDraftWords !== undefined ? externalDraftWords : localDraftWords;
  const handleWordsDraftChange = onWordsDraftChange ?? setLocalDraftWords;
  const learnCount = counts?.learnCount ?? localLearnCount;

  useEffect(() => {
    if (activeTab) setLocalTab(activeTab);
  }, [activeTab]);

  const handleTabChange = useCallback(
    (next: RulesTabId) => {
      setLocalTab(next);
      if (onTabChange) onTabChange(next);
      else onNavigate?.('rules', next);
    },
    [onNavigate, onTabChange],
  );

  const handleLearnCountChange = useCallback(
    (count: number) => {
      setLocalLearnCount(count);
      onLearnCountChange?.(count);
    },
    [onLearnCountChange],
  );

  const handleInnerNavigate = useCallback(
    (page: NavPage, subTab?: string) => {
      const resolved = resolveNavRoute(page, subTab);
      if (resolved.page === 'rules') {
        const nextTab = (resolved.tab as RulesTabId) ?? 'sandbox';
        if (nextTab === 'learning' && subTab?.toLowerCase() === 'aliases') {
          setLearningView('aliases');
        } else if (nextTab === 'learning' && subTab?.toLowerCase() === 'learn') {
          setLearningView('learn');
        }
        handleTabChange(nextTab);
        return;
      }
      onNavigate?.(page, subTab);
    },
    [handleTabChange, onNavigate],
  );

  return (
    <div className="stack" data-testid="rules-hub-page">
      <PageHeader
        title="规则与测试"
        meta="文件名解析沙盒、命名模板与去噪词表、学习建议与别名映射、来源黑名单及历史队列回放"
      />
      <SectionTabs<RulesTabId>
        id="rules"
        label="规则与测试"
        active={currentTab}
        onChange={handleTabChange}
        tabs={[
          { id: 'sandbox', label: '编号测试' },
          { id: 'words', label: '识别词与命名' },
          { id: 'learning', label: '别名学习', badge: learnCount },
          { id: 'blacklist', label: '黑名单' },
          { id: 'replay', label: '队列回放' },
        ]}
      />

      {currentTab === 'sandbox' ? <SandboxTestTab /> : null}

      {currentTab === 'words' ? (
        <div className="stack" data-testid="rules-words-page">
          <NamingRulesTab
            draftWords={draftWords}
            onWordsDraftChange={handleWordsDraftChange}
            onNavigate={handleInnerNavigate}
          />
        </div>
      ) : null}

      {currentTab === 'learning' ? (
        <div className="stack" data-testid="learning-page">
          <div className="u-flex u-items-center u-between u-gap-2 u-wrap">
            <Segmented<LearningSubView>
              ariaLabel="别名学习视图"
              value={learningView}
              onChange={setLearningView}
              options={[
                {
                  value: 'learn',
                  label: learnCount > 0 ? `学习建议 (${learnCount})` : '学习建议',
                },
                { value: 'aliases', label: '标题别名' },
              ]}
            />
          </div>
          {learningView === 'learn' ? (
            <LearnTab onCountChange={handleLearnCountChange} />
          ) : (
            <AliasesTab />
          )}
        </div>
      ) : null}

      {currentTab === 'blacklist' ? <BlacklistView embedded /> : null}

      {currentTab === 'replay' ? (
        <ReplayTab draftWords={draftWords} onNavigate={handleInnerNavigate} />
      ) : null}
    </div>
  );
}

export default RulesHubPage;
