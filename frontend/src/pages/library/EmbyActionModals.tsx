import { useEffect, useState } from 'react';
import { AlertTriangle } from 'lucide-react';
import { useToast } from '../../components/Toast';
import { Button, Modal } from '../../components/ui';
import { api } from '../../lib/api';
import type {
  EmbyBrowseItem,
  EmbyDeleteItemResponse,
  EmbyRefreshResponse,
} from '../../types/api';

const CONTAINER_TYPES = new Set([
  'Folder',
  'CollectionFolder',
  'BoxSet',
  'UserView',
  'Series',
  'Season',
]);

const NON_DELETABLE_TYPES = new Set([
  'CollectionFolder',
  'UserView',
  'Person',
]);

/** 返回 Emby 条目类型对应的简体中文可读名称。 */
export function embyItemKindLabel(item: EmbyBrowseItem): string {
  switch (item.type) {
    case 'Series':
      return '剧集系列';
    case 'Season':
      return '剧集季';
    case 'Episode':
      return '单集';
    case 'Folder':
      return '文件夹';
    case 'BoxSet':
      return '合集';
    case 'CollectionFolder':
    case 'UserView':
      return '媒体分库';
    default:
      return '影片';
  }
}

/** 判断该 Emby 条目是否允许执行原生删除操作（分库根视图与演员不允许直接删除）。 */
export function isEmbyDeletableItem(item: EmbyBrowseItem): boolean {
  if (!item?.id) return false;
  return !NON_DELETABLE_TYPES.has(item.type || '');
}

/** 判断该 Emby 条目是否属于可下钻浏览的容器节点。 */
export function isEmbyContainerItem(item: EmbyBrowseItem): boolean {
  return Boolean(item.is_folder) || CONTAINER_TYPES.has(item.type || '');
}

/** 按条目类型生成删除按钮/菜单项文案。 */
export function embyDeleteActionLabel(
  item: EmbyBrowseItem,
  style: 'full' | 'crumb' | 'drawer' = 'full',
): string {
  switch (item.type) {
    case 'Folder':
      return style === 'crumb' ? '删除此文件夹' : '删除文件夹';
    case 'Series':
      if (style === 'crumb') return '删除此系列';
      if (style === 'drawer') return '删除系列';
      return '删除剧集系列';
    case 'Season':
      return style === 'crumb' ? '删除此季' : '删除整季';
    case 'BoxSet':
      return style === 'crumb' ? '删除此合集' : '删除合集';
    case 'Episode':
      return style === 'crumb' ? '删除此单集' : '删除单集';
    default:
      if (style === 'crumb') return '删除此影片';
      if (style === 'drawer') return '删除条目';
      return '删除影片';
  }
}

function embyDeleteModalCopy(item: EmbyBrowseItem): {
  title: string;
  warning: string;
} {
  switch (item.type) {
    case 'Folder':
      return {
        title: '删除 Emby 文件夹',
        warning:
          '该操作将删除整个文件夹及其内部所有媒体条目，并调用 Emby 原生接口移除其本地映射目录/文件（如 .strm 或本地视频文件）。',
      };
    case 'Series':
      return {
        title: '删除 Emby 剧集系列',
        warning:
          '该操作将删除整个剧集系列（包含全部季与所有分集），并调用 Emby 原生接口移除对应的本地映射目录/文件。',
      };
    case 'Season':
      return {
        title: '删除 Emby 整季',
        warning:
          '该操作将删除该季及其下所有分集，并调用 Emby 原生接口移除对应的本地映射目录/文件。',
      };
    case 'BoxSet':
      return {
        title: '删除 Emby 合集',
        warning:
          '该操作将调用 Emby 原生删除接口，移除此合集条目及其关联的本地映射文件。',
      };
    case 'Episode':
      return {
        title: '删除 Emby 单集',
        warning:
          '该操作会调用 Emby 原生删除接口，将该单集从 Emby 移除并删除其本地映射文件（如 .strm 或本地视频文件）。',
      };
    default:
      return {
        title: '删除 Emby 影片',
        warning:
          '该操作会调用 Emby 原生删除接口，将此影片从 Emby 移除并删除其本地映射文件（如 .strm 或本地视频文件）。',
      };
  }
}

/** 静默补充缺失的 path 与 child_count，不阻塞弹窗操作。 */
function useHydratedEmbyItem(open: boolean, item: EmbyBrowseItem | null): EmbyBrowseItem | null {
  const [hydrated, setHydrated] = useState<EmbyBrowseItem | null>(null);
  const itemId = item?.id || '';
  const needsDetail = Boolean(
    open &&
      item &&
      (!item.path || (isEmbyContainerItem(item) && item.child_count === undefined)),
  );

  useEffect(() => {
    setHydrated(null);
    if (!needsDetail || !itemId) return;
    let cancelled = false;
    void api
      .getEmbyItemDetail(itemId)
      .then((res) => {
        if (!cancelled && res.item && res.item.id === itemId) {
          setHydrated(res.item);
        }
      })
      .catch(() => {});
    return () => {
      cancelled = true;
    };
  }, [needsDetail, itemId]);

  if (!item) return null;
  if (hydrated && hydrated.id === item.id) {
    return { ...item, ...hydrated };
  }
  return item;
}

export interface EmbyRefreshMetadataModalProps {
  open: boolean;
  item: EmbyBrowseItem | null;
  onClose: () => void;
  onRefreshed?: (item: EmbyBrowseItem, res: EmbyRefreshResponse) => void;
}

export function EmbyRefreshMetadataModal({
  open,
  item,
  onClose,
  onRefreshed,
}: EmbyRefreshMetadataModalProps) {
  const toast = useToast();
  const [replaceMetadata, setReplaceMetadata] = useState(false);
  const [replaceImages, setReplaceImages] = useState(false);
  const [submitting, setSubmitting] = useState(false);

  const displayItem = useHydratedEmbyItem(open, item);

  useEffect(() => {
    if (open) {
      setReplaceMetadata(false);
      setReplaceImages(false);
      setSubmitting(false);
    }
  }, [open, item?.id]);

  if (!displayItem) return null;

  const isContainer = isEmbyContainerItem(displayItem);
  const kindLabel = embyItemKindLabel(displayItem);
  const title = (displayItem.name || displayItem.original_title || displayItem.id).trim();
  const childCount =
    typeof displayItem.child_count === 'number' && displayItem.child_count > 0
      ? displayItem.child_count
      : 0;

  const handleConfirm = async () => {
    if (submitting) return;
    setSubmitting(true);
    try {
      const res = await api.refreshEmbyItem(displayItem.id, {
        replace_metadata: replaceMetadata,
        replace_images: replaceImages,
      });
      toast.success(
        '已触发 Emby 元数据刷新',
        res.message ||
          (isContainer
            ? `Emby 正在后台递归刷新该${kindLabel}下的全部条目`
            : 'Emby 正在后台更新，稍后将自动刷新'),
      );
      onClose();
      onRefreshed?.(displayItem, res);
    } catch (err) {
      toast.error(
        '触发 Emby 元数据刷新失败',
        err instanceof Error ? err.message : undefined,
      );
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <Modal
      open={open}
      title={isContainer ? `刷新 Emby ${kindLabel}元数据` : '刷新 Emby 元数据'}
      className="emby-action-modal"
      close={submitting ? undefined : onClose}
      footer={
        <>
          <Button size="sm" disabled={submitting} onClick={onClose}>
            取消
          </Button>
          <Button
            size="sm"
            variant="primary"
            loading={submitting}
            disabled={submitting}
            onClick={() => void handleConfirm()}
            data-testid="emby-refresh-confirm-btn"
          >
            确认刷新
          </Button>
        </>
      }
    >
      <div className="emby-action-modal-body">
        <p className="emby-modal-lead">
          {isContainer
            ? `默认仅扫描补全缺失的元数据与图片；对${kindLabel}执行刷新时，Emby 会递归刷新其内部所有媒体条目。如需强制覆盖，请勾选下方选项：`
            : '默认仅扫描补全缺失的元数据与图片；如需强制重新拉取，请勾选下方选项：'}
        </p>

        <div className="emby-modal-target">
          <div className="emby-modal-target-head">
            <span className="badge b-accent">{kindLabel}</span>
            <span className="emby-modal-target-title">{title}</span>
            {childCount > 0 ? (
              <span className="badge tnum">包含 {childCount} 项</span>
            ) : null}
          </div>
          {displayItem.path ? (
            <div className="emby-modal-target-path mono">{displayItem.path}</div>
          ) : null}
        </div>

        <div className="emby-modal-options">
          <label className="emby-modal-option">
            <input
              type="checkbox"
              checked={replaceMetadata}
              disabled={submitting}
              onChange={(e) => setReplaceMetadata(e.target.checked)}
              data-testid="emby-refresh-replace-metadata"
            />
            <span className="emby-modal-option-copy">
              <strong>强制替换已有元数据</strong>
              <span>重新从刮削源覆盖标题、简介、标签与演职员信息</span>
            </span>
          </label>

          <label className="emby-modal-option">
            <input
              type="checkbox"
              checked={replaceImages}
              disabled={submitting}
              onChange={(e) => setReplaceImages(e.target.checked)}
              data-testid="emby-refresh-replace-images"
            />
            <span className="emby-modal-option-copy">
              <strong>强制替换已有图片</strong>
              <span>重新下载并覆盖 Emby 中的海报、背景图与缩略图</span>
            </span>
          </label>
        </div>
      </div>
    </Modal>
  );
}

export interface EmbyDeleteItemModalProps {
  open: boolean;
  item: EmbyBrowseItem | null;
  onClose: () => void;
  onDeleted?: (itemId: string, res: EmbyDeleteItemResponse) => void;
}

export function EmbyDeleteItemModal({
  open,
  item,
  onClose,
  onDeleted,
}: EmbyDeleteItemModalProps) {
  const toast = useToast();
  const [cleanKuraKeep, setCleanKuraKeep] = useState(true);
  const [deleteCloudSource, setDeleteCloudSource] = useState(false);
  const [submitting, setSubmitting] = useState(false);

  const displayItem = useHydratedEmbyItem(open, item);

  useEffect(() => {
    if (open) {
      setCleanKuraKeep(true);
      setDeleteCloudSource(false);
      setSubmitting(false);
    }
  }, [open, item?.id]);

  if (!displayItem) return null;

  const isContainer = isEmbyContainerItem(displayItem);
  const kindLabel = embyItemKindLabel(displayItem);
  const copy = embyDeleteModalCopy(displayItem);
  const title = (displayItem.name || displayItem.original_title || displayItem.id).trim();
  const childCount =
    typeof displayItem.child_count === 'number' && displayItem.child_count > 0
      ? displayItem.child_count
      : 0;

  const handleConfirm = async () => {
    if (submitting) return;
    setSubmitting(true);
    try {
      const res = await api.deleteEmbyItem(displayItem.id, {
        clean_kurakeep: cleanKuraKeep,
        delete_cloud_source: deleteCloudSource,
      });
      const summaryParts: string[] = [];
      if ((res.strm_deleted ?? 0) > 0) {
        summaryParts.push(`已删本地 STRM ${res.strm_deleted} 项`);
      }
      if (res.kurakeep_cleaned > 0) {
        summaryParts.push(`已清理 KuraKeep 索引 ${res.kurakeep_cleaned} 条`);
      } else if (cleanKuraKeep && (res.strm_deleted ?? 0) === 0) {
        summaryParts.push('无匹配 KuraKeep 索引需清理');
      }
      if (res.cloud_deleted) {
        summaryParts.push('云盘源文件已删除');
      }
      if (!res.emby_deleted && res.emby_refresh_triggered) {
        summaryParts.push('已触发 Emby 扫库移除');
      }
      const warnings = Array.isArray(res.warnings) ? res.warnings.filter(Boolean) : [];
      if (warnings.length > 0) {
        summaryParts.push(`说明：${warnings.join('；')}`);
      }
      const detailText = summaryParts.join(' · ') || undefined;
      if (!res.emby_deleted && res.emby_refresh_triggered) {
        toast.success(`已通过 KuraKeep 删除${kindLabel}并触发 Emby 扫库`, detailText);
      } else if (warnings.length > 0) {
        toast.warning(`已从 Emby 删除${kindLabel}（含部分提示）`, detailText);
      } else {
        toast.success(`已从 Emby 删除${kindLabel}`, detailText);
      }
      onClose();
      onDeleted?.(displayItem.id, res);
    } catch (err) {
      toast.error(
        `删除 Emby ${kindLabel}失败`,
        err instanceof Error
          ? err.message
          : '请检查 Emby 账户删除权限或媒体目录是否只读挂载',
      );
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <Modal
      open={open}
      title={copy.title}
      className="emby-action-modal"
      close={submitting ? undefined : onClose}
      footer={
        <>
          <Button size="sm" disabled={submitting} onClick={onClose}>
            取消
          </Button>
          <Button
            size="sm"
            variant="danger"
            loading={submitting}
            disabled={submitting}
            onClick={() => void handleConfirm()}
            data-testid="emby-delete-confirm-btn"
          >
            {submitting ? '正在删除…' : '确认删除'}
          </Button>
        </>
      }
    >
      <div className="emby-action-modal-body">
        <div className="emby-modal-warning" role="alert">
          <AlertTriangle size={16} aria-hidden="true" />
          <span>{copy.warning}</span>
        </div>

        <div className="emby-modal-target">
          <div className="emby-modal-target-head">
            <span className="badge b-danger">{kindLabel}</span>
            <span className="emby-modal-target-title">{title}</span>
            {childCount > 0 ? (
              <span className="badge b-warn tnum">包含 {childCount} 项</span>
            ) : null}
          </div>
          <div className="emby-modal-target-path mono">
            {displayItem.path || `Emby ID: ${displayItem.id}`}
          </div>
        </div>

        <div className="emby-modal-options">
          <label className="emby-modal-option">
            <input
              type="checkbox"
              checked={cleanKuraKeep}
              disabled={submitting}
              onChange={(e) => setCleanKuraKeep(e.target.checked)}
              data-testid="emby-delete-clean-kurakeep"
            />
            <span className="emby-modal-option-copy">
              <strong>
                {isContainer
                  ? '同时清理 KuraKeep 对应入库索引与本地 STRM（同步清理子目录索引与 STRM 目录）'
                  : '同时清理 KuraKeep 对应入库索引与本地 STRM'}
              </strong>
              <span>
                {isContainer
                  ? '容器级将同步清理其子目录索引与本地 STRM 目录，防止下次 STRM 同步后重新出现'
                  : '防止下次 STRM 同步后重新出现'}
              </span>
            </span>
          </label>

          <label className="emby-modal-option is-danger">
            <input
              type="checkbox"
              checked={deleteCloudSource}
              disabled={submitting}
              onChange={(e) => setDeleteCloudSource(e.target.checked)}
              data-testid="emby-delete-cloud-source"
            />
            <span className="emby-modal-option-copy">
              <strong>同时删除云盘源文件（不可恢复，谨慎勾选）</strong>
              <span>将直接删除云盘/底层存储中的原始媒体文件，删除后无法恢复</span>
            </span>
          </label>
        </div>
      </div>
    </Modal>
  );
}
