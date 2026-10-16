package dev.vilox.helper;

import android.app.Activity;
import android.content.ComponentName;
import android.content.Intent;
import android.content.res.ColorStateList;
import android.graphics.Color;
import android.graphics.Typeface;
import android.graphics.drawable.GradientDrawable;
import android.net.Uri;
import android.os.Bundle;
import android.os.PowerManager;
import android.provider.Settings;
import android.view.Gravity;
import android.view.View;
import android.widget.Button;
import android.widget.ImageView;
import android.widget.LinearLayout;
import android.widget.ScrollView;
import android.widget.TextView;
import android.widget.EditText;
import android.os.Handler;
import android.os.Looper;
import java.net.HttpURLConnection;
import java.net.InetSocketAddress;
import java.net.Proxy;
import java.net.URL;
import org.json.JSONObject;

/** Phone setup and local service diagnostics. No test fixtures or automatic device actions. */
public final class MainActivity extends Activity {
    private LinearLayout page;
    private TextView connectionText,taskText,detailText,proxyText;
    private final Handler updates = new Handler(Looper.getMainLooper());
    private final Runnable refresh = new Runnable() { public void run() { updateStatus(); updates.postDelayed(this, 1000); } };
    private final int ink=Color.rgb(23,38,54), muted=Color.rgb(101,116,132), accent=Color.rgb(9,104,119);
    private int dp(int n) { return Math.round(n*getResources().getDisplayMetrics().density); }
    @Override public void onCreate(Bundle state) {
        super.onCreate(state);
        getWindow().getDecorView().setSystemUiVisibility(View.SYSTEM_UI_FLAG_LIGHT_STATUS_BAR|View.SYSTEM_UI_FLAG_LIGHT_NAVIGATION_BAR);
    }
    @Override public void onResume() { super.onResume(); render(); updates.post(refresh); }
    @Override public void onPause() { updates.removeCallbacks(refresh); super.onPause(); }
    private TextView text(String value,int size,int color,boolean bold) {
        TextView view=new TextView(this); view.setText(value); view.setTextSize(size); view.setTextColor(color);
        if(bold)view.setTypeface(Typeface.DEFAULT,Typeface.BOLD);
        view.setLineSpacing(dp(3),1); return view;
    }
    private GradientDrawable background(int color,int radius) {
        GradientDrawable result=new GradientDrawable(); result.setColor(color); result.setCornerRadius(dp(radius)); return result;
    }
    private void gap(LinearLayout box,int height) { View space=new View(this); box.addView(space,new LinearLayout.LayoutParams(1,dp(height))); }
    private LinearLayout card(int color) {
        LinearLayout box=new LinearLayout(this); box.setOrientation(LinearLayout.VERTICAL); box.setPadding(dp(22),dp(22),dp(22),dp(22)); box.setBackground(background(color,24));
        LinearLayout.LayoutParams params=new LinearLayout.LayoutParams(-1,-2); params.bottomMargin=dp(16); page.addView(box,params); return box;
    }
    private Button button(String label,View.OnClickListener action) {
        Button button=new Button(this); button.setText(label); button.setTextSize(14); button.setAllCaps(false); button.setTextColor(accent);
        button.setBackgroundTintList(ColorStateList.valueOf(Color.rgb(229,242,244))); button.setOnClickListener(action); return button;
    }
    private void settings(Intent intent) {
        try{startActivity(intent);}catch(android.content.ActivityNotFoundException e){android.widget.Toast.makeText(this,"系统未提供此设置入口",android.widget.Toast.LENGTH_LONG).show();}
    }
    private boolean enabled() {
        String value=Settings.Secure.getString(getContentResolver(),Settings.Secure.ENABLED_ACCESSIBILITY_SERVICES);
        if(value==null)return false; ComponentName service=new ComponentName(this,TreeService.class);
        for(String entry:value.split(":"))if(service.equals(ComponentName.unflattenFromString(entry)))return true; return false;
    }
    private void permission(LinearLayout box,String title,String description,String action,View.OnClickListener listener) {
        LinearLayout row=new LinearLayout(this);row.setGravity(Gravity.CENTER_VERTICAL);
        LinearLayout labels=new LinearLayout(this);labels.setOrientation(LinearLayout.VERTICAL);labels.addView(text(title,16,ink,true));gap(labels,5);labels.addView(text(description,13,muted,false));
        row.addView(labels,new LinearLayout.LayoutParams(0,-2,1));
        LinearLayout.LayoutParams buttonParams=new LinearLayout.LayoutParams(-2,dp(48));buttonParams.leftMargin=dp(12);row.addView(button(action,listener),buttonParams);box.addView(row);
    }
    private void render() {
        ScrollView scroll=new ScrollView(this);scroll.setFillViewport(true);scroll.setBackgroundColor(Color.rgb(242,246,248));
        page=new LinearLayout(this);page.setOrientation(LinearLayout.VERTICAL);page.setPadding(dp(24),dp(48),dp(24),dp(24));scroll.addView(page);setContentView(scroll);
        scroll.setOnApplyWindowInsetsListener((v,insets)->{page.setPadding(dp(24),dp(28)+insets.getSystemWindowInsetTop(),dp(24),dp(24)+insets.getSystemWindowInsetBottom());return insets;});
        LinearLayout brand=new LinearLayout(this);brand.setGravity(Gravity.CENTER_VERTICAL);
        ImageView icon=new ImageView(this);icon.setImageResource(getResources().getIdentifier("vilox_icon","drawable",getPackageName()));icon.setBackground(background(ink,14));icon.setClipToOutline(true);icon.setImportantForAccessibility(View.IMPORTANT_FOR_ACCESSIBILITY_NO);brand.addView(icon,new LinearLayout.LayoutParams(dp(56),dp(56)));
        LinearLayout labels=new LinearLayout(this);labels.setOrientation(LinearLayout.VERTICAL);labels.addView(text("Vilox Run",28,ink,true));labels.addView(text("手机自动化执行端",13,muted,false));LinearLayout.LayoutParams lp=new LinearLayout.LayoutParams(-2,-2);lp.leftMargin=dp(16);brand.addView(labels,lp);page.addView(brand);gap(page,28);
        boolean enabled=enabled(),listening=TreeService.isListening(),ready=enabled&&listening;
        LinearLayout status=card(Color.rgb(13,34,49));status.addView(text(ready?"●  设备服务已启动":"○  设备服务未就绪",13,Color.rgb(78,220,208),true));gap(status,16);
        connectionText=text("正在核对当前连接",23,Color.WHITE,true);status.addView(connectionText);gap(status,10);
        taskText=text("",14,Color.rgb(177,198,209),false);status.addView(taskText);
        gap(status,20);Button refresh=button("刷新连接状态",v->render());status.addView(refresh,new LinearLayout.LayoutParams(-1,dp(48)));
        status.addView(button("停止当前任务",v->{TreeService service=TreeService.running();if(service!=null){service.control.localStop();updateStatus();}}));
        status.addView(button("禁止接收新任务",v->{TreeService service=TreeService.running();if(service!=null){service.control.localBlock(this,true);updateStatus();}}));
        status.addView(button("允许接收新任务",v->{TreeService service=TreeService.running();if(service!=null){service.control.localBlock(this,false);updateStatus();}}));
        page.addView(text("权限与运行",13,muted,true));gap(page,12);LinearLayout permissions=card(Color.WHITE);
        permission(permissions,"设备控制",enabled?"无障碍权限已开启":"需要开启无障碍权限","管理",v->settings(new Intent(Settings.ACTION_ACCESSIBILITY_SETTINGS)));
        gap(permissions,20);View divider=new View(this);divider.setBackgroundColor(Color.rgb(237,241,245));permissions.addView(divider,new LinearLayout.LayoutParams(-1,dp(1)));gap(permissions,20);
        PowerManager power=(PowerManager)getSystemService(POWER_SERVICE);boolean exempt=power!=null&&power.isIgnoringBatteryOptimizations(getPackageName());
        permission(permissions,"后台运行",exempt?"Android 电池优化已豁免":"建议允许持续后台运行","设置",v->settings(new Intent(Settings.ACTION_APPLICATION_DETAILS_SETTINGS,Uri.parse("package:"+getPackageName()))));
        LinearLayout connection=card(Color.WHITE);
        connection.addView(text("连接详情",16,ink,true));gap(connection,14);
        detailText=text("",14,muted,false);connection.addView(detailText);
        LinearLayout proxy=card(Color.WHITE);proxy.addView(text("电脑网络代理 · 无需 USB",16,ink,true));
        EditText address=new EditText(this);address.setHint("电脑 IP 或主机名:端口");address.setSingleLine(true);address.setText(getPreferences(0).getString("proxy", ""));proxy.addView(address);
        proxyText=text(getPreferences(0).getString("proxyResult", "尚未检查。控制连接与业务代理分别验证。"),13,muted,false);proxy.addView(proxyText);
        proxy.addView(button("测试代理连接",v->{String value=address.getText().toString().trim();getPreferences(0).edit().putString("proxy",value).apply();proxyText.setText("正在检查电脑代理…");new Thread(()->probeProxy(value),"vilox-proxy-probe").start();}));
        proxy.addView(button("打开 Wi-Fi 代理设置",v->settings(new Intent(Settings.ACTION_WIFI_SETTINGS))));
        updateStatus();
    }
    private void updateStatus() {
        TreeService service=TreeService.running();
        if(connectionText==null)return;
        if(service==null||service.control==null){connectionText.setText("电脑未连接");taskText.setText("请开启设备控制，然后从电脑接入此设备。");detailText.setText("本地服务未就绪；未验证 ADB 或无线连接。");return;}
        try {
            JSONObject state=service.control.status(TreeService.busy());String connection=state.getString("state");
            connectionText.setText(connection.equals("connected")?"已连接："+state.getString("peer"):connection.equals("disabled")?"已禁止接收任务":connection.equals("stopped")?"已停止后续输入":"电脑连接已断开");
            taskText.setText((state.getString("task").isEmpty()?"暂无当前任务":state.getString("task")+"\n"+state.getString("appId"))+"\n阶段："+state.getString("taskPhase"));
            detailText.setText("本地监听："+(TreeService.isListening()?"正常":"不可用")+"\n最近通信："+(state.getLong("lastSeenAgeMs")/1000)+" 秒前\n原生操作："+(state.getBoolean("nativeQuiescent")?"已结算":"仍在执行，停止结果待确认")+"\n故障记录："+(state.getBoolean("historyAvailable")?"可读取":"存储异常")+"\n采集器："+TreeService.collectorRevision());
            org.json.JSONArray history=service.control.request(new JSONObject().put("operation","history"),TreeService.busy()).getJSONArray("history");
            for(int i=history.length()-1;i>=0;i--){JSONObject event=history.getJSONObject(i);if(event.optString("event").equals("request_failed")){detailText.append("\n最近失败阶段："+event.optString("phase")+"\n输入已派发："+(event.optBoolean("dispatched")?"是，结果需核对":"否"));break;}}
        } catch(Exception e) {detailText.setText("当前会话状态无法确认，请在电脑读取 Run 诊断。");}
    }
    private void probeProxy(String raw) {
        String message;
        HttpURLConnection connection=null;
        try {
            String[] parts=raw.split(":",-1);if(parts.length!=2||!parts[0].matches("[A-Za-z0-9.-]{1,253}"))throw new IllegalArgumentException();int port=Integer.parseInt(parts[1]);if(port<1||port>65535)throw new IllegalArgumentException();
            connection=(HttpURLConnection)new URL("http://vilox-proxy.test/__vilox__/probe").openConnection(new Proxy(Proxy.Type.HTTP,new InetSocketAddress(parts[0],port)));connection.setConnectTimeout(4000);connection.setReadTimeout(4000);connection.setInstanceFollowRedirects(false);
            if(connection.getResponseCode()!=200)throw new IllegalStateException();java.io.ByteArrayOutputStream bytes=new java.io.ByteArrayOutputStream();try(java.io.InputStream input=connection.getInputStream()){byte[] buffer=new byte[1024];int n;while((n=input.read(buffer))!=-1){bytes.write(buffer,0,n);if(bytes.size()>4096)break;}}byte[] body=bytes.toByteArray();if(body.length>4096||!new JSONObject(new String(body,java.nio.charset.StandardCharsets.UTF_8)).optBoolean("viloxProxy"))throw new IllegalStateException();
            message="已连接电脑 Vilox 代理。此检查只验证 HTTP 通路；目标 App 的 HTTPS 信任和 Mock 命中仍需单独验证。";
        } catch(Exception e) {message="代理未通过检查。核对电脑地址、监听、防火墙及 Wi-Fi 网络；没有证明目标 App 已走代理。";}
        finally {if(connection!=null)connection.disconnect();}
        final String result=message;runOnUiThread(()->{getPreferences(0).edit().putString("proxyResult",result).apply();if(proxyText!=null)proxyText.setText(result);});
    }
}
