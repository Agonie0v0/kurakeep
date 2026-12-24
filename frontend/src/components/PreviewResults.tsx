import { useCallback, useState } from 'react';
import { Button, Callout, Modal, Skeleton } from './ui';
import { api } from '../lib/api';
import { actionLabel, phaseLabel } from '../lib/format';
import '../styles/organize-progress.css';
import type { HistoryItem, SystemStatus } from '../types/api';
import { useLibraryRequest } from '../pages/library/useLibraryRequest';

const pageSize = 12;

function splitPathLeaf(rawPath: string): { parent: string; leaf: string } {
  const normalized = rawPath.replace(/[\\/]+$/, '');
  if (!normalized) return { parent: '', leaf: rawPath };
  const slashIdx = Math.max(normalized.lastIndexOf('/'), normalized.lastIndexOf('\\'));
  if (slashIdx < 0) return { parent: '', leaf: normalized };
  return {
    parent: normalized.slice(0, slashIdx + 1),
    leaf: normalized.slice(slashIdx + 1),
  };
}

function SegmentedPath({ path }: { path: string }) {
  const { parent, leaf } = splitPathLeaf(path);
  return (
    <span className="prism-path-seg" title={path}>
      {parent ? <span className="prism-path-parent">{parent}</span> : null}
      <span className="prism-path-leaf">{leaf}</span>
    </span>
  );
}

function PreviewEntry({ item }: { item: HistoryItem }) {
  const ingest = item.action === 'ingested';
  const clean = item.action === 'deleted_no_video';
  const label = ingest ? '将入库' : clean ? '将清理' : actionLabel(item.action);
  return (
    <li className="preview-entry prism-preview-entry">
      <div className="u-flex u-items-center u-gap-2 u-wrap">
        <span className={clean ? 'badge b-warn' : ingest ? 'badge b-ok' : 'badge'}>{label}</span>
        <strong className="u-break-all">{item.original_name}</strong>
      </div>
      {ingest && item.target_dir && (
        <div className="prism-preview-target">
          <span className="prism-preview-arrow" aria-hidden="true">→</span>
          <SegmentedPath path={item.target_dir} />
        </div>
      )}
      {ingest && item.kept_files && item.kept_files.length > 0 && (
        <div className="prism-preview-kept">
          {item.kept_files.map((file, i) => (
            <div key={i} className="t-meta u-break-all">
              <SegmentedPath path={file} />
            </div>
          ))}
        </div>
      )}
      {!clean && !ingest && item.message && (
        <div className="t-meta u-break-word">{item.message}</div>
      )}
      {!!item.deleted_files?.length && (
        <details className="u-danger">
          <summary>将清理 {item.deleted_files.length} 个文件</summary>
          {item.deleted_files.map((file, i) => (
            <div key={i} className="t-meta mono u-break-all">{file}</div>
          ))}
        </details>
      )}
    </li>
  );
}

/** A finished preview is read from local history, never by scanning the drive again. */
export function PreviewResults({ runId }: { runId: number }) {
  const [page, setPage] = useState(1);
  const load = useCallback((signal: AbortSignal) => api.queryHistory({
    run_id: runId, page, page_size: pageSize,
  }, signal), [runId, page]);
  const { data, error, reload } = useLibraryRequest(load);
  if (error) return <Callout role="alert" tone="danger" actions={<Button onClick={reload}>重试</Button>}>{error}</Callout>;
  if (!data) return <Skeleton panel />;
  if (!data.total) return <div className="t-meta" role="status">没有可预览的文件</div>;

  const pages = Math.ceil(data.total / pageSize);
  return (
    <div className="preview-results prism-preview-wrap crystal-lens" data-testid="run-preview-results">
      <ul className="preview-files prism-preview-list" key={page}>
        {data.items.map((item) => <PreviewEntry key={item.id} item={item} />)}
      </ul>
      {pages > 1 && (
        <nav className="kk-bar prism-preview-pager" aria-label="预览分页">
          <Button size="sm" disabled={page === 1} onClick={() => setPage(page - 1)}>上一页</Button>
          <span className="stitch-pill mono tnum">{page} / {pages}</span>
          <Button size="sm" disabled={page === pages} onClick={() => setPage(page + 1)}>下一页</Button>
        </nav>
      )}
    </div>
  );
}

export function PreviewDialog({ runId, status, onClose }: {
  runId: number;
  status: SystemStatus | null;
  onClose: () => void;
}) {
  const running = status?.running && status.current_run_id === runId;
  const pct =
    running && status.total > 0
      ? Math.max(0, Math.min(100, Math.round((100 * status.processed) / status.total)))
      : 0;
  return (
    <Modal title="整理预览" onClose={onClose}>
      {running ? (
        <div className="stack" role="status">
          <div className="u-flex u-items-center u-between u-gap-2">
            <span className="t-item">{phaseLabel(status.phase)}</span>
            <span className="stitch-pill mono tnum">
              {status.processed} / {status.total || '—'}
            </span>
          </div>
          {status.total > 0 ? (
            <div
              className="prism-prog-track"
              role="progressbar"
              aria-label="预览进度"
              aria-valuemin={0}
              aria-valuemax={100}
              aria-valuenow={pct}
            >
              <i className="prism-prog-fill" style={{ width: `${Math.max(4, pct)}%` }} />
            </div>
          ) : null}
        </div>
      ) : (
        <>
          {status?.last_error && <Callout role="alert" tone="danger">{status.last_error}</Callout>}
          <PreviewResults runId={runId} />
        </>
      )}
    </Modal>
  );
}
