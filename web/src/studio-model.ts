import type {ProjectInput} from '@vilox/wright/project';
import type {IconName} from './studio-icons';
import type {StudioPage} from '../../src/studio-preferences';
export type StudioTab = StudioPage;
export const initialProject: ProjectInput = {
  id: '',
  name: '',
  appId: '',
  platform: 'android',
  fixtureRoots: [],
  secretEnv: {},
  caseMaxActions: 40,
  caseTimeoutMs: 600000
};
export const platformLabel: Record<string, string> = {android: 'Android', ios: 'iOS', harmony: 'HarmonyOS'};
export const statusLabel: Record<string, string> = {
  device: '在线',
  online: '在线',
  passed: '通过',
  completed: '已完成',
  failed: '失败',
  blocked: '阻塞',
  inconclusive: '不确定',
  offline: '离线',
  driver_unavailable: '待准备',
  needs_setup: '待准备',
  running: '运行中',
  stopped: '已停止',
  cancelled: '已取消',
  not_configured: '尚未配置',
  starting: '启动中',
  stopping: '停止中',
  disconnected: '未连接',
  interrupted: '已中断',
  needs_enrollment: '待登记',
  needs_verification: '待验证',
  ready: '已就绪'
};
export const tabMeta: Record<StudioTab, {eyebrow: string; title: string; description: string}> = {
  overview: {eyebrow: 'WORKSPACE', title: '工作台', description: '查看当前项目、设备和最近运行。'},
  devices: {eyebrow: 'DEVICES', title: '设备与接入', description: '选择设备，核对连接、运行条件和资源归属。'},
  plan: {eyebrow: 'AUTHORING', title: '测试方案', description: '从需求和明确预期创建冻结方案。'},
  explore: {eyebrow: 'EXPLORATION', title: '智能探索', description: '发现路径，再将复核过的检查保存为回归。'},
  inspect: {eyebrow: 'INSPECTOR', title: '检查器', description: '观察设备、执行语义动作并录制测试。'},
  run: {eyebrow: 'EXECUTION', title: '运行中心', description: '绑定冻结方案、目标设备和本次证据范围。'},
  traffic: {eyebrow: 'CAPTURE', title: '抓包工作台', description: '连接代理、检查流量并管理 Mock 场景。'},
  reports: {eyebrow: 'EVIDENCE', title: '报告与证据', description: '查看执行结果、检查点、附件和清理证明。'},
  settings: {eyebrow: 'SETTINGS', title: '项目与设置', description: '配置 App、模型和桌面偏好。'}
};
export type NavigationItem = {key: StudioTab; label: string; icon: IconName};
export const navigationSections: {label: string; items: NavigationItem[]}[] = [
  {
    label: '项目',
    items: [
      {key: 'overview', label: '工作台', icon: 'workspace'},
      {key: 'devices', label: '设备', icon: 'devices'},
      {key: 'plan', label: '方案', icon: 'plan'},
      {key: 'run', label: '运行', icon: 'run'}
    ]
  },
  {
    label: '工具',
    items: [
      {key: 'inspect', label: '检查器', icon: 'inspect'},
      {key: 'explore', label: '探索', icon: 'explore'},
      {key: 'traffic', label: '抓包', icon: 'traffic'},
      {key: 'reports', label: '报告', icon: 'reports'}
    ]
  }
];
export const commandItems: NavigationItem[] = [
  ...navigationSections.flatMap((section) => section.items),
  {key: 'settings', label: '项目与设置', icon: 'settings'}
];
export function isStudioTab(value: string): value is StudioTab {
  return Object.hasOwn(tabMeta, value);
}
