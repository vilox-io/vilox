package dev.vilox.demo;

import android.app.Activity;
import android.graphics.Typeface;
import android.text.InputType;
import android.view.View;
import android.view.ViewGroup;
import android.widget.Button;
import android.widget.EditText;
import android.widget.LinearLayout;
import android.widget.ScrollView;
import android.widget.TextView;
import java.net.URLEncoder;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import org.json.JSONArray;
import org.json.JSONObject;

final class BusinessPage implements AutoCloseable {
    private final Activity activity;
    private final ExecutorService requests = Executors.newSingleThreadExecutor();
    private DemoNetworkClient client;
    private volatile boolean closed;
    private boolean pending;
    private String token = "";
    final View view;

    private <T extends View> T add(LinearLayout column, T value, String id) {
        value.setContentDescription(id);
        LinearLayout.LayoutParams size = new LinearLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT);
        size.topMargin = 12;
        column.addView(value, size);
        return value;
    }

    BusinessPage(Activity activity, Runnable back) {
        this.activity = activity;
        ScrollView scroll = new ScrollView(activity);
        LinearLayout column = new LinearLayout(activity);
        column.setOrientation(LinearLayout.VERTICAL);
        column.setPadding(24, 32, 24, 32);
        scroll.addView(column);
        view = scroll;
        Button exit = add(column, new Button(activity), "vilox-close-business");
        exit.setText("Back"); exit.setAllCaps(false);
        exit.setOnClickListener(button -> { close(); back.run(); });
        TextView title = add(column, new TextView(activity), "business-title");
        title.setText("Business network"); title.setTextSize(24); title.setTypeface(null, Typeface.BOLD);
        TextView status = add(column, new TextView(activity), "business-status");
        status.setText("Business: idle");
        EditText username = add(column, new EditText(activity), "username");
        username.setSingleLine(true); username.setHint("Fixture username"); username.setInputType(InputType.TYPE_CLASS_TEXT | InputType.TYPE_TEXT_FLAG_NO_SUGGESTIONS);
        EditText password = add(column, new EditText(activity), "password");
        password.setSingleLine(true); password.setHint("Fixture password"); password.setInputType(InputType.TYPE_CLASS_TEXT | InputType.TYPE_TEXT_VARIATION_PASSWORD);
        password.setImeOptions(android.view.inputmethod.EditorInfo.IME_ACTION_DONE);
        password.setOnEditorActionListener((field, action, event) -> { hideKeyboard(password); return true; });
        Button login = add(column, new Button(activity), "login");
        login.setText("Log in"); login.setAllCaps(false);
        TextView greeting = add(column, new TextView(activity), "greeting"); greeting.setText("未登录");
        TextView badge = add(column, new TextView(activity), "badge"); badge.setText("—");
        EditText query = add(column, new EditText(activity), "search-input");
        query.setSingleLine(true); query.setHint("Search fixture catalog");
        query.setImeOptions(android.view.inputmethod.EditorInfo.IME_ACTION_DONE);
        query.setOnEditorActionListener((field, action, event) -> { hideKeyboard(query); return true; });
        Button search = add(column, new Button(activity), "search-submit"); search.setText("Search"); search.setAllCaps(false);
        TextView count = add(column, new TextView(activity), "search-count"); count.setText("Results: idle");
        TextView empty = add(column, new TextView(activity), "empty-state"); empty.setText("没有找到结果"); empty.setVisibility(View.GONE);
        TextView results = add(column, new TextView(activity), "search-results");
        try { client = new DemoNetworkClient(activity.getIntent()); }
        catch (Exception error) { status.setText("Business error: " + error.getMessage()); login.setEnabled(false); search.setEnabled(false); }
        login.setOnClickListener(button -> {
            if (closed || pending) return;
            pending = true; login.setEnabled(false); search.setEnabled(false);
            String name = username.getText().toString(), secret = password.getText().toString();
            hideKeyboard(password); status.setText("Business: pending");
            requests.execute(() -> {
                try {
                    JSONObject body = new JSONObject().put("username", name).put("password", secret);
                    JSONObject signedIn = client.request("POST", "/login", body, "");
                    String currentToken = signedIn.getString("sessionToken");
                    JSONObject home = client.request("GET", "/home", null, currentToken);
                    JSONObject profile = client.request("GET", "/profile", null, currentToken);
                    String hello = home.getString("greeting"), label = profile.getString("label");
                    activity.runOnUiThread(() -> { if (!closed) { pending = false; login.setEnabled(true); search.setEnabled(true); token = currentToken; greeting.setText(hello); badge.setText(label); status.setText("Business: ready"); } });
                } catch (Exception error) {
                    activity.runOnUiThread(() -> { if (!closed) { pending = false; login.setEnabled(true); search.setEnabled(true); token = ""; greeting.setText("未登录"); badge.setText("—"); status.setText("Business error: " + error.getMessage()); } });
                }
            });
        });
        search.setOnClickListener(button -> {
            if (closed || pending) return;
            pending = true; login.setEnabled(false); search.setEnabled(false);
            String value = query.getText().toString(), currentToken = token;
            hideKeyboard(query); status.setText("Business: pending"); empty.setVisibility(View.GONE); results.setText("");
            requests.execute(() -> {
                try {
                    if (currentToken.isEmpty()) throw new Exception("Login required");
                    JSONObject found = client.request("GET", "/search?q=" + URLEncoder.encode(value, "UTF-8"), null, currentToken);
                    JSONArray items = found.getJSONArray("items");
                    if (found.getInt("total") != items.length()) throw new Exception("Invalid fixture search response");
                    StringBuilder titles = new StringBuilder();
                    for (int i = 0; i < items.length(); i++) { if (i > 0) titles.append('\n'); titles.append(items.getJSONObject(i).getString("title")); }
                    String text = titles.toString();
                    activity.runOnUiThread(() -> { if (!closed) { pending = false; login.setEnabled(true); search.setEnabled(true); count.setText("Results: " + items.length()); empty.setVisibility(items.length() == 0 ? View.VISIBLE : View.GONE); results.setText(text); status.setText("Business: ready"); } });
                } catch (Exception error) {
                    activity.runOnUiThread(() -> { if (!closed) { pending = false; login.setEnabled(true); search.setEnabled(true); count.setText("Results: error"); status.setText("Business error: " + error.getMessage()); } });
                }
            });
        });
    }

    private void hideKeyboard(EditText input) {
        input.clearFocus();
        ((android.view.inputmethod.InputMethodManager) activity.getSystemService(Activity.INPUT_METHOD_SERVICE)).hideSoftInputFromWindow(input.getWindowToken(), 0);
    }

    public void close() {
        closed = true;
        if (client != null) client.close();
        requests.shutdownNow();
    }
}
