import { useCallback, useEffect, useState } from 'react';
import { Ban, Plus, ShieldAlert, X } from 'lucide-react';
import { useToast } from '../../components/Toast';
import { Button, EmptyState, PageHeader, Panel, Skeleton } from '../../components/ui';
import { api } from '../../lib/api';
import type { BlockedSourcePolicy, PublicAppConfig } from '../../types/api';

export interface BlacklistViewProps {
  embedded?: boolean;
}

export function BlacklistView({ embedded = false }: BlacklistViewProps = {}) {
  const toast = useToast();
  const [loading, setLoading] = useState(true);
  const [config, setConfig] = useState<PublicAppConfig | null>(null);
  const [input, setInput] = useState('');
  const [saving, setSaving] = useState(false);

  const loadConfig = useCallback(async () => {
    setLoading(true);
    try {
      setConfig(await api.getConfig());
    } catch (err) {
      toast.error('加载黑名单配置失败', err instanceof Error ? err.message : undefined);
    } finally {
      setLoading(false);
    }
  }, [toast]);

  useEffect(() => {
    void loadConfig();
  }, [loadConfig]);

  const blockedSources = config?.words?.blocked_sources ?? [];
  const policy: BlockedSourcePolicy =
    config?.engine?.blocked_source_policy === 'skip' ? 'skip' : 'review';

  const saveBlockedSources = async (next: string[], successMsg: string) => {
    if (!config) return;
    setSaving(true);
    try {
      const updated = await api.updateConfig({
        words: {
          ...config.words,
          blocked_sources: next,
        },
      });
      setConfig(updated);
      toast.success(successMsg);
    } catch (err) {
      toast.error('保存来源黑名单失败', err instanceof Error ? err.message : undefined);
    } finally {
      setSaving(false);
    }
  };

  const handleAdd = async () => {
    const tokens = input
      .split(/[\n,，]+/)
      .map((s) => s.trim())
      .filter(Boolean);
    if (tokens.length === 0) {
      toast.warning('请输入域名、@前缀或发布组关键词');
      return;
    }
    const merged = Array.from(new Set([...blockedSources, ...tokens]));
    if (merged.length === blockedSources.length) {
      toast.info('规则已存在，无需重复添加');
      setInput('');
      return;
    }
    setInput('');
    await saveBlockedSources(merged, `已添加 ${merged.length - blockedSources.length} 条黑名单规则`);
  };

  const handleRemove = async (target: string) => {
    const next = blockedSources.filter((item) => item !== target);
    await saveBlockedSources(next, `已移除黑名单规则：${target}`);
  };

  const handlePolicyChange = async (nextPolicy: BlockedSourcePolicy) => {
    if (!config) return;
    setSaving(true);
    try {
      const updated = await api.updateConfig({
        engine: {
          ...config.engine,
          blocked_source_policy: nextPolicy,
        },
      });
      setConfig(updated);
      toast.success(
        `命中策略已更新为：${nextPolicy === 'skip' ? '直接跳过不入库' : '转入待确认队列'}`,
      );
    } catch (err) {
      toast.error('更新拦截策略失败', err instanceof Error ? err.message : undefined);
    } finally {
      setSaving(false);
    }
  };

  return (
    <div className="stack" data-testid="blacklist-page">
      {!embedded ? (
        <PageHeader
          title="来源黑名单"
          meta={`${blockedSources.length} 条生效规则`}
        />
      ) : null}

      {loading ? (
        <Panel>
          <Skeleton style={{ height: '2.5rem' }} />
          <Skeleton style={{ height: '5rem' }} />
        </Panel>
      ) : !config ? (
        <Panel>
          <EmptyState
            compact
            icon={<ShieldAlert size={20} />}
            title="配置加载失败"
            actions={<Button size="sm" onClick={() => void loadConfig()}>重试</Button>}
          />
        </Panel>
      ) : (
        <Panel
          title="拦截规则与命中策略"
          badge={
            embedded ? (
              <span className="badge tnum">{blockedSources.length} 条生效规则</span>
            ) : undefined
          }
          actions={
            <div style={{ display: 'flex', alignItems: 'center', gap: '0.5rem' }}>
              <span className="t-meta">命中策略</span>
              <select
                className="input"
                aria-label="来源黑名单命中策略"
                value={policy}
                disabled={saving}
                onChange={(e) => void handlePolicyChange(e.target.value as BlockedSourcePolicy)}
              >
                <option value="review">转入待确认（默认）</option>
                <option value="skip">直接跳过不入库</option>
              </select>
            </div>
          }
        >
          <div className="notice-bar is-info">
            <span>
              支持域名（如 <code>98tang.cc</code>）、<code>@前缀</code> 或发布组关键词。也可以在「待确认队列」中点击「忽略并拉黑来源」自动提取并加入。
            </span>
          </div>

          <div style={{ display: 'flex', gap: '0.5rem', flexWrap: 'wrap' }}>
            <input
              type="text"
              className="input mono"
              style={{ flex: 1, minWidth: '15rem' }}
              value={input}
              disabled={saving}
              placeholder="输入域名、@前缀或发布组标签（支持逗号分隔多条）"
              aria-label="新增黑名单规则"
              onChange={(e) => setInput(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === 'Enter') {
                  e.preventDefault();
                  void handleAdd();
                }
              }}
            />
            <Button
              variant="primary"
              loading={saving}
              onClick={() => void handleAdd()}
            >
              <Plus size={14} aria-hidden="true" />
              添加规则
            </Button>
          </div>

          {blockedSources.length === 0 ? (
            <EmptyState
              compact
              icon={<Ban size={20} />}
              title="暂无来源黑名单规则"
              description="添加常见推广站点域名或发布组标记后，后续命中的收件箱资源将按策略自动拦截。"
            />
          ) : (
            <div style={{ display: 'flex', flexWrap: 'wrap', gap: '0.5rem' }}>
              {blockedSources.map((source) => (
                <span
                  key={source}
                  className="badge b-danger mono"
                  style={{ height: '1.75rem', padding: '0 0.375rem 0 0.625rem', gap: '0.375rem' }}
                >
                  <span>{source}</span>
                  <button
                    type="button"
                    disabled={saving}
                    aria-label={`移除 ${source}`}
                    onClick={() => void handleRemove(source)}
                    style={{
                      display: 'inline-flex',
                      alignItems: 'center',
                      justifyContent: 'center',
                      color: 'inherit',
                      padding: '0.125rem',
                    }}
                  >
                    <X size={13} aria-hidden="true" />
                  </button>
                </span>
              ))}
            </div>
          )}
        </Panel>
      )}
    </div>
  );
}
