import { useEffect, useState } from 'react';
import { AlertTriangle, FileText, Save } from 'lucide-react';
import { useToast } from '../../components/Toast';
import { Button, Callout, InlineRow, Modal, Skeleton } from '../../components/ui';
import { api } from '../../lib/api';
import { formatBytes } from '../../lib/format';
import type { SubtitleFileView, SubtitlePreview } from '../../types/api';

export interface SubtitleEditorModalProps {
  open: boolean;
  itemId: number;
  subtitle: SubtitleFileView | null;
  onClose: () => void;
  onSaved: (updated: SubtitleFileView) => void;
}

export function SubtitleEditorModal({
  open,
  itemId,
  subtitle,
  onClose,
  onSaved,
}: SubtitleEditorModalProps) {
  const toast = useToast();
  const [loading, setLoading] = useState(false);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState('');
  const [preview, setPreview] = useState<SubtitlePreview | null>(null);
  const [text, setText] = useState('');

  useEffect(() => {
    if (!open || !subtitle) return;
    let cancelled = false;
    setLoading(true);
    setError('');
    setPreview(null);
    void api
      .getMediaSubtitle(itemId, subtitle.id, 3000)
      .then((res) => {
        if (cancelled) return;
        setPreview(res);
        setText(
          res.truncated && Array.isArray(res.lines) && res.lines.length > 0
            ? res.lines.join('\n')
            : (res.text ?? (Array.isArray(res.lines) ? res.lines.join('\n') : '')),
        );
      })
      .catch((err) => {
        if (cancelled) return;
        setError(err instanceof Error ? err.message : '读取字幕内容失败');
      })
      .finally(() => {
        if (!cancelled) setLoading(false);
      });
    return () => {
      cancelled = true;
    };
  }, [open, itemId, subtitle]);

  const isTruncated = Boolean(preview?.truncated);

  const handleSave = async () => {
    if (!subtitle || preview?.truncated) return;
    setSaving(true);
    try {
      const updated = await api.updateMediaSubtitle(itemId, subtitle.id, text);
      toast.success('字幕已保存并转为 UTF-8');
      onSaved(updated);
      onClose();
    } catch (err) {
      toast.error('保存字幕失败', err instanceof Error ? err.message : undefined);
    } finally {
      setSaving(false);
    }
  };

  return (
    <Modal
      open={open}
      onClose={saving ? undefined : onClose}
      title={`字幕预览与编辑 · ${subtitle?.file_name || ''}`}
      className="media-modal-wide"
      heading={
        <InlineRow gap="2" className="u-min-w-0">
          <FileText size={17} className="u-accent" aria-hidden="true" />
          <h2 className="trunc">{subtitle?.file_name || '编辑字幕'}</h2>
        </InlineRow>
      }
      footer={
        <>
          <Button variant="secondary" onClick={onClose} disabled={saving}>
            取消
          </Button>
          <Button
            variant="primary"
            loading={saving}
            disabled={loading || Boolean(error) || isTruncated}
            onClick={() => void handleSave()}
            data-testid="media-subtitle-save-btn"
          >
            <Save size={14} aria-hidden="true" />
            保存字幕 (UTF-8)
          </Button>
        </>
      }
    >
      {loading ? (
        <div className="u-grid u-gap-2">
          <Skeleton size="row" />
          <Skeleton size="tall" />
        </div>
      ) : error ? (
        <Callout tone="danger" title="无法加载字幕文件">
          {error}
        </Callout>
      ) : (
        <div className="u-grid u-gap-3">
          {isTruncated ? (
            <Callout
              tone="danger"
              icon={<AlertTriangle size={16} />}
              title="字幕超过 3000 行，仅支持截断预览（已禁止全量保存）"
              data-testid="media-subtitle-truncated-callout"
            >
              该字幕共 {preview?.total_lines ?? '3000+'} 行，当前仅预览前 3000 行内容。为防止保存截断内容覆盖并销毁原始字幕文件，已禁用保存按钮。
            </Callout>
          ) : null}

          {preview ? (
            <InlineRow gap="2" wrap>
              <span className="badge mono">编码 {preview.encoding || 'UTF-8'}</span>
              <span className="badge mono">格式 {preview.format || subtitle?.format || '—'}</span>
              <span className="badge tnum">共 {preview.total_lines} 行</span>
              <span className="badge tnum">{preview.cues} 条对白</span>
              {subtitle?.size ? (
                <span className="badge tnum">{formatBytes(subtitle.size)}</span>
              ) : null}
            </InlineRow>
          ) : null}

          <textarea
            className="media-subtitle-editor"
            aria-label="字幕内容编辑器"
            data-testid="media-subtitle-textarea"
            value={text}
            readOnly={isTruncated}
            onChange={(e) => setText(e.target.value)}
            spellCheck={false}
          />
        </div>
      )}
    </Modal>
  );
}
