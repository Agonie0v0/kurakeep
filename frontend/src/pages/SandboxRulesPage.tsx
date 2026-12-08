import { useEffect, useState } from 'react';
import { FlaskConical, SlidersHorizontal } from 'lucide-react';
import { NamingRulesTab } from './sandbox/NamingRulesTab';
import { SandboxTestTab } from './sandbox/SandboxTestTab';

export type SandboxRulesTab = 'sandbox' | 'rules';

export interface SandboxRulesPageProps {
  initialTab?: SandboxRulesTab;
}

const MODE_TABS = [
  ['sandbox', '沙盒测试', FlaskConical],
  ['rules', '命名与词库', SlidersHorizontal],
] as const;

export function SandboxRulesPage({
  initialTab = 'sandbox',
}: SandboxRulesPageProps) {
  const [activeTab, setActiveTab] = useState<SandboxRulesTab>(initialTab);

  useEffect(() => {
    setActiveTab(initialTab);
  }, [initialTab]);

  return (
    <div className="view" data-testid="sandbox-page">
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
    </div>
  );
}
