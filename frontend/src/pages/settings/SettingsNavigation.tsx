import { settingsDestinations } from '../../lib/settings-navigation';

type Destination = (typeof settingsDestinations)[number];
const groups = [...new Set(settingsDestinations.map((item) => item.group))];

interface Props {
  activeItem: Destination;
  indicators: Record<string, boolean>;
  onSelect: (tab: Destination['tab'], sub?: Destination['sub']) => void;
}

export function SettingsNavigation({ activeItem, indicators, onSelect }: Props) {
  return (
    <>
      <nav
        className="settings-anchor-nav"
        aria-label="系统设置分类"
        data-testid="settings-category-rail"
      >
        <div className="settings-destinations">
          {settingsDestinations.map((item, index) => {
            const Icon = item.icon;
            const active = activeItem.key === item.key;
            const showGroup = item.group !== settingsDestinations[index - 1]?.group;
            return (
              <div key={item.key}>
                {showGroup ? (
                  <div className="settings-group-name">{item.group}</div>
                ) : null}
                <button
                  type="button"
                  id={`settings-tab-${item.key}`}
                  className="settings-anchor-btn"
                  aria-current={active ? 'page' : undefined}
                  data-testid={`settings-rail-${item.key}`}
                  onClick={() => onSelect(item.tab, item.sub)}
                >
                  <Icon
                    size={15}
                    className="settings-anchor-icon"
                    aria-hidden="true"
                  />
                  <span className="settings-anchor-text">{item.label}</span>
                  {indicators[item.key] ? (
                    <span
                      className={`settings-anchor-dot${
                        item.key === 'account' ? ' is-danger' : ''
                      }`}
                      aria-hidden="true"
                    />
                  ) : null}
                </button>
              </div>
            );
          })}
        </div>
      </nav>

      <select
        className="settings-mobile-picker"
        aria-label="选择设置项"
        value={activeItem.key}
        onChange={(event) => {
          const item = settingsDestinations.find(
            (entry) => entry.key === event.target.value,
          );
          if (item) onSelect(item.tab, item.sub);
        }}
      >
        {groups.map((group) => (
          <optgroup label={group} key={group}>
            {settingsDestinations
              .filter((item) => item.group === group)
              .map((item) => (
                <option key={item.key} value={item.key}>
                  {item.label}
                  {indicators[item.key] ? ' •' : ''}
                </option>
              ))}
          </optgroup>
        ))}
      </select>
    </>
  );
}
