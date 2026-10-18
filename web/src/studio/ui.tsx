import {type ReactNode} from 'react';
import {statusLabel, platformLabel} from '../studio-model';
import type {Device, WorkspaceSummaryRow} from './contracts';
import type {useHistory} from './history';
export function Status({value}: {value: string | undefined}) {
  return (
    <span className={'status status-' + (value ?? 'unknown')}>
      <i />
      {value ? (statusLabel[value] ?? value) : '待核对'}
    </span>
  );
}
export function Panel({
  title,
  description,
  actions,
  children,
  className = ''
}: {
  title?: string;
  description?: string;
  actions?: ReactNode;
  children: ReactNode;
  className?: string;
}) {
  return (
    <section className={'panel ' + className}>
      {title && (
        <header className="panel-heading">
          <div>
            <h2>{title}</h2>
            {description && <p>{description}</p>}
          </div>
          {actions}
        </header>
      )}
      {children}
    </section>
  );
}
export function Empty({
  title,
  description,
  action
}: {
  title: string;
  description?: string;
  action?: ReactNode;
}) {
  return (
    <div className="empty-state">
      <span className="empty-symbol" aria-hidden="true">
        ◇
      </span>
      <strong>{title}</strong>
      {description && <p>{description}</p>}
      {action}
    </div>
  );
}
export function Json({value}: {value: unknown}) {
  return <pre className="json">{JSON.stringify(value, null, 2)}</pre>;
}
export function Details({title, value}: {title: string; value: unknown}) {
  return (
    <details className="technical-details">
      <summary>{title}</summary>
      <Json value={value} />
    </details>
  );
}
export function DateTime({value}: {value?: string}) {
  return <>{value && Number.isFinite(Date.parse(value)) ? new Date(value).toLocaleString() : '—'}</>;
}
export function DeviceSelect({
  devices,
  platform,
  value,
  onChange,
  label = '目标设备',
  allowOffline = false
}: {
  devices: Device[];
  platform?: string;
  value: string;
  onChange: (id: string) => void;
  label?: string;
  allowOffline?: boolean;
}) {
  return (
    <label>
      {label}
      <select value={value} onChange={(event) => onChange(event.target.value)}>
        <option value="">请选择设备</option>
        {devices
          .filter((device) => !platform || device.platform === platform)
          .map((device) => (
            <option key={device.id} value={device.id} disabled={!allowOffline && device.status !== 'device'}>
              {device.name} · {platformLabel[device.platform]} · {statusLabel[device.status] ?? device.status}
            </option>
          ))}
      </select>
    </label>
  );
}
export function HistoryBrowser({
  history,
  selected,
  onSelect,
  empty = '还没有保存的记录'
}: {
  history: ReturnType<typeof useHistory>;
  selected?: string;
  onSelect: (row: WorkspaceSummaryRow) => void;
  empty?: string;
}) {
  return (
    <div className="history-browser">
      <label className="search-field">
        搜索
        <input
          aria-label="搜索历史记录"
          value={history.query}
          onChange={(event) => history.setQuery(event.target.value)}
          placeholder="名称、标题或 ID"
        />
      </label>
      <div className="list-caption">
        <span>{history.total} 条记录</span>
        {history.loading && <span>读取中…</span>}
      </div>
      {history.error && (
        <div role="alert" className="error">
          {history.error}
        </div>
      )}
      <div className="record-list">
        {history.items.map((row) => (
          <button
            type="button"
            className={selected === row.id ? 'selected' : ''}
            key={row.id}
            onClick={() => onSelect(row)}
          >
            <div>
              <strong>{row.title ?? row.name ?? row.id}</strong>
              {row.verdict && <Status value={row.verdict} />}
            </div>
            <small>
              {row.platform ? platformLabel[row.platform] + ' · ' : ''}
              {row.id}
            </small>
            <span className="record-date">
              <DateTime value={row.createdAt ?? row.startedAt ?? row.updatedAt} />
            </span>
          </button>
        ))}
      </div>
      {!history.items.length && !history.loading && <Empty title={empty} />}
      <footer className="list-footer">
        <span>
          已读 {history.items.length} / {history.total}
        </span>
        {history.hasMore && (
          <button className="secondary" disabled={history.loading} onClick={() => void history.loadMore()}>
            加载更多
          </button>
        )}
      </footer>
    </div>
  );
}
