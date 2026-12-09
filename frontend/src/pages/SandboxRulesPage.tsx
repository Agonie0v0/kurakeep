/**
 * 兼容层：旧的「沙盒与规则」页已并入「刮削实验室」。
 * 保留旧导出名，供尚未迁移的引用使用。
 */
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
