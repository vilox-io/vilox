package dev.vela.demo;

import android.app.Activity;
import android.graphics.Color;
import android.graphics.Typeface;
import android.graphics.drawable.GradientDrawable;
import android.os.Bundle;
import android.text.Editable;
import android.text.TextWatcher;
import android.view.ViewGroup;
import android.view.Window;
import android.widget.Button;
import android.widget.EditText;
import android.widget.LinearLayout;
import android.widget.ScrollView;
import android.widget.TextView;

public final class MainActivity extends Activity {
    private int taps;

    private int dp(int value) {
        return Math.round(value * getResources().getDisplayMetrics().density);
    }

    private GradientDrawable background(int color, float radius, int strokeColor) {
        GradientDrawable shape = new GradientDrawable();
        shape.setColor(color);
        shape.setCornerRadius(dp((int) radius));
        if (strokeColor != Color.TRANSPARENT) shape.setStroke(dp(1), strokeColor);
        return shape;
    }

    private <T extends android.view.View> T add(LinearLayout parent, T view, int top) {
        LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT);
        params.topMargin = dp(top);
        parent.addView(view, params);
        return view;
    }

    @Override public void onCreate(Bundle state) {
        super.onCreate(state);
        Window window = getWindow();
        window.setStatusBarColor(Color.rgb(17, 24, 39));
        window.setNavigationBarColor(Color.rgb(17, 24, 39));

        ScrollView scroll = new ScrollView(this);
        scroll.setContentDescription("vela-list");
        scroll.setBackgroundColor(Color.rgb(244, 246, 250));
        LinearLayout content = new LinearLayout(this);
        content.setOrientation(LinearLayout.VERTICAL);
        content.setPadding(dp(20), dp(24), dp(20), dp(32));
        scroll.addView(content);

        TextView title = add(content, new TextView(this), 0);
        title.setText("Vela Demo");
        title.setTextSize(28);
        title.setTypeface(Typeface.DEFAULT, Typeface.BOLD);
        title.setTextColor(Color.rgb(24, 32, 52));
        title.setContentDescription("vela-title");

        TextView subtitle = add(content, new TextView(this), 6);
        subtitle.setText("Cross-platform provider contract");
        subtitle.setTextSize(15);
        subtitle.setTextColor(Color.rgb(102, 112, 133));
        subtitle.setContentDescription("vela-subtitle");

        EditText input = add(content, new EditText(this), 22);
        input.setHint("Enter test text");
        input.setSingleLine(true);
        input.setTextSize(17);
        input.setPadding(dp(14), dp(12), dp(14), dp(12));
        input.setBackground(background(Color.WHITE, 12, Color.rgb(216, 222, 232)));
        input.setContentDescription("vela-input");

        TextView echo = add(content, new TextView(this), 14);
        echo.setText("Value: ");
        echo.setTextSize(16);
        echo.setTextColor(Color.rgb(64, 80, 106));
        echo.setContentDescription("vela-echo");
        input.addTextChangedListener(new TextWatcher() {
            public void beforeTextChanged(CharSequence s, int start, int count, int after) {}
            public void onTextChanged(CharSequence s, int start, int before, int count) { echo.setText("Value: " + s); }
            public void afterTextChanged(Editable editable) {}
        });

        Button submit = add(content, new Button(this), 16);
        submit.setText("Submit");
        submit.setTextColor(Color.WHITE);
        submit.setTextSize(16);
        submit.setAllCaps(false);
        submit.setBackground(background(Color.rgb(251, 114, 153), 12, Color.TRANSPARENT));
        submit.setContentDescription("vela-submit");

        TextView submitted = add(content, new TextView(this), 14);
        submitted.setText("Submitted: ");
        submitted.setTextSize(16);
        submitted.setTextColor(Color.rgb(64, 80, 106));
        submitted.setContentDescription("vela-submitted");
        submit.setOnClickListener(view -> {
            submitted.setText("Submitted: " + input.getText());
            input.clearFocus();
            android.view.inputmethod.InputMethodManager keyboard =
                (android.view.inputmethod.InputMethodManager) getSystemService(INPUT_METHOD_SERVICE);
            keyboard.hideSoftInputFromWindow(input.getWindowToken(), 0);
        });

        Button counter = add(content, new Button(this), 16);
        counter.setText("Tap count: 0");
        counter.setTextSize(16);
        counter.setTextColor(Color.rgb(36, 89, 166));
        counter.setAllCaps(false);
        counter.setBackground(background(Color.WHITE, 12, Color.rgb(36, 89, 166)));
        counter.setContentDescription("vela-counter");
        counter.setOnClickListener(view -> counter.setText("Tap count: " + (++taps)));

        TextView section = add(content, new TextView(this), 26);
        section.setText("Scrollable fixtures");
        section.setTextSize(18);
        section.setTypeface(Typeface.DEFAULT, Typeface.BOLD);
        section.setTextColor(Color.rgb(24, 32, 52));

        for (int index = 0; index < 12; index++) {
            TextView row = add(content, new TextView(this), 9);
            row.setText("Fixture row " + index);
            row.setTextSize(16);
            row.setTextColor(Color.rgb(30, 42, 62));
            row.setPadding(dp(16), dp(16), dp(16), dp(16));
            row.setBackground(background(Color.WHITE, 12, Color.rgb(222, 227, 236)));
            row.setContentDescription("vela-row-" + index);
        }
        setContentView(scroll);
    }
}
