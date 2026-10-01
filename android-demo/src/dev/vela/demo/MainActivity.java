package dev.vela.demo;

import android.app.Activity;
import android.os.Bundle;
import android.widget.Button;
import android.widget.LinearLayout;
import android.widget.TextView;

public final class MainActivity extends Activity {
    private boolean scenario;
    @Override public void onBackPressed() { if (scenario) recreate(); else super.onBackPressed(); }
    @Override public void onCreate(Bundle state) {
        super.onCreate(state);
        LinearLayout layout = new LinearLayout(this);
        layout.setOrientation(LinearLayout.VERTICAL);
        layout.setPadding(40, 70, 40, 40);
        TextView text = new TextView(this);
        text.setText("Vela Demo\n\n独立测试样本：输入、点击、滚动与 WebView。\n\n此 App 不提供设备控制服务，也不需要无障碍权限。使用电脑上的 Vela 控制它，验证设备底座。\n\n选择下面的测试场景开始。");
        text.setTextSize(18);
        layout.addView(text);
        Button diagnostics = new Button(this);
        diagnostics.setText("设备诊断面板");
        diagnostics.setOnClickListener(v -> {
            LinearLayout panel=new LinearLayout(this);panel.setOrientation(LinearLayout.VERTICAL);panel.setPadding(40,70,40,40);
            android.widget.EditText field=new android.widget.EditText(this);field.setHint("输入验证");field.setContentDescription("mtest-input");panel.addView(field);
            Button disabled=new Button(this);disabled.setText("禁用按钮");disabled.setEnabled(false);panel.addView(disabled);
            Button enabled=new Button(this);enabled.setText("点击验证");enabled.setOnClickListener(w->enabled.setText("点击成功"));panel.addView(enabled);
            scenario=true; setContentView(panel);
        });
        layout.addView(diagnostics);
        Button scrollTest=new Button(this);scrollTest.setText("滚动诊断面板");scrollTest.setOnClickListener(v->{
            android.widget.ScrollView scroll=new android.widget.ScrollView(this);scroll.setContentDescription("mtest-list");
            LinearLayout rows=new LinearLayout(this);rows.setOrientation(LinearLayout.VERTICAL);
            for(int i=0;i<45;i++){final int index=i;LinearLayout card=new LinearLayout(this);card.setOrientation(LinearLayout.VERTICAL);card.setContentDescription("卡片"+i);card.setPadding(24,24,24,24);
                TextView title=new TextView(this);title.setText("场景 "+i);title.setTextSize(20);card.addView(title);
                Button action=new Button(this);action.setText("下载");action.setOnClickListener(w->action.setText("已选择 "+index));card.addView(action);rows.addView(card);}
            scroll.addView(rows);scenario=true;setContentView(scroll);
        });layout.addView(scrollTest);

        Button webButton=new Button(this);webButton.setText("WebView 诊断面板");webButton.setOnClickListener(v->{
            android.webkit.WebView.setWebContentsDebuggingEnabled(true);
            android.webkit.WebView web=new android.webkit.WebView(this);web.getSettings().setJavaScriptEnabled(true);
            web.loadDataWithBaseURL("https://mtest.invalid/", "<html><body><h1 id='result'>Vela Demo WebView</h1><input id='name'><input id='late-input' oninput=\"document.getElementById('late-at').innerText=String(Date.now())\"><p id='late-at'>not-triggered</p><button id='arm-delay' onclick=\"const original=window.requestAnimationFrame;window.requestAnimationFrame=function(cb){window.requestAnimationFrame=original;return setTimeout(function(){original.call(window,function(at){document.getElementById('delay-state').innerText='fired';cb(at);});},12000);};document.getElementById('delay-state').innerText='armed'\">Arm delayed frame</button><p id='delay-state'>idle</p><input id='focus-replace' onfocus=\"this.outerHTML=this.outerHTML\"><input id='focus-readonly' onfocus=\"this.readOnly=true;document.getElementById('readonly-status').innerText='readonly'\"><p id='readonly-status'>editable</p><input id='input-replace' oninput=\"this.outerHTML=this.outerHTML\"><input type='checkbox' id='checkbox-control' value='original'><button id='hidden-action' style='opacity:0' onclick=\"document.getElementById('hidden-result').innerText='hidden-clicked'\">Invisible</button><p id='hidden-result'>not-clicked</p><button id='submit' onclick=\"document.getElementById('result').innerText='完成'\">验证</button><button class='duplicate'>重复</button><button class='duplicate'>重复</button><div id='shadow-host'></div><iframe id='frame' srcdoc=\"<input id='nested'><button id='nested-button' onclick=&#34;document.body.dataset.done='yes'&#34;>子页面</button>\"></iframe><script>document.getElementById('shadow-host').attachShadow({mode:'open'}).innerHTML=\"<input id='shadow-input'><button id='shadow-button'>Shadow</button>\";</script></body></html>", "text/html", "UTF-8", null);
            scenario=true;setContentView(web);web.setFocusableInTouchMode(true);web.requestFocus();
        });layout.addView(webButton);
        setContentView(layout);
    }
}
