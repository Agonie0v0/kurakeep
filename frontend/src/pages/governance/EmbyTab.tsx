import { useCallback, useEffect, useRef, useState } from 'react';
import {
  CheckCircle2,
  RefreshCw,
  Settings as SettingsIcon,
  Tv,
} from 'lucide-react';
import { useToast } from '../../components/Toast';
import {
  Badge,
  Button,
  Callout,
  Cluster,
  EmptyState,
  KpiStrip,
  Panel,
  Skeleton,
  TableWrap,
} from '../../components/ui';
import { api } from '../../lib/api';
import { formatShortTime } from '../../lib/format';
import type { EmbyStatusResponse, NavPage } from '../../types/api';
import { getErrorMessage } from './shared';

export interface EmbyTabProps {
  onNavigate?: (page: NavPage, subTab?: string) => void;
  onCountChange?: (count: number) => void;
}

export function EmbyTab({ onNavigate, onCountChange }: EmbyTabProps) {
  const toast = useToast();
  const onCountChangeRef = useRef(onCountChange);
  onCountChangeRef.current = onCountChange;

  const [statusData, setStatusData] = useState<EmbyStatusResponse | null>(null);
  const [loading, setLoading] = useState(true);
  const [verifying, setVerifying] = useState<'verify' | 'refresh' | number | null>(null);

  const loadStatus = useCallback(async () => {
    setLoading(true);
    try {
      const res = await api.getEmbyStatus();
      const items = Array.isArray(res.items) ? res.items : [];
      setStatusData({ ...res, items });
      onCountChangeRef.current?.((res.pending ?? 0) + (res.missing ?? 0));
    } catch (err) {
      toast.error('读取 Emby 同步状态失败', getErrorMessage(err));
    } finally {
      setLoading(false);
    }
  }, [toast]);

  useEffect(() => {
    void loadStatus();
  }, [loadStatus]);

  const handleVerify = async (opts: { historyIds?: number[]; refresh: boolean }) => {
    const key = opts.historyIds?.[0] ?? (opts.refresh ? 'refresh' : 'verify');
    setVerifying(key);
    try {
      const res = await api.verifyEmby({
        history_ids: opts.historyIds,
        refresh: opts.refresh,
      });
      toast.success(
        opts.refresh ? '已刷新 Emby 目录' : '已检查 Emby 同步状态',
        `检查 ${res.checked} 条：已同步 ${res.synced} · 未匹配 ${res.missing}`,
      );
      await loadStatus();
    } catch (err) {
      toast.error('检查 Emby 失败', getErrorMessage(err));
    } finally {
      setVerifying(null);
    }
  };

  if (loading) {
    return (
      <div className="stack">
        <Skeleton size="banner" panel />
        <Skeleton size="tall" panel />
      </div>
    );
  }

  if (!statusData || !statusData.configured) {
    return (
      <div className="stack" data-testid="gov-emby-page">
        <Panel className="crystal-lens">
          <EmptyState
            icon={<Tv size={20} />}
            title="尚未连接 Emby"
            actions={
              onNavigate ? (
                <Button size="sm" variant="primary" onClick={() => onNavigate('settings', 'emby')}>
                  <SettingsIcon size={14} aria-hidden="true" />
                  设置 Emby
                </Button>
              ) : undefined
            }
          />
        </Panel>
      </div>
    );
  }

  return (
    <div className="stack" data-testid="gov-emby-page">
      <div className="kk-bar">
        <span className="t-meta tnum">{statusData.items.length} 条记录</span>
        <div className="kk-bar-group">
          <Button
            loading={verifying === 'verify'}
            disabled={verifying !== null}
            onClick={() => void handleVerify({ refresh: false })}
          >
            <RefreshCw size={14} aria-hidden="true" />
            检查同步状态
          </Button>
          <Button
            variant="primary"
            loading={verifying === 'refresh'}
            disabled={verifying !== null}
            onClick={() => void handleVerify({ refresh: true })}
          >
            <Tv size={14} aria-hidden="true" />
            刷新并检查
          </Button>
        </div>
      </div>

      <Panel className="crystal-lens" flush>
        <KpiStrip
          items={[
            {
              key: 'synced',
              label: 'Emby 已同步',
              value: <span className="u-ok">{statusData.synced}</span>,
            },
            {
              key: 'pending',
              label: '等待同步',
              value: <span className="u-warn">{statusData.pending}</span>,
            },
            {
              key: 'missing',
              label: '尚未匹配',
              value: <span className="u-danger">{statusData.missing}</span>,
            },
          ]}
        />
      </Panel>

      {statusData.missing > 0 ? (
        <Callout
          tone="info"
          title="如何排查「未匹配」记录？"
          actions={
            onNavigate ? (
              <Button
                size="sm"
                variant="secondary"
                onClick={() => onNavigate('settings', 'emby')}
              >
                <SettingsIcon size={13} aria-hidden="true" />
                检查 Emby 目录映射
              </Button>
            ) : undefined
          }
        >
          若影片已在 Emby 媒体库中显示但仍标记「未匹配」，请先点击右上角「刷新并检查」重新核验；若仍未命中，请检查 Emby 媒体库是否已扫描到对应 STRM/挂载目录，或在「系统设置 → 通知与 Emby」中配置正确的目录对应关系。
        </Callout>
      ) : null}

      <Panel title="待同步与未匹配" className="crystal-lens" flush>
        {statusData.items.length === 0 ? (
          <div className="panel-body">
            <EmptyState
              compact
              icon={<CheckCircle2 size={20} />}
              title="暂无待同步或未匹配的影片"
            />
          </div>
        ) : (
          <TableWrap>
            <table className="tbl">
              <thead>
                <tr>
                  <th>入库条目</th>
                  <th>云端目标路径</th>
                  <th>同步状态</th>
                  <th>最近检查</th>
                  <th className="u-right">操作</th>
                </tr>
              </thead>
              <tbody>
                {statusData.items.map((item) => {
                  const st = item.emby_status || 'pending';
                  return (
                    <tr key={item.id}>
                      <td>
                        <Cluster gap="1">
                          {item.jav_number ? (
                            <span className="badge mono">{item.jav_number}</span>
                          ) : null}
                          <span className="t-item">{item.jav_title || item.original_name}</span>
                        </Cluster>
                      </td>
                      <td className="mono t-meta u-break-all">
                        {item.target_dir || '—'}
                      </td>
                      <td>
                        {st === 'synced' ? (
                          <Badge variant="ok">已同步</Badge>
                        ) : st === 'missing' ? (
                          <Badge variant="danger">未匹配</Badge>
                        ) : (
                          <Badge variant="warn">待同步</Badge>
                        )}
                      </td>
                      <td className="mono t-meta tnum u-nowrap">
                        {formatShortTime(item.last_checked_at || item.ts)}
                      </td>
                      <td className="u-right">
                        <Button
                          size="sm"
                          loading={verifying === item.id}
                          disabled={verifying !== null}
                          onClick={() =>
                            void handleVerify({ historyIds: [item.id], refresh: true })
                          }
                        >
                          刷新目录
                        </Button>
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </TableWrap>
        )}
      </Panel>
    </div>
  );
}
