import { useCallback, useState } from 'react';
import { Button, Callout, Modal, ProgressBar, Skeleton } from './ui';
import { api } from '../lib/api';
import { actionLabel, phaseLabel } from '../lib/format';
import type { HistoryItem, SystemStatus } from '../types/api';
import { useLibraryRequest } from '../pages/library/useLibraryRequest';

const pageSize = 12;

function PreviewEntry({ item }: { item: HistoryItem }) {
  const ingest = item.action === 'ingested';
  const clean = item.action === 'deleted_no_video';
  const label = ingest ? '将入库' : clean ? '将清理' : actionLabel(item.action);
  return (
    <li className="preview-entry">
      <div className="u-flex u-items-center u-gap-2">
        <span className={clean ? 'badge b-warn' : 'badge'}>{label}</span>
        <strong className="u-break-all">{item.original_name}</strong>
      </div>
      {ingest && item.target_dir && <div className="u-break-all">→ {item.target_dir}</div>}
      {ingest && item.kept_files?.map((file, i) => <div key={i} className="t-meta u-break-all">{file}</div>)}
      {!clean && !ingest && item.message && <div className="t-meta u-break-word">{item.message}</div>}
      {!!item.deleted_files?.length && (
        <details className="u-danger">
          <summary>将清理 {item.deleted_files.length} 个文件</summary>
          {item.deleted_files.map((file, i) => <div key={i} className="u-break-all">{file}</div>)}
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
    <div className="preview-results" data-testid="run-preview-results">
      <ul className="preview-files" key={page}>
        {data.items.map((item) => <PreviewEntry key={item.id} item={item} />)}
      </ul>
      {pages > 1 && (
        <nav className="kk-bar" aria-label="预览分页">
          <Button size="sm" disabled={page === 1} onClick={() => setPage(page - 1)}>上一页</Button>
          {page} / {pages}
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
  return (
    <Modal title="整理预览" onClose={onClose}>
      {running ? (
        <div className="stack" role="status">
          <span>{phaseLabel(status.phase)} · {status.processed} / {status.total || '—'}</span>
          {status.total > 0 && <ProgressBar value={100 * status.processed / status.total} ariaLabel="预览进度" />}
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
