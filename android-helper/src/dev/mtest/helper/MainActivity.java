package dev.mtest.helper;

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

/** Phone setup and local service diagnostics. No test fixtures or automatic device actions. */
public final class MainActivity extends Activity {
    private LinearLayout page;
    private final int ink=Color.rgb(23,38,54), muted=Color.rgb(101,116,132), accent=Color.rgb(9,104,119);
    private int dp(int n) { return Math.round(n*getResources().getDisplayMetrics().density); }
    @Override public void onCreate(Bundle state) {
        super.onCreate(state);
        getWindow().getDecorView().setSystemUiVisibility(View.SYSTEM_UI_FLAG_LIGHT_STATUS_BAR|View.SYSTEM_UI_FLAG_LIGHT_NAVIGATION_BAR);
    }
    @Override public void onResume() { super.onResume(); render(); }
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
        ImageView icon=new ImageView(this);icon.setImageResource(getResources().getIdentifier("vela_icon","drawable",getPackageName()));icon.setBackground(background(ink,14));icon.setClipToOutline(true);icon.setImportantForAccessibility(View.IMPORTANT_FOR_ACCESSIBILITY_NO);brand.addView(icon,new LinearLayout.LayoutParams(dp(56),dp(56)));
        LinearLayout labels=new LinearLayout(this);labels.setOrientation(LinearLayout.VERTICAL);labels.addView(text("Vela Run",28,ink,true));labels.addView(text("手机自动化执行端",13,muted,false));LinearLayout.LayoutParams lp=new LinearLayout.LayoutParams(-2,-2);lp.leftMargin=dp(16);brand.addView(labels,lp);page.addView(brand);gap(page,28);
        boolean enabled=enabled(),listening=TreeService.isListening(),ready=enabled&&listening;
        LinearLayout status=card(Color.rgb(13,34,49));status.addView(text(ready?"●  设备服务已启动":"○  设备服务未就绪",13,Color.rgb(78,220,208),true));gap(status,16);
        status.addView(text(ready?"从电脑开始任务":enabled?"等待服务启动":"开启设备控制",26,Color.WHITE,true));gap(status,10);
        status.addView(text(ready?"在 Vela 中选择这台手机，即可开始操作。":enabled?"权限已开启。刷新状态，检查本地服务。":"允许读取界面与执行点击、滑动等操作。",14,Color.rgb(177,198,209),false));
        gap(status,20);Button refresh=button("刷新连接状态",v->render());status.addView(refresh,new LinearLayout.LayoutParams(-1,dp(48)));
        page.addView(text("权限与运行",13,muted,true));gap(page,12);LinearLayout permissions=card(Color.WHITE);
        permission(permissions,"设备控制",enabled?"无障碍权限已开启":"需要开启无障碍权限","管理",v->settings(new Intent(Settings.ACTION_ACCESSIBILITY_SETTINGS)));
        gap(permissions,20);View divider=new View(this);divider.setBackgroundColor(Color.rgb(237,241,245));permissions.addView(divider,new LinearLayout.LayoutParams(-1,dp(1)));gap(permissions,20);
        PowerManager power=(PowerManager)getSystemService(POWER_SERVICE);boolean exempt=power!=null&&power.isIgnoringBatteryOptimizations(getPackageName());
        permission(permissions,"后台运行",exempt?"Android 电池优化已豁免":"建议允许持续后台运行","设置",v->settings(new Intent(Settings.ACTION_APPLICATION_DETAILS_SETTINGS,Uri.parse("package:"+getPackageName()))));
        LinearLayout connection=card(Color.WHITE);
        connection.addView(text("连接详情",16,ink,true));gap(connection,14);
        connection.addView(text("本地服务    "+(listening?"正在监听":"未监听")+"\n控制通道    已授权 ADB\n网络监听    未开启\n协议版本    1 · 采集器 "+TreeService.collectorRevision(),14,muted,false));
    }
}
