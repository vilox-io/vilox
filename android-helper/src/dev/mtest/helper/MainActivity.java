package dev.mtest.helper;

import android.app.Activity;
import android.os.Bundle;
import android.content.Intent;
import android.provider.Settings;
import android.widget.Button;
import android.widget.LinearLayout;
import android.widget.TextView;

public final class MainActivity extends Activity {
    @Override public void onCreate(Bundle state) {
        super.onCreate(state);
        LinearLayout layout = new LinearLayout(this);
        layout.setOrientation(LinearLayout.VERTICAL);
        layout.setPadding(40, 70, 40, 40);
        TextView text = new TextView(this);
        text.setText("MTest Device Helper\n\n为 MTest 提供按需控件树、点击、滑动及文本填充。\n\n开启无障碍后，MTest 可读取和操作屏幕上其他 App。只接受本机已授权的 ADB 通道，不连接网络。标记为密码的节点不返回文本。\n\n点击下面按钮，在系统设置中找到 MTest Device Helper 并开启。测试结束后可以在同一处关闭。");
        text.setTextSize(18);
        layout.addView(text);
        Button button = new Button(this);
        button.setText("打开无障碍设置");
        button.setOnClickListener(v -> startActivity(new Intent(Settings.ACTION_ACCESSIBILITY_SETTINGS)));
        layout.addView(button);
        Button diagnostics = new Button(this);
        diagnostics.setText("设备诊断面板");
        diagnostics.setOnClickListener(v -> {
            LinearLayout panel=new LinearLayout(this);panel.setOrientation(LinearLayout.VERTICAL);panel.setPadding(40,70,40,40);
            android.widget.EditText field=new android.widget.EditText(this);field.setHint("输入验证");field.setContentDescription("mtest-input");panel.addView(field);
            Button disabled=new Button(this);disabled.setText("禁用按钮");disabled.setEnabled(false);panel.addView(disabled);
            Button enabled=new Button(this);enabled.setText("点击验证");enabled.setOnClickListener(w->enabled.setText("点击成功"));panel.addView(enabled);
            setContentView(panel);
        });
        layout.addView(diagnostics);
        Button scrollTest=new Button(this);scrollTest.setText("滚动诊断面板");scrollTest.setOnClickListener(v->{
            android.widget.ScrollView scroll=new android.widget.ScrollView(this);scroll.setContentDescription("mtest-list");
            LinearLayout rows=new LinearLayout(this);rows.setOrientation(LinearLayout.VERTICAL);
            for(int i=0;i<45;i++){final int index=i;LinearLayout card=new LinearLayout(this);card.setOrientation(LinearLayout.VERTICAL);card.setContentDescription("卡片"+i);card.setPadding(24,24,24,24);
                TextView title=new TextView(this);title.setText("场景 "+i);title.setTextSize(20);card.addView(title);
                Button action=new Button(this);action.setText("下载");action.setOnClickListener(w->action.setText("已选择 "+index));card.addView(action);rows.addView(card);}
            scroll.addView(rows);setContentView(scroll);
        });layout.addView(scrollTest);

        Button webButton=new Button(this);webButton.setText("WebView 诊断面板");webButton.setOnClickListener(v->{
            android.webkit.WebView.setWebContentsDebuggingEnabled(true);
            android.webkit.WebView web=new android.webkit.WebView(this);web.getSettings().setJavaScriptEnabled(true);
            web.loadDataWithBaseURL("https://mtest.invalid/", "<html><body><h1 id='result'>MTest WebView</h1><input id='name'><button id='submit' onclick=\"document.getElementById('result').innerText='完成'\">验证</button><button class='duplicate'>重复</button><button class='duplicate'>重复</button><div id='shadow-host'></div><iframe id='frame' srcdoc=\"<input id='nested'><button id='nested-button' onclick=&#34;document.body.dataset.done='yes'&#34;>子页面</button>\"></iframe><script>document.getElementById('shadow-host').attachShadow({mode:'open'}).innerHTML=\"<input id='shadow-input'><button id='shadow-button'>Shadow</button>\";</script></body></html>", "text/html", "UTF-8", null);
            setContentView(web);
        });layout.addView(webButton);
        setContentView(layout);
    }
}
