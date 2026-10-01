export interface WorkPresentation {
  state: string; title: string; message: string;
  action?: 'continue' | 'reprepare' | 'rerun'; actionLabel?: string;
}
const stages: Record<string, string> = { understanding: '正在理解要求', designing: '正在准备检查', exploring: '正在确认现场', data: '正在准备数据', verifying: '正在执行检查', executing: '正在执行回归', comparing: '正在核对差异', installing: '正在准备测试版本', report: '正在整理结果' };

/** Product state is derived once; a blocked operation must never look like active progress. */
export function workPresentation(work: { control?: string; error?: string; device?: unknown }, current?: any): WorkPresentation {
  const message = work.error || current?.summary || current?.error || '';
  if (work.control === 'finished') return { state: 'finished', title: '工作已结束', message: message || '数据和全部尝试已保留，可重新验证。', action: current?.executionPackageId ? 'rerun' : undefined, actionLabel: '原条件复测' };
  if (work.control === 'paused') {
    const missingApp = /目标.*App.*未安装|目标 App 尚未安装/.test(message);
    return { state: 'paused', title: missingApp ? '目标 App 尚未就绪' : '工作已暂停', message: message || '现场已释放，准备好的数据和检查仍保留。', action: 'continue', actionLabel: missingApp ? '安装后继续' : '继续未完成工作' };
  }
  if (current?.status === 'running') return { state: 'running', title: work.control === 'manual' ? '正在采集现场' : stages[current.stage] || '正在执行', message: current?.activity?.label || message || '操作与证据将持续记录。' };
  if (current?.status === 'waiting_device') return { state: 'waiting_device', title: '准备已保存，等待设备', message: '连接并选择设备后执行；未进行手机业务验证。', action: 'continue', actionLabel: '连接设备后执行' };
  if (['blocked', 'cancelled', 'needs_input'].includes(current?.status) || work.error) {
    const stale = /materialization|校验失败|已改变|已变化|冻结/.test(message);
    return { state: 'blocked', title: stale ? '测试数据需要重新准备' : '执行已停止',
      message: stale ? '保存的数据与原执行版本不一致。旧结果保持原样，可从原始要求生成新的执行版本。' : message || '请查看已完成项目和缺少的条件。',
      action: stale ? 'reprepare' : 'continue', actionLabel: stale ? '重新准备数据与检查' : '继续未完成工作' };
  }
  if (current?.status === 'planned') return { state: 'planned', title: '检查已准备，尚未执行', message: message || '选择设备即可开始。', action: 'continue', actionLabel: '执行已准备检查' };
  if (['completed', 'partial', 'finished'].includes(current?.status)) return { state: current.status, title: current.verdict === 'failed' ? '发现需要处理的问题' : current.verdict === 'passed' ? '已完成的检查通过' : '执行结束，仍有未确认项', message, action: current.executionPackageId ? 'rerun' : undefined, actionLabel: '原条件复测' };
  return { state: 'draft', title: '尚未开始执行', message: message || '可以先编辑数据，或直接描述验证目标。' };
}
