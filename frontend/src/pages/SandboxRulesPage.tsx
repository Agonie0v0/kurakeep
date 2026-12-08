import { useEffect, useState } from 'react';
import { FlaskConical, SlidersHorizontal } from 'lucide-react';
import { useMediaQuery } from '../hooks/useMediaQuery';
import {
  NamingPreviewCard,
  NamingResetDialog,
  NamingRulesTab,
  NamingSaveBar,
  NamingTemplateCards,
  WordsLibraryCard,
  useNamingRules,
} from './sandbox/NamingRulesTab';
import {
  SandboxInputCard,
  SandboxResultsCard,
  SandboxTestTab,
  useSandboxTest,
} from './sandbox/SandboxTestTab';

export type SandboxRulesTab = 'sandbox' | 'rules';

export interface SandboxRulesPageProps {
  initialTab?: SandboxRulesTab;
}

const MODE_TABS = [
  ['sandbox', '沙盒测试', FlaskConical],
  ['rules', '命名与词库', SlidersHorizontal],
] as const;

function SandboxStudio() {
  const sandbox = useSandboxTest({ autoRunOnMount: true });
  const rules = useNamingRules();
  const ready = Boolean(!rules.loading && rules.jav && rules.words);

  return (
    <div className="sandbox-studio-grid" data-testid="sandbox-studio">
      <div className="sandbox-studio-col">
        <SandboxInputCard
          rawInputs={sandbox.rawInputs}
          routeMode={sandbox.routeMode}
          liveScrape={sandbox.liveScrape}
          running={sandbox.running}
          onRawInputsChange={sandbox.setRawInputs}
          onRouteModeChange={sandbox.setRouteMode}
          onLiveScrapeChange={sandbox.setLiveScrape}
          onApplyChip={sandbox.applyChip}
          onRun={() => void sandbox.handleRunSandbox()}
        />
        <NamingTemplateCards
          loading={rules.loading}
          jav={rules.jav}
          activeField={rules.activeField}
          onActiveFieldChange={rules.setActiveField}
          onChangeJav={rules.setJav}
        />
      </div>

      <div className="sandbox-studio-col">
        <SandboxResultsCard
          results={sandbox.results}
          running={sandbox.running}
          scrollClassName="sandbox-studio-results"
        />
      </div>

      <div className="sandbox-studio-col">
        <NamingPreviewCard
          loading={rules.loading}
          jav={rules.jav}
          previewCases={rules.previewCases}
        />
        <WordsLibraryCard
          loading={rules.loading}
          words={rules.words}
          busy={rules.saving || rules.resetting}
          onChangeWords={rules.setWords}
          onOpenReset={() => rules.setConfirmResetOpen(true)}
        />
        <NamingSaveBar
          visible={ready}
          saving={rules.saving}
          onDiscard={() => void rules.loadRulesAndWords()}
          onSave={() => void rules.handleSave()}
        />
        <NamingResetDialog
          open={rules.confirmResetOpen}
          resetting={rules.resetting}
          onCancel={() => rules.setConfirmResetOpen(false)}
          onConfirm={() => void rules.handleResetWords()}
        />
      </div>
    </div>
  );
}

export function SandboxRulesPage({
  initialTab = 'sandbox',
}: SandboxRulesPageProps) {
  const isWideStudio = useMediaQuery('(min-width: 1440px)');
  const [activeTab, setActiveTab] = useState<SandboxRulesTab>(initialTab);

  useEffect(() => {
    setActiveTab(initialTab);
  }, [initialTab]);

  return (
    <div className="view" data-testid="sandbox-page">
      {isWideStudio ? (
        <SandboxStudio />
      ) : (
        <>
          <div className="kk-bar" data-testid="sandbox-tabs-bar">
            <div
              className="kk-pill-group"
              role="tablist"
              aria-label="规则与沙盒模式"
            >
              {MODE_TABS.map(([key, label, Icon]) => (
                <button
                  key={key}
                  type="button"
                  role="tab"
                  id={`sandbox-rules-tab-${key}`}
                  aria-selected={activeTab === key}
                  aria-controls={`sandbox-rules-panel-${key}`}
                  className={`kk-pill${activeTab === key ? ' active' : ''}`}
                  onClick={() => setActiveTab(key)}
                >
                  <Icon size={14} aria-hidden="true" />
                  {label}
                </button>
              ))}
            </div>
          </div>

          {activeTab === 'sandbox' ? <SandboxTestTab /> : <NamingRulesTab />}
        </>
      )}
    </div>
  );
}
