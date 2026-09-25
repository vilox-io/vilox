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
        text.setText("MTest Device Helper\n\n为 MTest 提供快速、按需的控件树读取。\n\n开启无障碍后，可读取屏幕上其他 App 的控件信息。只接受本机已授权的 ADB 通道，不连接网络。标记为密码的节点不返回文本。\n\n点击下面按钮，在系统设置中找到 MTest Device Helper 并开启。测试结束后可以在同一处关闭。");
        text.setTextSize(18);
        layout.addView(text);
        Button button = new Button(this);
        button.setText("打开无障碍设置");
        button.setOnClickListener(v -> startActivity(new Intent(Settings.ACTION_ACCESSIBILITY_SETTINGS)));
        layout.addView(button);
        setContentView(layout);
    }
}
