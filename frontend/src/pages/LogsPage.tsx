import { useEffect, useState } from 'react';
import { Badge, PageHeader, SectionTabs } from '../components/ui';
import { useDiagnostics } from '../lib/diagnostics';
import '../styles/settings-anchor.css';
import type { LogEntry, NavPage, OpsTabId, RegisterDirtyGuard, SystemStatus } from '../types/api';
import { BackupPanel } from './ops/BackupPanel';
import { HealthCheckTab } from './ops/HealthCheckTab';
import { LiveLogsTab } from './ops/LiveLogsTab';
import { RunsRollbackTab } from './ops/RunsRollbackTab';

export type LogsTab = 'live' | 'runs';
export type OpsSubRoute = OpsTabId;

export interface LogsPageProps {
  activeTab?: OpsTabId;
  subRoute?: OpsSubRoute;
  initialRunId?: number;
  runIdNonce?: number;
  onTabChange?: (tab: OpsTabId) => void;
  counts?: {
    hasError?: boolean;
    isRunning?: boolean;
  };
  liveLogs: LogEntry[];
  status: SystemStatus | null;
  sseConnected: boolean;
  onCancelRun: () => Promise<void>;
  onTriggerRun?: (dryRun: boolean) => Promise<void>;
  onNavigate?: (page: NavPage, subTab?: string) => void;
  onRefreshAll?: () => Promise<void>;
  registerDirtyGuard?: RegisterDirtyGuard;
  initialTab?: LogsTab;
}

export function LogsPage({
  activeTab,
  subRoute,
  initialRunId,
  runIdNonce = 0,
  onTabChange,
  counts,
  liveLogs,
  status,
  sseConnected,
  onCancelRun,
  onTriggerRun,
  onNavigate,
  onRefreshAll,
  registerDirtyGuard,
  initialTab = 'live',
}: LogsPageProps) {
  const { diagnostics } = useDiagnostics();
  const [localRoute, setLocalRoute] = useState<OpsSubRoute>(
    () => activeTab ?? subRoute ?? (initialTab === 'runs' ? 'runs' : 'logs'),
  );
  const [runFilter, setRunFilter] = useState<number | null>(
    () => (initialRunId && initialRunId > 0 ? initialRunId : null),
  );
  const activeRoute: OpsSubRoute = activeTab ?? subRoute ?? localRoute;

  useEffect(() => {
    if (activeTab) setLocalRoute(activeTab);
    else if (subRoute) setLocalRoute(subRoute);
  }, [activeTab, subRoute]);

  useEffect(() => {
    if (initialRunId && initialRunId > 0) {
      setRunFilter(initialRunId);
    }
  }, [initialRunId, runIdNonce]);

  const handleTabChange = (next: OpsTabId) => {
    setLocalRoute(next);
    if (onTabChange) onTabChange(next);
    else onNavigate?.('ops', next);
  };

  const isRunning = Boolean(counts?.isRunning ?? status?.running);
  const hasError = Boolean(counts?.hasError ?? status?.last_error);
  const hasDiagIssue = Boolean(
    diagnostics &&
      diagnostics.checked_at > 0 &&
      (!diagnostics.storage.ok ||
        !diagnostics.ffmpeg.ok ||
        (diagnostics.scraper?.enabled && !diagnostics.scraper.ok) ||
        (diagnostics.emby?.enabled && diagnostics.emby.configured && !diagnostics.emby.ok) ||
        (diagnostics.tpdb?.enabled && diagnostics.tpdb.configured && !diagnostics.tpdb.ok) ||
        (diagnostics.strm?.enabled && !diagnostics.strm.ok)),
  );

  const headerMeta = (
    <span className="u-inline-flex u-items-center u-gap-2">
      <span className="u-inline-flex u-items-center u-gap-1">
        <span
          className={`dot ${sseConnected ? 'ok live' : 'warn'}`}
          aria-hidden="true"
        />
        {sseConnected ? '实时更新' : '重连中…'}
      </span>
      {hasError ? <Badge variant="danger">最近运行异常</Badge> : null}
    </span>
  );

  return (
    <div className="stack prism-view-glide" data-testid="ops-page">
      <PageHeader
        title="日志与备份"
        meta={headerMeta}
        views={
          <SectionTabs<OpsTabId>
            id="ops"
            label="日志与备份标签"
            active={activeRoute}
            onChange={handleTabChange}
            tabs={[
              { id: 'logs', label: '实时日志' },
              { id: 'runs', label: '批次与回滚', dot: isRunning, dotTone: 'ok' },
              {
                id: 'health',
                label: '系统体检',
                dot: Boolean(hasError || hasDiagIssue),
                dotTone: 'danger',
              },
              { id: 'backup', label: '备份与恢复' },
            ]}
          />
        }
      />

      {activeRoute === 'logs' ? (
        <LiveLogsTab
          liveLogs={liveLogs}
          runFilter={runFilter}
          onClearRunFilter={() => setRunFilter(null)}
        />
      ) : null}
      {activeRoute === 'runs' ? (
        <RunsRollbackTab
          status={status}
          isRunning={isRunning}
          onCancelRun={onCancelRun}
          onTriggerRun={onTriggerRun}
          onRefreshAll={onRefreshAll}
          onOpenRunLogs={(runId) => {
            setRunFilter(runId);
            handleTabChange('logs');
          }}
        />
      ) : null}
      {activeRoute === 'health' ? (
        <HealthCheckTab onNavigate={onNavigate} />
      ) : null}
      {activeRoute === 'backup' ? (
        <BackupPanel embedded onRefreshAll={onRefreshAll} registerDirtyGuard={registerDirtyGuard} />
      ) : null}
    </div>
  );
}

export default LogsPage;
