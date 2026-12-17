// 兼容旧页面导出名。
import { ScraperLabPage, type ScraperLabPageProps } from './ScraperLabPage';

export type SandboxRulesTab = 'sandbox' | 'rules';

export interface SandboxRulesPageProps {
  initialTab?: SandboxRulesTab;
}

export function SandboxRulesPage({ initialTab = 'sandbox' }: SandboxRulesPageProps) {
  const props: ScraperLabPageProps = { initialTab };
  return <ScraperLabPage {...props} />;
}

export { ScraperLabPage };
export type { ScraperLabTab } from './ScraperLabPage';
