package dev.vilox.helper;

/** A UI projection of one native status read. It never grants input or changes a lease. */
final class RunPresentation {
    final String connection, detail, task, app, phase, settlement;
    final boolean connected, canStop, canBlock, canAllow;
    private RunPresentation(String connection, String detail, String task, String app, String phase, String settlement, boolean connected, boolean canStop, boolean canBlock, boolean canAllow) {
        this.connection=connection;this.detail=detail;this.task=task;this.app=app;this.phase=phase;this.settlement=settlement;
        this.connected=connected;this.canStop=canStop;this.canBlock=canBlock;this.canAllow=canAllow;
    }
    static RunPresentation unavailable() {
        return new RunPresentation("执行端尚未就绪","请开启设备控制，再从电脑选择本机。","暂无当前任务","—","尚未取得状态","尚未取得原生结算状态",false,false,false,false);
    }
    static RunPresentation unknown() {
        return new RunPresentation("状态读取失败","请在电脑检查原会话，或稍后重新读取。","当前任务未确认","—","未确认","原生结算状态未确认",false,false,false,false);
    }
    static RunPresentation from(String state, String peer, String task, String app, String phase, boolean quiescent, boolean blocked) {
        boolean connected="connected".equals(state)&&!peer.isEmpty();
        String title,detail;
        if(blocked||"disabled".equals(state)){title="已暂停接收任务";detail="允许新任务后，电脑需重新建立会话。";}
        else if("stopped".equals(state)){title="已停止后续输入";detail=quiescent?"当前没有原生操作执行。":"正在等待已发出的原生操作结束。";}
        else if(connected){title="已连接电脑";detail=peer;}
        else if("disconnected".equals(state)){title="等待电脑连接";detail="从 Vilox Mac、CLI 或插件选择此设备。";}
        else {return unknown();}
        boolean retainedTask=connected||!quiescent||"stopped".equals(state);
        boolean activeTask=!blocked&&!"stopped".equals(state)&&(!quiescent||(connected&&!task.isEmpty()));
        String taskLabel=!retainedTask||task.isEmpty()?"暂无当前任务":"stopped".equals(state)?"已停止 · "+task:task;
        return new RunPresentation(title,detail,taskLabel,!retainedTask||app.isEmpty()?"—":app,phaseLabel(phase),quiescent?"当前原生操作已结束":"原生操作仍在执行",connected,activeTask,!blocked,blocked);
    }
    private static String phaseLabel(String phase) {
        switch(phase){
            case "idle":return "空闲";
            case "connected":return "会话已连接";
            case "executing":return "执行动作";
            case "observing":return "读取界面";
            case "waiting":return "等待条件";
            case "stopping":return "已停止接纳新输入";
            case "closed":return "会话已关闭";
            default:return phase.isEmpty()?"尚未取得阶段":phase;
        }
    }
}
