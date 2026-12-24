import { Button, Panel } from '../../components/ui';
import { formatRouteLabel, useCategories } from '../../lib/categories';
import type { InboxInfo } from '../../types/api';
import type { RouteFilter } from './types';

export interface InboxSourceBoardProps {
  inboxes: InboxInfo[];
  routeFilter: RouteFilter;
  onSelectRoute: (route: RouteFilter) => void;
  onOpenExplorer: () => void;
}

function isRouteFilter(route: string): route is Exclude<RouteFilter, 'all'> {
  return route.trim().length > 0;
}

/** 「收件箱来源」面板：各路由收件箱路径与待处理数，点击行可按来源筛选列表 */
export function InboxSourceBoard({
  inboxes,
  routeFilter,
  onSelectRoute,
  onOpenExplorer,
}: InboxSourceBoardProps) {
  const { categories } = useCategories();
  return (
    <Panel
      className="prism-glass-panel"
      title="收件箱来源"
      flush
      actions={
        <Button size="sm" variant="ghost" onClick={onOpenExplorer}>
          云盘文件
        </Button>
      }
    >
      {inboxes.length === 0 ? (
        <div className="t-meta u-p-5 u-center-text">
          暂无收件箱分区。Article 创建板块和分类目录后，刷新即可查看。
        </div>
      ) : (
        <div className="prism-inbox-source-list">
          {inboxes.map((box, idx) => {
            const clickable = isRouteFilter(box.route) ? box.route : null;
            const isActive = clickable !== null && routeFilter === clickable;
            const hasError = Boolean(box.error);
            const content = (
              <>
                <div className="row-main u-min-w-0">
                  <div className="t-item trunc">{formatRouteLabel(categories, box.route)}</div>
                  <div
                    className="t-meta mono trunc"
                    title={box.error ? `${box.ref} · ${box.error}` : box.ref}
                  >
                    {box.error || box.ref || '—'}
                  </div>
                </div>
                <span className={`badge ${hasError ? 'b-danger' : box.count > 0 ? 'b-warn' : 'b-ok'}`}>
                  {hasError ? '异常' : box.count > 0 ? `${box.count}` : '已清'}
                </span>
              </>
            );
            const key = `${box.route}-${box.id || box.ref}-${idx}`;
            return clickable ? (
              <button
                key={key}
                type="button"
                className={`prism-source-item${isActive ? ' sel' : ''}`}
                aria-pressed={isActive}
                title={isActive ? '点击取消筛选' : '点击按此来源筛选'}
                onClick={() => onSelectRoute(isActive ? 'all' : clickable)}
              >
                {content}
              </button>
            ) : (
              <div key={key} className="prism-source-item">
                {content}
              </div>
            );
          })}
        </div>
      )}
    </Panel>
  );
}
