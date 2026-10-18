import {useEffect, useMemo, useRef, useState, type ReactNode} from 'react';
import {Icon, type IconName} from './studio-icons';
import {commandItems, initialProject, navigationSections, platformLabel, tabMeta} from './studio-model';
import {useWorkspace} from './studio/workspace';

export function StudioShell({children}: {children: ReactNode}) {
  const workspace = useWorkspace(),
    {
      route,
      navigate,
      project,
      projects,
      invalidProjects,
      chooseProject,
      data,
      devices,
      selectedDevice,
      connection,
      preferences
    } = workspace;
  const [commandOpen, setCommandOpen] = useState(false),
    [query, setQuery] = useState('');
  const dialog = useRef<HTMLDialogElement>(null),
    trigger = useRef<HTMLButtonElement>(null);
  useEffect(() => {
    const onKey = (event: KeyboardEvent) => {
      if (!preferences.shortcuts) return;
      if ((event.metaKey || event.ctrlKey) && event.key.toLowerCase() === 'k') {
        event.preventDefault();
        setCommandOpen(true);
      }
      if ((event.metaKey || event.ctrlKey) && event.key === 'Enter') {
        event.preventDefault();
        navigate('run');
      }
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [preferences.shortcuts, navigate]);
  useEffect(() => {
    if (commandOpen) {
      dialog.current?.showModal();
    } else if (dialog.current?.open) {
      dialog.current.close();
      trigger.current?.focus();
    }
  }, [commandOpen]);
  const commands = useMemo(() => {
    const items: {id: string; label: string; detail: string; icon: IconName; action: () => void}[] =
      commandItems.map((item) => ({
        id: item.key,
        label: item.label,
        detail: '打开页面',
        icon: item.icon,
        action: () => navigate(item.key)
      }));
    for (const plan of data?.plans ?? [])
      items.push({
        id: plan.id,
        label: plan.title ?? plan.id,
        detail: '最近方案',
        icon: 'plan',
        action: () => navigate('run', plan.id)
      });
    for (const device of devices)
      items.push({
        id: device.id,
        label: device.name,
        detail: platformLabel[device.platform] + ' 设备',
        icon: 'devices',
        action: () => {
          workspace.setDeviceId(device.id);
          navigate('devices');
        }
      });
    const needle = query.trim().toLowerCase();
    return items
      .filter((item) => !needle || `${item.label} ${item.detail} ${item.id}`.toLowerCase().includes(needle))
      .slice(0, 30);
  }, [data?.plans, devices, query, navigate, workspace.setDeviceId]);
  const meta = tabMeta[route.tab];
  return (
    <div className="studio-shell">
      <aside className="studio-sidebar">
        <div className="studio-brand">
          <img src="./vilox-icon.png" alt="" />
          <div>
            <strong>Vilox</strong>
            <small>移动测试工作台</small>
          </div>
        </div>
        <label className="project-switcher">
          <span>当前项目</span>
          <select
            value={projects.some((item) => item.id === project.id) ? project.id : ''}
            onChange={(event) =>
              chooseProject(projects.find((item) => item.id === event.target.value) ?? initialProject)
            }
          >
            <option value="">新建项目</option>
            {projects.map((item) => (
              <option key={item.id} value={item.id}>
                {item.name} · {platformLabel[item.platform]}
              </option>
            ))}
            {invalidProjects.map((item) => (
              <option key={'invalid-project-' + item.index} value={item.id ?? ''} disabled>
                {item.name ?? item.id ?? '无名称项目'} · 配置需要更新
              </option>
            ))}
          </select>
        </label>
        <nav aria-label="主导航" className="studio-nav">
          {navigationSections.map((section) => (
            <div key={section.label}>
              <span className="nav-label">{section.label}</span>
              {section.items.map((item) => (
                <button
                  type="button"
                  key={item.key}
                  aria-current={route.tab === item.key ? 'page' : undefined}
                  className={route.tab === item.key ? 'active' : ''}
                  onClick={() => navigate(item.key)}
                >
                  <Icon name={item.icon} />
                  <span>{item.label}</span>
                  {item.key === 'run' && Boolean(data?.activeOperations.length) && (
                    <em>{data?.activeOperations.length}</em>
                  )}
                </button>
              ))}
            </div>
          ))}
        </nav>
        <footer className="studio-sidebar-footer">
          <button className={route.tab === 'settings' ? 'active' : ''} onClick={() => navigate('settings')}>
            <Icon name="settings" />
            <span>项目与设置</span>
          </button>
          <div className={'service-indicator ' + connection}>
            <i />
            <div>
              <strong>
                {connection === 'ready'
                  ? '已连接本机服务'
                  : connection === 'error'
                    ? '服务状态读取失败'
                    : '正在连接服务'}
              </strong>
              <small>
                {data ? `Vilox ${data.product.version} · API ${data.product.apiVersion}` : '等待服务身份'}
              </small>
            </div>
          </div>
        </footer>
      </aside>
      <div className="studio-main">
        <header className="studio-topbar">
          <div className="studio-breadcrumb">
            <span>{meta.eyebrow}</span>
            <h1>{meta.title}</h1>
          </div>
          <div className="studio-actions">
            <button className="command-trigger" ref={trigger} onClick={() => setCommandOpen(true)}>
              <Icon name="search" />
              <span>搜索与跳转</span>
              {preferences.shortcuts && <kbd>⌘ K</kbd>}
            </button>
            <button
              className="icon-button"
              aria-label="刷新工作区"
              disabled={Boolean(workspace.busy)}
              onClick={() => void workspace.run('刷新工作区', () => workspace.refresh(true))}
            >
              <Icon name="refresh" />
            </button>
            <button className="primary" onClick={() => navigate('run')}>
              <Icon name="play" />
              开始运行
            </button>
          </div>
        </header>
        <div className="studio-context">
          <span>{project.name || '尚未选择项目'}</span>
          <code>{project.appId || '请先配置 App'}</code>
          <span className="context-platform">{platformLabel[project.platform]}</span>
          <button onClick={() => navigate('devices')}>
            <Icon name="devices" size={13} />
            {selectedDevice?.name ?? '选择目标设备'}
          </button>
        </div>
        <main className="studio-page">
          <p className="page-description">{meta.description}</p>
          {invalidProjects.length > 0 && (
            <div className="warning" role="status">
              <strong>{invalidProjects.length} 个历史项目需要更新配置</strong>
              <p>
                以下项目暂不可选择，有效项目和设备可继续使用。历史记录保持原样，请核对列出的字段后更新配置。
              </p>
              <details>
                <summary>查看项目与字段</summary>
                <ul>
                  {invalidProjects.map((item) => (
                    <li key={item.index}>
                      <strong>{item.name ?? item.id ?? `第 ${item.index + 1} 条项目记录`}</strong>
                      {item.id && (
                        <>
                          {' '}· <code>{item.id}</code>
                        </>
                      )}
                      <ul>
                        {item.problems.map((problem, index) => (
                          <li key={index}>
                            <code>{problem.field}</code>：{problem.message}
                          </li>
                        ))}
                      </ul>
                    </li>
                  ))}
                </ul>
              </details>
            </div>
          )}
          {workspace.storageError && (
            <div className="warning" role="alert">
              {workspace.storageError}
            </div>
          )}
          {workspace.error && (
            <div className="error global-feedback" role="alert">
              <div>
                <strong>{workspace.error.message}</strong>
                {workspace.error.actions.length > 0 && (
                  <ul>
                    {workspace.error.actions.map((action, index) => (
                      <li key={index}>{action}</li>
                    ))}
                  </ul>
                )}
              </div>
              <button aria-label="关闭提示" onClick={workspace.dismiss}>
                ×
              </button>
            </div>
          )}
          {workspace.busy && (
            <div className="notice" role="status">
              {workspace.busy}…
            </div>
          )}
          {workspace.notice && !workspace.busy && (
            <div className="notice global-feedback" role="status">
              <span>{workspace.notice}</span>
              <button aria-label="关闭提示" onClick={workspace.dismiss}>
                ×
              </button>
            </div>
          )}
          {children}
        </main>
      </div>
      <dialog
        className="command-dialog"
        ref={dialog}
        onCancel={() => setCommandOpen(false)}
        onClick={(event) => {
          if (event.target === event.currentTarget) setCommandOpen(false);
        }}
      >
        <header>
          <Icon name="search" />
          <input
            autoFocus
            value={query}
            onChange={(event) => setQuery(event.target.value)}
            placeholder="页面、最近方案或设备"
            aria-label="搜索与跳转"
          />
          <button onClick={() => setCommandOpen(false)}>Esc</button>
        </header>
        <div className="command-list">
          {commands.map((item) => (
            <button
              key={item.id}
              onClick={() => {
                item.action();
                setCommandOpen(false);
                setQuery('');
              }}
            >
              <Icon name={item.icon} />
              <span>{item.label}</span>
              <small>{item.detail}</small>
            </button>
          ))}
          {!commands.length && <p>没有匹配的页面或记录。</p>}
        </div>
      </dialog>
    </div>
  );
}
