package dev.vilox.helper;
public final class RunPresentationTest {
    private static void check(boolean value){if(!value)throw new AssertionError();}
    public static void main(String[] args){
        RunPresentation none=RunPresentation.unavailable();check(!none.connected&&!none.canStop&&!none.canAllow);
        RunPresentation noPeer=RunPresentation.from("connected","","Task","dev.demo","executing",false,false);check(!noPeer.connected);
        RunPresentation active=RunPresentation.from("connected","Mac","Task","dev.demo","observing",false,false);check(active.connected&&active.canStop&&active.phase.equals("读取界面"));
        RunPresentation pending=RunPresentation.from("stopped","Mac","Task","dev.demo","stopping",false,false);check(!pending.connected&&!pending.canStop&&pending.settlement.contains("仍在执行"));
        RunPresentation settled=RunPresentation.from("stopped","Mac","Task","dev.demo","stopping",true,false);check(settled.settlement.contains("已结束")&&!settled.connection.contains("通过"));
        RunPresentation blocked=RunPresentation.from("disabled","Mac","Task","dev.demo","stopping",false,true);check(!blocked.canBlock&&blocked.canAllow&&!blocked.canStop);
        RunPresentation idle=RunPresentation.from("connected","Mac","","","connected",true,false);check(idle.connected&&!idle.canStop&&idle.task.equals("暂无当前任务"));
        RunPresentation closed=RunPresentation.from("disconnected","Previous Mac","Finished task","dev.demo","closed",true,false);check(closed.task.equals("暂无当前任务")&&closed.app.equals("—")&&!closed.canStop);
        RunPresentation expiredWork=RunPresentation.from("disconnected","Previous Mac","Pending task","dev.demo","executing",false,false);check(!expiredWork.connected&&expiredWork.canStop&&expiredWork.task.equals("Pending task"));
        RunPresentation disabledIdle=RunPresentation.from("disabled","Previous Mac","Finished task","dev.demo","closed",true,true);check(disabledIdle.task.equals("暂无当前任务")&&disabledIdle.canAllow);
        check(!RunPresentation.from("new-state","Mac","Task","dev.demo","new-phase",true,false).connected);
        System.out.println("RunPresentation: peer, task, local stop, settlement and unknown state boundaries passed");
    }
}
