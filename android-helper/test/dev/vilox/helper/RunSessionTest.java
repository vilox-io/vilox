package dev.vilox.helper;
import java.util.concurrent.atomic.AtomicLong;
public final class RunSessionTest {
    private static void check(boolean value) { if(!value)throw new AssertionError(); }
    private static void rejected(Runnable work,String code){try{work.run();throw new AssertionError("accepted "+code);}catch(IllegalStateException e){check(code.equals(e.getMessage()));}}
    public static void main(String[] args){
        AtomicLong time=new AtomicLong(1000);RunSession a=new RunSession(time::get),b=new RunSession(time::get);
        long epoch=a.bind("session-a","Mac",false);long other=b.bind("session-b","Mac",false);
        a.task("session-a",epoch,"Counter","dev.vilox.demo","executing");a.require("session-a",epoch);
        rejected(()->a.bind("foreign","Other",false),"RUN_OWNED");rejected(()->a.require("session-a",epoch+1),"RUN_SESSION_CHANGED");
        a.stop();rejected(()->a.require("session-a",epoch),"RUN_STOPPED_LOCALLY");b.require("session-b",other);
        rejected(()->a.bind("session-a","Mac",false),"RUN_STOPPED_LOCALLY");rejected(()->a.release("session-a",epoch,true),"NATIVE_WORK_PENDING");
        a.release("session-a",epoch,false);long second=a.bind("session-new","Mac",false);check(second>epoch);rejected(()->a.require("session-a",epoch),"RUN_SESSION_CHANGED");
        time.addAndGet(10000);check(a.state().equals("disconnected"));rejected(()->a.renew("session-new",second),"RUN_CONNECTION_EXPIRED");
        a.block(true);rejected(()->a.bind("next","Mac",false),"RUN_DISABLED_LOCALLY");a.block(false);a.bind("next","Mac",false);check(a.state().equals("connected"));
        System.out.println("RunSession: isolation, local stop, expiry, stale epoch, pending cleanup and re-admission passed");
    }
}
