import { useCallback, useEffect, useRef, useState } from 'react';
import { PageHeader, SectionTabs, Segmented } from '../components/ui';
import { formatNavHash, resolveNavRoute } from '../components/Navigation';
import type { NavPage, RegisterDirtyGuard, RulesTabId, WordsConfig } from '../types/api';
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
  initialLearningView?: LearningSubView;
  registerDirtyGuard?: RegisterDirtyGuard;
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
  initialLearningView,
  registerDirtyGuard,
}: RulesHubPageProps) {
  const [localTab, setLocalTab] = useState<RulesTabId>(activeTab ?? 'sandbox');
  const [localDraftWords, setLocalDraftWords] = useState<WordsConfig | null>(null);
  const [localLearnCount, setLocalLearnCount] = useState<number>(
    counts?.learnCount ?? 0,
  );
  const [learningView, setLearningView] = useState<LearningSubView>(
    initialLearningView ?? 'learn',
  );

  const currentTab: RulesTabId = activeTab ?? localTab;
  const draftWords =
    externalDraftWords !== undefined ? externalDraftWords : localDraftWords;
  const handleWordsDraftChange = onWordsDraftChange ?? setLocalDraftWords;
  const learnCount = counts?.learnCount ?? localLearnCount;

  const hasReplayDraftRef = useRef(false);
  hasReplayDraftRef.current = currentTab === 'replay' && draftWords !== null;
  useEffect(() => {
    return registerDirtyGuard?.('rules:replay', () => hasReplayDraftRef.current);
  }, [registerDirtyGuard]);

  useEffect(() => {
    if (activeTab) setLocalTab(activeTab);
  }, [activeTab]);

  useEffect(() => {
    if (initialLearningView) setLearningView(initialLearningView);
  }, [initialLearningView]);

  const handleTabChange = useCallback(
    (next: RulesTabId) => {
      if (onTabChange) {
        onTabChange(next);
        return;
      }
      setLocalTab(next);
      onNavigate?.('rules', next);
    },
    [onNavigate, onTabChange],
  );

  const handleLearningViewChange = useCallback(
    (nextView: LearningSubView) => {
      setLearningView(nextView);
      if (onNavigate) {
        onNavigate('rules', nextView);
        return;
      }
      if (typeof window !== 'undefined') {
        window.history.replaceState(null, '', formatNavHash('rules', nextView));
      }
    },
    [onNavigate],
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
          if (onNavigate) {
            onNavigate('rules', 'aliases');
            return;
          }
        } else if (nextTab === 'learning' && subTab?.toLowerCase() === 'learn') {
          setLearningView('learn');
          if (onNavigate) {
            onNavigate('rules', 'learn');
            return;
          }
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
      <PageHeader title="规则与测试" />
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
            registerDirtyGuard={registerDirtyGuard}
          />
        </div>
      ) : null}

      {currentTab === 'learning' ? (
        <div
          className="stack"
          role="tabpanel"
          id="rules-panel-learning"
          aria-labelledby="rules-tab-learning"
          data-testid="learning-page"
        >
          <div className="u-flex u-items-center u-between u-gap-2 u-wrap">
            <Segmented<LearningSubView>
              ariaLabel="别名学习视图"
              value={learningView}
              onChange={handleLearningViewChange}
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
