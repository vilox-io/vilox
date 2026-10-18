package dev.vilox.helper;

import android.app.Activity;
import android.content.ComponentName;
import android.content.Intent;
import android.content.res.ColorStateList;
import android.graphics.Color;
import android.net.Uri;
import android.os.Bundle;
import android.os.Handler;
import android.os.Looper;
import android.os.PowerManager;
import android.provider.Settings;
import android.text.Editable;
import android.text.TextWatcher;
import android.view.Gravity;
import android.view.View;
import android.widget.Button;
import android.widget.EditText;
import android.widget.ImageView;
import android.widget.LinearLayout;
import android.widget.ScrollView;
import android.widget.TextView;
import java.util.HashMap;
import java.util.Map;
import org.json.JSONArray;
import org.json.JSONObject;

/** Phone setup/status client. RunControl and RunSession remain the native authority. */
public final class MainActivity extends Activity {
    private static final String[] TABS={"概览","当前任务","接入","诊断"};
    private final Handler updates=new Handler(Looper.getMainLooper());
    private final Map<String,TextView> labels=new HashMap<>();
    private final ProxyProbe probe=new ProxyProbe();
    private final Runnable refresh=new Runnable(){public void run(){updateStatus();if(resumed)updates.postDelayed(this,1000);}};
    private RunViews views;
    private LinearLayout body, tabs;
    private int selectedTab,probeGeneration;
    private boolean resumed,destroyed,probeBusy;
    private String proxyDraft="",proxyResult="尚未检查代理通路。";
    private Button stopButton,blockButton,allowButton,probeButton;
    private TextView proxyText;

    @Override public void onCreate(Bundle state){
        super.onCreate(state);views=new RunViews(this);
        selectedTab=state==null?getPreferences(0).getInt("selectedTab",0):state.getInt("selectedTab",0);
        if(selectedTab<0||selectedTab>=TABS.length)selectedTab=0;
        proxyDraft=state==null?getPreferences(0).getString("proxy",""):state.getString("proxy","");
        proxyResult=getPreferences(0).getString("proxyResult","尚未检查代理通路。");
        getWindow().getDecorView().setSystemUiVisibility(View.SYSTEM_UI_FLAG_LIGHT_STATUS_BAR|View.SYSTEM_UI_FLAG_LIGHT_NAVIGATION_BAR);
        getWindow().setStatusBarColor(RunViews.CANVAS);getWindow().setNavigationBarColor(RunViews.CANVAS);
        render();
    }
    @Override public void onResume(){super.onResume();resumed=true;if(proxyText!=null)proxyText.setText(proxyResult);if(probeButton!=null){probeButton.setEnabled(!probeBusy);probeButton.setText(probeBusy?"正在检查…":"检查 HTTP 代理通路");}updates.removeCallbacks(refresh);updates.post(refresh);}
    @Override public void onPause(){
        resumed=false;updates.removeCallbacks(refresh);probeGeneration++;probe.cancel();if(probeBusy){probeBusy=false;proxyResult="检查已暂停，请重新发起。";}
        getPreferences(0).edit().putInt("selectedTab",selectedTab).putString("proxy",proxyDraft).putString("proxyResult",proxyResult).apply();super.onPause();
    }
    @Override public void onDestroy(){destroyed=true;probe.close();super.onDestroy();}
    @Override public void onSaveInstanceState(Bundle state){state.putInt("selectedTab",selectedTab);state.putString("proxy",proxyDraft);super.onSaveInstanceState(state);}

    private void render(){
        LinearLayout root=views.vertical();root.setBackgroundColor(RunViews.CANVAS);
        root.setOnApplyWindowInsetsListener((view,insets)->{root.setPadding(0,insets.getSystemWindowInsetTop(),0,insets.getSystemWindowInsetBottom());return insets;});
        LinearLayout brand=new LinearLayout(this);brand.setGravity(Gravity.CENTER_VERTICAL);brand.setPadding(views.dp(20),views.dp(20),views.dp(20),views.dp(18));
        ImageView icon=new ImageView(this);icon.setImageResource(getResources().getIdentifier("vilox_icon","drawable",getPackageName()));icon.setImportantForAccessibility(View.IMPORTANT_FOR_ACCESSIBILITY_NO);brand.addView(icon,new LinearLayout.LayoutParams(views.dp(40),views.dp(40)));
        LinearLayout name=views.vertical();name.addView(views.text("Vilox Run",24,RunViews.INK,true));name.addView(views.text("Android 执行端",11,RunViews.MUTED,false));LinearLayout.LayoutParams nameLayout=new LinearLayout.LayoutParams(0,-2,1);nameLayout.leftMargin=views.dp(12);brand.addView(name,nameLayout);root.addView(brand);
        tabs=new LinearLayout(this);tabs.setPadding(views.dp(16),0,views.dp(16),views.dp(12));root.addView(tabs);
        ScrollView scroll=new ScrollView(this);scroll.setFillViewport(true);body=views.vertical();body.setPadding(views.dp(16),0,views.dp(16),views.dp(16));scroll.addView(body);root.addView(scroll,new LinearLayout.LayoutParams(-1,0,1));
        setContentView(root);renderTabs();renderPage();root.requestApplyInsets();
    }
    private void renderTabs(){
        tabs.removeAllViews();
        for(int i=0;i<TABS.length;i++){
            final int target=i;Button button=views.action(TABS[i],false,view->{selectedTab=target;renderTabs();renderPage();});button.setTextSize(12);button.setMinWidth(0);button.setMinimumWidth(0);button.setSelected(i==selectedTab);
            button.setBackgroundTintList(ColorStateList.valueOf(i==selectedTab?Color.WHITE:RunViews.CANVAS));button.setTextColor(i==selectedTab?RunViews.BLUE:RunViews.MUTED);button.setContentDescription(TABS[i]+(i==selectedTab?"，当前页面":""));
            LinearLayout.LayoutParams params=new LinearLayout.LayoutParams(0,-2,1);if(i>0)params.leftMargin=views.dp(4);tabs.addView(button,params);
        }
    }
    private void renderPage(){
        body.removeAllViews();labels.clear();stopButton=blockButton=allowButton=probeButton=null;proxyText=null;
        if(selectedTab==0)overview();else if(selectedTab==1)task();else if(selectedTab==2)setup();else diagnostics();
        updateStatus();
    }
    private void label(LinearLayout parent,String key,String title){labels.put(key,views.fact(parent,title));}
    private void set(String key,String value){TextView view=labels.get(key);if(view!=null)view.setText(value);}
    private void action(LinearLayout parent,Button button){LinearLayout.LayoutParams layout=new LinearLayout.LayoutParams(-1,-2);layout.bottomMargin=views.dp(6);parent.addView(button,layout);}
    private void overview(){
        LinearLayout connection=views.card(body,"电脑连接",null);TextView headline=views.text("正在读取连接状态",21,RunViews.INK,true);labels.put("connection",headline);connection.addView(headline);views.gap(connection,7);TextView description=views.text("",13,RunViews.MUTED,false);labels.put("connectionDetail",description);connection.addView(description);views.gap(connection,14);action(connection,views.action("查看当前任务",true,view->{selectedTab=1;renderTabs();renderPage();}));
        LinearLayout current=views.card(body,"当前任务",null);label(current,"task","任务");label(current,"phase","阶段");label(current,"settlement","原生操作");
        LinearLayout readiness=views.card(body,"设备准备",null);label(readiness,"accessibility","设备控制");label(readiness,"listener","本地服务");action(readiness,views.action("查看接入方式",false,view->{selectedTab=2;renderTabs();renderPage();}));
    }
    private void task(){
        LinearLayout current=views.card(body,"任务与会话",null);label(current,"task","当前任务");label(current,"app","目标 App");label(current,"phase","当前阶段");label(current,"peer","电脑");label(current,"settlement","原生操作");
        stopButton=views.action("停止当前任务",false,view->{TreeService service=TreeService.running();if(service!=null&&service.control!=null){service.control.localStop();updateStatus();}});stopButton.setTextColor(Color.rgb(176,72,83));action(current,stopButton);
        current.addView(views.text("停止会阻止后续输入。已发出的原生操作仍需等待结算，任务结果由电脑核对。",12,RunViews.MUTED,false));
        LinearLayout acceptance=views.card(body,"接收新任务",null);label(acceptance,"admission","当前状态");
        blockButton=views.action("暂停接收新任务",false,view->{TreeService service=TreeService.running();if(service!=null&&service.control!=null){service.control.localBlock(this,true);updateStatus();}});
        allowButton=views.action("允许接收新任务",false,view->{TreeService service=TreeService.running();if(service!=null&&service.control!=null){service.control.localBlock(this,false);updateStatus();}});
        action(acceptance,blockButton);action(acceptance,allowButton);
    }
    private void settings(Intent intent){try{startActivity(intent);}catch(android.content.ActivityNotFoundException error){android.widget.Toast.makeText(this,"系统未提供此设置入口",android.widget.Toast.LENGTH_LONG).show();}}
    private boolean accessibilityEnabled(){String value=Settings.Secure.getString(getContentResolver(),Settings.Secure.ENABLED_ACCESSIBILITY_SERVICES);if(value==null)return false;ComponentName service=new ComponentName(this,TreeService.class);for(String entry:value.split(":"))if(service.equals(ComponentName.unflattenFromString(entry)))return true;return false;}
    private void setup(){
        LinearLayout control=views.card(body,"设备控制", "首次接入需在系统中开启设备控制，再从电脑选择此设备。");label(control,"accessibility","无障碍权限");label(control,"listener","本地执行服务");action(control,views.action("管理设备控制权限",true,view->settings(new Intent(Settings.ACTION_ACCESSIBILITY_SETTINGS))));
        label(control,"battery","后台运行");action(control,views.action("打开应用系统设置",false,view->settings(new Intent(Settings.ACTION_APPLICATION_DETAILS_SETTINGS,Uri.parse("package:"+getPackageName())))));
        LinearLayout proxy=views.card(body,"电脑网络代理","控制连接与网络代理分别配置，电脑与手机需网络互通。");
        EditText address=new EditText(this);address.setHint("电脑 IP 或主机名:端口");address.setTextSize(14);address.setSingleLine(true);address.setText(proxyDraft);proxy.addView(address);views.gap(proxy,10);
        address.addTextChangedListener(new TextWatcher(){public void beforeTextChanged(CharSequence value,int start,int count,int after){}public void onTextChanged(CharSequence value,int start,int before,int count){}public void afterTextChanged(Editable value){proxyDraft=value.toString();probeGeneration++;probe.cancel();probeBusy=false;proxyResult="地址已修改，尚未检查。";if(proxyText!=null)proxyText.setText(proxyResult);if(probeButton!=null){probeButton.setEnabled(true);probeButton.setText("检查 HTTP 代理通路");}}});
        proxyText=views.text(proxyResult,12,RunViews.MUTED,false);proxy.addView(proxyText);views.gap(proxy,10);
        probeButton=views.action(probeBusy?"正在检查…":"检查 HTTP 代理通路",false,view->probeProxy());probeButton.setEnabled(!probeBusy);action(proxy,probeButton);action(proxy,views.action("打开 Wi-Fi 设置",false,view->settings(new Intent(Settings.ACTION_WIFI_SETTINGS))));
    }
    private void diagnostics(){
        LinearLayout details=views.card(body,"连接诊断",null);label(details,"connection","连接状态");label(details,"peer","电脑");label(details,"age","最近通信");label(details,"settlement","原生操作");label(details,"collector","执行端版本");label(details,"historyState","诊断存储");action(details,views.action("刷新诊断",false,view->updateStatus()));
        LinearLayout history=views.card(body,"最近诊断记录","只保留请求阶段和结算事实，不包含输入正文。");TextView records=views.text("",12,RunViews.MUTED,false);labels.put("history",records);history.addView(records);
    }
    private void updateStatus(){
        TreeService service=TreeService.running();boolean available=service!=null&&service.control!=null;RunPresentation state;
        PowerManager power=(PowerManager)getSystemService(POWER_SERVICE);set("battery",power!=null&&power.isIgnoringBatteryOptimizations(getPackageName())?"已豁免电池优化":"尚未豁免电池优化");
        set("accessibility",accessibilityEnabled()?"已开启":"尚未开启");set("listener",TreeService.isListening()?"正在监听":"尚未启动");set("collector",String.valueOf(TreeService.collectorRevision()));
        if(!available){state=RunPresentation.unavailable();set("peer","尚未连接");set("age","尚未取得通信记录");set("historyState","执行端未就绪");set("admission","执行端未就绪");set("history","执行端就绪后可读取诊断。");}
        else try{
            JSONObject status=service.control.status(TreeService.busy());
            state=RunPresentation.from(status.getString("state"),status.getString("peer"),status.getString("task"),status.getString("appId"),status.getString("taskPhase"),status.getBoolean("nativeQuiescent"),status.getBoolean("blocked"));
            set("peer",state.connected?status.getString("peer"):!status.getBoolean("nativeQuiescent")&&!status.getString("peer").isEmpty()?"原会话 · "+status.getString("peer"):"尚未连接");set("age",status.getString("peer").isEmpty()?"尚未取得通信记录":status.getLong("lastSeenAgeMs")/1000+" 秒前");set("admission",status.getBoolean("blocked")?"已暂停接收新任务":"已允许接收任务");set("historyState",status.getBoolean("historyAvailable")?"可读取":"存在写入异常");
            if(selectedTab==3){JSONArray rows=service.control.request(new JSONObject().put("operation","history"),TreeService.busy()).getJSONArray("history");StringBuilder lines=new StringBuilder();for(int i=Math.max(0,rows.length()-12);i<rows.length();i++){JSONObject row=rows.getJSONObject(i);if(lines.length()>0)lines.append("\n\n");lines.append(android.text.format.DateFormat.format("HH:mm:ss",row.getLong("at"))).append("  ").append(row.getString("event"));if(!row.optString("phase").isEmpty())lines.append(" · ").append(row.getString("phase"));if(row.optBoolean("dispatched"))lines.append(" · 原生输入已派发");}set("history",lines.length()==0?"本次未读到诊断记录。":lines.toString());}
        }catch(Exception error){state=RunPresentation.unknown();set("peer","未确认");set("age","未确认");set("admission","未确认");set("historyState","未确认");set("history","诊断读取失败，请在电脑检查原会话。");}
        set("connection",state.connection);set("connectionDetail",state.detail);set("task",state.task);set("app",state.app);set("phase",state.phase);set("settlement",state.settlement);
        if(stopButton!=null)stopButton.setEnabled(available&&(state.canStop||"状态读取失败".equals(state.connection)));
        if(blockButton!=null)blockButton.setEnabled(available&&state.canBlock);if(allowButton!=null)allowButton.setEnabled(available&&state.canAllow);
    }
    private void probeProxy(){
        final int token=++probeGeneration;final String address=proxyDraft.trim();probeBusy=true;proxyResult="正在检查 HTTP 代理通路…";if(proxyText!=null)proxyText.setText(proxyResult);if(probeButton!=null){probeButton.setEnabled(false);probeButton.setText("正在检查…");}
        probe.start(address,(passed,message)->runOnUiThread(()->{
            if(destroyed||!resumed||token!=probeGeneration||!address.equals(proxyDraft.trim()))return;
            probeBusy=false;proxyResult=message;getPreferences(0).edit().putString("proxy",address).putString("proxyResult",message).apply();
            if(proxyText!=null)proxyText.setText(message);if(probeButton!=null){probeButton.setEnabled(true);probeButton.setText("检查 HTTP 代理通路");}
        }));
    }
}
