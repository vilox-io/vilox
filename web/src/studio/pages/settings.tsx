import {useState} from 'react';
import {useWorkspace} from '../workspace';
import {Panel, Details} from '../ui';
import {emptyModel, ModelEditor, RoleModels} from '../../model-settings';
import {platformLabel} from '../../studio-model';
export function SettingsPage() {
  const {project, setProject, saveProject, busy, data, preferences, setPreferences} = useWorkspace();
  const [tab, setTab] = useState<'project' | 'models' | 'desktop'>('project');
  return (
    <div className="workflow-page settings-page">
      <div className="page-toolbar">
        <div className="segmented-control">
          <button className={tab === 'project' ? 'active' : ''} onClick={() => setTab('project')}>
            App 与项目
          </button>
          <button className={tab === 'models' ? 'active' : ''} onClick={() => setTab('models')}>
            模型
          </button>
          <button className={tab === 'desktop' ? 'active' : ''} onClick={() => setTab('desktop')}>
            桌面偏好
          </button>
        </div>
        {tab !== 'desktop' && (
          <button className="primary" disabled={Boolean(busy)} onClick={() => void saveProject()}>
            保存项目
          </button>
        )}
      </div>
      {tab === 'project' && (
        <>
          <Panel title="项目身份" description="新方案采用这里保存的配置，已有冻结方案保持原配置。">
            <div className="form-grid">
              <label>
                项目名称
                <input
                  value={project.name}
                  onChange={(event) => setProject({...project, name: event.target.value})}
                />
              </label>
              <label>
                项目 ID
                <input
                  value={project.id}
                  onChange={(event) => setProject({...project, id: event.target.value})}
                  placeholder="my-app-android"
                />
              </label>
              <label>
                App ID
                <input
                  value={project.appId}
                  onChange={(event) => setProject({...project, appId: event.target.value})}
                  placeholder="dev.example.app"
                />
              </label>
              <label>
                平台
                <select
                  value={project.platform}
                  onChange={(event) =>
                    setProject({...project, platform: event.target.value as typeof project.platform})
                  }
                >
                  {(['android', 'ios', 'harmony'] as const).map((value) => (
                    <option key={value} value={value}>
                      {platformLabel[value]}
                    </option>
                  ))}
                </select>
              </label>
              <label>
                业务 Profile
                <select
                  value={project.profileId ?? ''}
                  onChange={(event) => setProject({...project, profileId: event.target.value || undefined})}
                >
                  <option value="">Wright Core</option>
                  {data?.product.profiles.map((profile) => (
                    <option value={profile.id} key={profile.id}>
                      {profile.name}
                    </option>
                  ))}
                </select>
              </label>
              <label>
                源码目录
                <input
                  value={project.repositoryPath ?? ''}
                  onChange={(event) =>
                    setProject({...project, repositoryPath: event.target.value || undefined})
                  }
                  placeholder="可选，本机绝对路径"
                />
              </label>
            </div>
          </Panel>
          <Panel title="默认用例预算">
            <div className="form-grid">
              <label>
                每例最多动作
                <input
                  type="number"
                  min={1}
                  max={200}
                  value={project.caseMaxActions}
                  onChange={(event) => setProject({...project, caseMaxActions: Number(event.target.value)})}
                />
              </label>
              <label>
                每例最长时间（秒）
                <input
                  type="number"
                  min={1}
                  max={3600}
                  value={project.caseTimeoutMs / 1000}
                  onChange={(event) =>
                    setProject({...project, caseTimeoutMs: Number(event.target.value) * 1000})
                  }
                />
              </label>
            </div>
            <label className="check">
              <input
                type="checkbox"
                checked={Boolean(project.perception)}
                disabled={project.platform !== 'android' && !project.perception}
                onChange={(event) =>
                  setProject({
                    ...project,
                    perception: event.target.checked
                      ? {
                          nativeTimeoutMs: 1200,
                          ocr: {
                            config: {
                              provider: 'apple-vision',
                              languages: ['zh-Hans', 'en-US'],
                              recognitionLevel: 'accurate',
                              revision: 3,
                              languageCorrection: false,
                              minimumTextHeight: 0
                            },
                            minConfidence: 0.8
                          }
                        }
                      : undefined
                  })
                }
              />
              Android 原生文字不足时补充 OCR
            </label>
            <p className="inline-note">
              当前补充策略使用 Mac Apple Vision。资源 ID、范围、计数与未知输入保留原生合同。
            </p>
            <Details title="完整项目配置" value={project} />
          </Panel>
        </>
      )}
      {tab === 'models' && (
        <>
          <Panel title="默认多模态模型" description="规划、动作、复核和视觉定位默认共用一份配置。">
            <label className="check">
              <input
                type="checkbox"
                checked={Boolean(project.model)}
                onChange={(event) =>
                  setProject({...project, model: event.target.checked ? emptyModel() : undefined})
                }
              />
              配置默认模型
            </label>
            {project.model ? (
              <ModelEditor
                model={project.model}
                onChange={(value) => setProject({...project, model: value})}
              />
            ) : (
              <p className="inline-note">明确代码用例和确定性检查可以不配置模型。</p>
            )}
          </Panel>
          <Panel title="按角色覆盖" description="仅在某个角色需要不同配置时启用。">
            <RoleModels project={project} onChange={setProject} />
          </Panel>
        </>
      )}
      {tab === 'desktop' && (
        <>
          <Panel title="交互偏好" description="保存在本机，立即生效。">
            <div className="preference-list">
              <label>
                <div>
                  <strong>记住上次打开的页面</strong>
                  <small>关闭再打开时回到最近页面。</small>
                </div>
                <input
                  type="checkbox"
                  checked={preferences.rememberPage}
                  onChange={(event) =>
                    setPreferences((current) => ({...current, rememberPage: event.target.checked}))
                  }
                />
              </label>
              <label>
                <div>
                  <strong>启用快捷键</strong>
                  <small>⌘K 打开跳转面板，⌘Enter 前往运行中心。</small>
                </div>
                <input
                  type="checkbox"
                  checked={preferences.shortcuts}
                  onChange={(event) =>
                    setPreferences((current) => ({...current, shortcuts: event.target.checked}))
                  }
                />
              </label>
              <label>
                <div>
                  <strong>减少动效</strong>
                  <small>减少页面过渡和预览动作提示。</small>
                </div>
                <input
                  type="checkbox"
                  checked={preferences.reduceMotion}
                  onChange={(event) =>
                    setPreferences((current) => ({...current, reduceMotion: event.target.checked}))
                  }
                />
              </label>
            </div>
          </Panel>
          <Panel title="关于 Vilox">
            <div className="about-product">
              <img src="./vilox-icon.png" alt="" />
              <div>
                <strong>Vilox {data?.product.version ?? '—'}</strong>
                <span>Android · iOS · HarmonyOS</span>
                <small>Wright Core · API {data?.product.apiVersion ?? '—'}</small>
              </div>
            </div>
          </Panel>
        </>
      )}
    </div>
  );
}
