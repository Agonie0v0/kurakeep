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
      toast.error('获取 Emby 验收状态失败', getErrorMessage(err));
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
        opts.refresh ? '已触发定点刷新并复核' : 'Emby 可见性复核完成',
        `核验 ${res.checked} 条：已同步 ${res.synced} · 未匹配 ${res.missing}`,
      );
      await loadStatus();
    } catch (err) {
      toast.error('Emby 验收失败', getErrorMessage(err));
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
        <Panel>
          <EmptyState
            icon={<Tv size={20} />}
            title="尚未配置 Emby 联动"
            description="在「设置 → Emby 联动」填写 Emby 服务地址、API Key 与路径前缀映射后，即可在此定点刷新并验收影片可见性。"
            actions={
              onNavigate ? (
                <Button size="sm" variant="primary" onClick={() => onNavigate('settings', 'emby')}>
                  <SettingsIcon size={14} aria-hidden="true" />
                  前往配置 Emby 联动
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
            立即复核可见性
          </Button>
          <Button
            variant="primary"
            loading={verifying === 'refresh'}
            disabled={verifying !== null}
            onClick={() => void handleVerify({ refresh: true })}
          >
            <Tv size={14} aria-hidden="true" />
            复核并定点刷新
          </Button>
        </div>
      </div>

      <Panel flush>
        <KpiStrip
          items={[
            {
              key: 'synced',
              label: 'Emby 已同步',
              value: <span className="u-ok">{statusData.synced}</span>,
              foot: <span className="t-meta">已在媒体库检索可见</span>,
            },
            {
              key: 'pending',
              label: '等待同步',
              value: <span className="u-warn">{statusData.pending}</span>,
              foot: <span className="t-meta">等待 STRM 生成或延迟验收</span>,
            },
            {
              key: 'missing',
              label: '尚未匹配',
              value: <span className="u-danger">{statusData.missing}</span>,
              foot: <span className="t-meta">可尝试定点刷新目录</span>,
            },
          ]}
        />
      </Panel>

      <Panel title="待验收与异常条目" flush>
        {statusData.items.length === 0 ? (
          <div className="panel-body">
            <EmptyState
              compact
              icon={<CheckCircle2 size={20} />}
              title="所有近期入库资源均已在 Emby 可见"
              description="暂无未匹配或待同步条目。"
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
                  <th>最近核验</th>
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
                          定点刷新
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
