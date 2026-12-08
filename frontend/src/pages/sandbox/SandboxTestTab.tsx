import { useState } from 'react';
import { ArrowRight, FlaskConical, Play, Sparkles, Trash2 } from 'lucide-react';
import { useToast } from '../../components/Toast';
import { Badge, Button, EmptyState, SectionCard, Toggle } from '../../components/ui';
import { api } from '../../lib/api';
import type { RouteMode, SandboxResultItem } from '../../types/api';

const SAMPLE_INPUTS = [
  'hhd800.com@SSIS-816-C.mp4',
  '[ThZu.Cc]IPZZ-123-UC_CD1.mkv',
  'FC2-PPV-3456789 无码流出 1080p.mp4',
  '200GANA-2890 中文字幕.mp4',
  '[91porn.com][最新地址 收藏不迷路] 2025-02-14 深圳约拍实录 1080p x265.mp4',
  '【威尼斯人 永久发布页】探花精选 2024-11-20 酒店日常 4K.mkv',
  'HEYZO-3120-A.mp4',
  'HEYZO-3120-B.mp4',
].join('\n');

const QUICK_CHIPS: ReadonlyArray<{ label: string; value: string; replace?: boolean }> = [
  { label: '全部样本', value: SAMPLE_INPUTS, replace: true },
  { label: 'SSIS-816-C', value: 'hhd800.com@SSIS-816-C.mp4' },
  { label: 'IPZZ-123-UC_CD1', value: '[ThZu.Cc]IPZZ-123-UC_CD1.mkv' },
  { label: 'FC2-PPV', value: 'FC2-PPV-3456789 无码流出 1080p.mp4' },
  {
    label: '国产洗名',
    value: '[91porn.com][最新地址 收藏不迷路] 2025-02-14 深圳约拍实录 1080p x265.mp4',
  },
];

export function SandboxTestTab() {
  const toast = useToast();
  const [rawInputs, setRawInputs] = useState(SAMPLE_INPUTS);
  const [routeMode, setRouteMode] = useState<RouteMode>('mixed');
  const [liveScrape, setLiveScrape] = useState(false);
  const [running, setRunning] = useState(false);
  const [results, setResults] = useState<SandboxResultItem[]>([]);

  const handleRunSandbox = async () => {
    const inputs = rawInputs.split(/\r?\n/).map((s) => s.trim()).filter(Boolean);
    if (inputs.length === 0) {
      toast.warning('请先输入至少一行测试路径或文件名');
      return;
    }
    setRunning(true);
    try {
      const res = await api.testSandbox({ inputs, route_mode: routeMode, live_scrape: liveScrape });
      const list = Array.isArray(res.results) ? res.results : [];
      setResults(list);
      toast.success('沙盒测试完成', `共解析 ${list.length} 条`);
    } catch (err) {
      toast.error('沙盒测试失败', err instanceof Error ? err.message : undefined);
    } finally {
      setRunning(false);
    }
  };

  const applyChip = (chip: (typeof QUICK_CHIPS)[number]) => {
    if (chip.replace) {
      setRawInputs(chip.value);
      return;
    }
    setRawInputs((prev) => {
      const lines = prev.split(/\r?\n/).map((s) => s.trim()).filter(Boolean);
      return lines.includes(chip.value) ? prev : [...lines, chip.value].join('\n');
    });
  };

  return (
    <div
      className="kk-split-2"
      role="tabpanel"
      id="sandbox-rules-panel-sandbox"
      aria-labelledby="sandbox-rules-tab-sandbox"
      data-testid="sandbox-split"
    >
      <SectionCard
        title="测试输入"
        actions={
          <Button size="xs" variant="ghost" onClick={() => setRawInputs('')} disabled={!rawInputs}>
            <Trash2 size={13} aria-hidden="true" />清空
          </Button>
        }
      >
        <div className="kk-stack">
          <textarea
            id="sandbox-inputs"
            rows={9}
            value={rawInputs}
            onChange={(e) => setRawInputs(e.target.value)}
            placeholder="输入文件名或路径，每行一条..."
            aria-label="待测试列表"
            className="kk-textarea kk-mono"
          />

          <div className="rule-token-list" aria-label="快捷样本">
            {QUICK_CHIPS.map((chip) => (
              <button key={chip.label} type="button" className="rule-token-btn" onClick={() => applyChip(chip)}>
                {chip.label}
              </button>
            ))}
          </div>

          <div className="kk-bar">
            <div className="kk-pill-group" role="group" aria-label="路由模式">
              {([['mixed', '混合分流'], ['jav', '日区 JAV'], ['cn', '国产洗名']] as const).map(([mode, label]) => (
                <button
                  key={mode}
                  type="button"
                  aria-pressed={routeMode === mode}
                  className={`kk-pill${routeMode === mode ? ' active' : ''}`}
                  onClick={() => setRouteMode(mode)}
                >
                  {label}
                </button>
              ))}
            </div>
          </div>

          <div className="kk-card-subtle kk-section-body">
            <Toggle checked={liveScrape} onChange={setLiveScrape} label="实时联网刮削 MetaTube" />
          </div>

          <Button variant="primary" loading={running} onClick={() => void handleRunSandbox()}>
            <Play size={14} aria-hidden="true" />运行测试
          </Button>
        </div>
      </SectionCard>

      <SectionCard title="解析结果" actions={<Badge variant="neutral" className="tabular-nums">{results.length} 条</Badge>}>
        {results.length === 0 ? (
          <EmptyState compact icon={<FlaskConical size={20} />} title="等待运行测试" />
        ) : (
          <div className="kk-list" data-testid="sandbox-results-list">
            {results.map((r, idx) => {
              const isJav = (r.media_type || r.type || 'cn').toLowerCase() === 'jav';
              const num = r.number || r.jav_number || '';
              const part = r.part || r.part_label || '';
              const scrapedTitle = r.scraped_title || r.movie?.title || '';
              const cleanTitle = r.clean_title || r.title || '';
              const actors = r.actors ?? r.movie?.actors ?? [];
              const provider = r.provider || r.movie?.provider || '';
              const finalPath = r.target_path || [r.target_dir, r.target_file].filter(Boolean).join('/');
              const errMsg = r.scrape_error || r.error || r.message;

              return (
                <div key={`${r.input}-${idx}`} className="kk-list-row">
                  <div className="kk-list-main kk-stack">
                    <div className="kk-bar-group">
                      <Badge variant={isJav ? 'coral-solid' : 'brand-solid'}>{isJav ? '日区' : '国产'}</Badge>
                      {num ? <Badge variant="coral">{num}</Badge> : null}
                      {r.suffix ? <Badge variant="ok-solid">{r.suffix}</Badge> : null}
                      {part ? <Badge variant="info">{part}</Badge> : null}
                      {r.confidence ? <Badge variant="neutral">{r.confidence}</Badge> : null}
                      {provider ? <Badge variant="brand">{provider}</Badge> : null}
                      <strong className="kk-truncate">{scrapedTitle || cleanTitle || '—'}</strong>
                    </div>

                    <span className="kk-mono kk-bar-meta">{r.input}</span>
                    {actors.length > 0 ? <span className="kk-bar-meta">演员：{actors.join('、')}</span> : null}

                    {finalPath ? (
                      <div className="template-preview-box kk-bar-group">
                        <ArrowRight size={13} aria-hidden="true" />
                        <span className="kk-mono">{finalPath}</span>
                      </div>
                    ) : null}

                    {errMsg ? (
                      <div className="kk-bar-group kk-bar-meta">
                        <Sparkles size={13} aria-hidden="true" />
                        <span>{errMsg}</span>
                      </div>
                    ) : null}
                  </div>
                </div>
              );
            })}
          </div>
        )}
      </SectionCard>
    </div>
  );
}
