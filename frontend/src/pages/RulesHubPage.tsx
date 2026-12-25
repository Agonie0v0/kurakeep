import { useCallback, useEffect, useRef, useState } from 'react';
import { useToast } from '../components/Toast';
import { PageHeader, SectionTabs, Segmented } from '../components/ui';
import { formatNavHash, resolveNavRoute } from '../components/Navigation';
import type { NavPage, RegisterDirtyGuard, RulesTabId, WordsConfig } from '../types/api';
import { BlacklistView } from './inbox/BlacklistView';
import { AliasesTab } from './rules/AliasesTab';
import { LearnTab } from './rules/LearnTab';
import { ReplayTab } from './rules/ReplayTab';
import { NamingRulesTab } from './sandbox/NamingRulesTab';
import { SandboxTestTab } from './sandbox/SandboxTestTab';
import '../styles/settings-anchor.css';
import '../styles/stitch-media-sandbox.css';

export interface RulesHubPageProps {
  activeTab?: RulesTabId;
  onTabChange?: (tab: RulesTabId) => boolean | void;
  draftWords?: WordsConfig | null;
  onWordsDraftChange?: (words: WordsConfig | null) => void;
  counts?: {
    learnCount?: number;
  };
  onLearnCountChange?: (count: number) => void;
  onNavigate?: (page: NavPage, subTab?: string) => boolean | void;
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
  const toast = useToast();
  const [localTab, setLocalTab] = useState<RulesTabId>(activeTab ?? 'sandbox');
  const [localDraftWords, setLocalDraftWords] = useState<WordsConfig | null>(null);
  const [localLearnCount, setLocalLearnCount] = useState<number>(
    counts?.learnCount ?? 0,
  );
  const [learningView, setLearningView] = useState<LearningSubView>(
    initialLearningView ?? 'learn',
  );
  const [javDirty, setJavDirty] = useState(false);
  const [pendingWordCount, setPendingWordCount] = useState(0);

  const currentTab: RulesTabId = activeTab ?? localTab;
  const draftWords =
    externalDraftWords !== undefined ? externalDraftWords : localDraftWords;
  const handleWordsDraftChange = onWordsDraftChange ?? setLocalDraftWords;
  const learnCount = counts?.learnCount ?? localLearnCount;

  const javDirtyRef = useRef(false);
  javDirtyRef.current = currentTab === 'words' && javDirty;
  const pendingWordCountRef = useRef(0);
  pendingWordCountRef.current = currentTab === 'words' ? pendingWordCount : 0;
  const hasReplayDraftRef = useRef(false);
  hasReplayDraftRef.current = currentTab === 'replay' && draftWords !== null;
  useEffect(() => {
    return registerDirtyGuard?.('rules:replay', () => hasReplayDraftRef.current);
  }, [registerDirtyGuard]);

  useEffect(() => {
    if (currentTab !== 'words') {
      setJavDirty(false);
      setPendingWordCount(0);
    }
  }, [currentTab]);

  useEffect(() => {
    if (activeTab) setLocalTab(activeTab);
  }, [activeTab]);

  useEffect(() => {
    if (initialLearningView) setLearningView(initialLearningView);
  }, [initialLearningView]);

  const handleTabChange = useCallback(
    (next: RulesTabId): boolean => {
      if (
        !registerDirtyGuard &&
        currentTab === 'words' &&
        next !== 'words' &&
        javDirtyRef.current
      ) {
        const confirmed = window.confirm(
          '日区命名模板有未保存的更改，离开此标签将丢失这些修改。确定放弃更改并切换？',
        );
        if (!confirmed) return false;
      }
      const shouldNotifyPending =
        currentTab === 'words' &&
        next === 'replay' &&
        pendingWordCountRef.current > 0;
      const pendingCount = pendingWordCountRef.current;

      let switched = true;
      if (onTabChange) {
        const res = onTabChange(next);
        switched = res !== false;
      } else {
        const res = onNavigate?.('rules', next);
        if (res === false) {
          switched = false;
        } else {
          setLocalTab(next);
        }
      }

      if (switched && shouldNotifyPending) {
        toast.info(
          `已将输入框中 ${pendingCount} 个未提交词条纳入回放草稿`,
        );
      }
      return switched;
    },
    [currentTab, onNavigate, onTabChange, registerDirtyGuard, toast],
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
    (page: NavPage, subTab?: string): boolean => {
      const resolved = resolveNavRoute(page, subTab);
      if (resolved.page === 'rules') {
        const nextTab = (resolved.tab as RulesTabId) ?? 'sandbox';
        if (nextTab === 'learning' && subTab?.toLowerCase() === 'aliases') {
          if (onNavigate) {
            const ok = onNavigate('rules', 'aliases') !== false;
            if (ok) setLearningView('aliases');
            return ok;
          }
          setLearningView('aliases');
          return handleTabChange(nextTab);
        } else if (nextTab === 'learning' && subTab?.toLowerCase() === 'learn') {
          if (onNavigate) {
            const ok = onNavigate('rules', 'learn') !== false;
            if (ok) setLearningView('learn');
            return ok;
          }
          setLearningView('learn');
          return handleTabChange(nextTab);
        }
        return handleTabChange(nextTab);
      }
      return onNavigate?.(page, subTab) !== false;
    },
    [handleTabChange, onNavigate],
  );

  return (
    <div className="stack prism-view-glide" data-testid="rules-hub-page">
      <PageHeader
        title="识别与命名"
        views={
          <SectionTabs<RulesTabId>
            id="rules"
            label="识别与命名"
            active={currentTab}
            onChange={handleTabChange}
            tabs={[
              { id: 'sandbox', label: '番号测试' },
              {
                id: 'words',
                label: '识别词与命名',
                dot: javDirty || draftWords !== null || pendingWordCount > 0,
                dotTone: 'warn',
              },
              { id: 'learning', label: '别名学习', badge: learnCount },
              { id: 'blacklist', label: '黑名单' },
              { id: 'replay', label: '队列回放' },
            ]}
          />
        }
      />

      {currentTab === 'sandbox' ? <SandboxTestTab /> : null}

      {currentTab === 'words' ? (
        <div
          className="stack prism-reading-shell rules-reading-shell"
          data-testid="rules-words-page"
        >
          <NamingRulesTab
            draftWords={draftWords}
            onWordsDraftChange={handleWordsDraftChange}
            onJavDirtyChange={setJavDirty}
            onPendingWordCountChange={setPendingWordCount}
            onNavigate={handleInnerNavigate}
            registerDirtyGuard={registerDirtyGuard}
          />
        </div>
      ) : null}

      {currentTab === 'learning' ? (
        <div
          className="stack prism-reading-shell rules-reading-shell"
          role="tabpanel"
          id="rules-panel-learning"
          aria-labelledby="rules-tab-learning"
          data-testid="learning-page"
        >
          <div className="u-flex u-items-center u-between u-gap-2 u-wrap">
            <Segmented<LearningSubView>
              ariaLabel="别名学习视图"
              className="prism-seg-glass"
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

      {currentTab === 'blacklist' ? (
        <div className="prism-reading-shell rules-reading-shell">
          <BlacklistView embedded />
        </div>
      ) : null}

      {currentTab === 'replay' ? (
        <div className="prism-reading-shell rules-reading-shell">
          <ReplayTab draftWords={draftWords} onNavigate={handleInnerNavigate} />
        </div>
      ) : null}
    </div>
  );
}

export default RulesHubPage;
