package dev.vilox.demo;

import android.app.Activity;
import android.graphics.Color;
import android.graphics.Typeface;
import android.graphics.drawable.GradientDrawable;
import android.os.Bundle;
import android.text.Editable;
import android.text.TextWatcher;
import android.text.InputFilter;
import android.view.ViewGroup;
import android.view.Window;
import android.widget.Button;
import android.widget.EditText;
import android.widget.LinearLayout;
import android.widget.ScrollView;
import android.widget.TextView;

public final class MainActivity extends Activity {
    private int taps;
    private int confirmations;
    private BusinessPage businessPage;
    private android.webkit.WebView hybridView;
    private ExecutionProbeView executionProbe;

    @Override public void onDestroy() {
        if (executionProbe != null) executionProbe.close();
        if (businessPage != null) businessPage.close();
        if (hybridView != null) hybridView.destroy();
        super.onDestroy();
    }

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

    private void showHybrid(android.view.View home) {
        android.webkit.WebView.setWebContentsDebuggingEnabled(true);
        LinearLayout page = new LinearLayout(this);
        page.setOrientation(LinearLayout.VERTICAL);
        TextView title = add(page, new TextView(this), 8);
        title.setText("Native hybrid host");
        DemoIdentity.bind(title, "vilox-hybrid-host");
        Button back = add(page, new Button(this), 8);
        back.setText("Back"); DemoIdentity.bind(back, "vilox-close-hybrid");
        android.webkit.WebView web = new android.webkit.WebView(this);
        hybridView = web;
        back.setOnClickListener(view -> { web.destroy(); hybridView = null; if (home == null) finish(); else setContentView(home); });
        DemoIdentity.bind(web, "vilox-hybrid-webview");
        web.setFocusableInTouchMode(true);
        web.getSettings().setJavaScriptEnabled(true);
        page.addView(web, new LinearLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, 0, 1));
        setContentView(page);
        web.requestFocus();
        web.loadUrl("file:///android_asset/hybrid.html");
    }

    @Override public void onCreate(Bundle state) {
        super.onCreate(state);
        // Target 35 enforces edge-to-edge on Android 15+. Apply insets once at
        // the Activity content root so every page, including replacements, fits.
        // Earlier Android versions retain the framework's fitted decor.
        if (android.os.Build.VERSION.SDK_INT >= 35) {
            android.view.View root = findViewById(android.R.id.content);
            root.setOnApplyWindowInsetsListener((view, insets) -> {
                android.graphics.Insets occupied = insets.getInsets(android.view.WindowInsets.Type.systemBars()
                        | android.view.WindowInsets.Type.displayCutout() | android.view.WindowInsets.Type.ime());
                view.setPadding(occupied.left, occupied.top, occupied.right, occupied.bottom);
                return android.view.WindowInsets.CONSUMED;
            });
            root.requestApplyInsets();
        }
        if (getIntent().getData() != null && "vilox-demo".equals(getIntent().getData().getScheme()) && "crash".equals(getIntent().getData().getHost())) { throw new IllegalStateException("Vilox native crash diagnostic fixture"); }
        if (getIntent().getData() != null && "vilox-demo".equals(getIntent().getData().getScheme()) && "hybrid".equals(getIntent().getData().getHost())) { showHybrid(null); return; }
        Window window = getWindow();
        window.setStatusBarColor(Color.rgb(17, 24, 39));
        window.setNavigationBarColor(Color.rgb(17, 24, 39));
        if (getIntent().hasExtra("VILOX_DEMO_SCENARIO")) {
            String scenario = getIntent().getStringExtra("VILOX_DEMO_SCENARIO");
            if (scenario == null) throw new IllegalArgumentException("VILOX_DEMO_SCENARIO must be a string");
            executionProbe = new ExecutionProbeView(this, scenario);
            setContentView(executionProbe);
            return;
        }

        ScrollView scroll = new ScrollView(this);
        DemoIdentity.bind(scroll, "vilox-list");
        scroll.setBackgroundColor(Color.rgb(244, 246, 250));
        LinearLayout content = new LinearLayout(this);
        content.setOrientation(LinearLayout.VERTICAL);
        content.setPadding(dp(20), dp(24), dp(20), dp(32));
        scroll.addView(content);

        TextView title = add(content, new TextView(this), 0);
        title.setText("Vilox Demo");
        title.setTextSize(28);
        title.setTypeface(Typeface.DEFAULT, Typeface.BOLD);
        title.setTextColor(Color.rgb(24, 32, 52));
        DemoIdentity.bind(title, "vilox-title");

        TextView subtitle = add(content, new TextView(this), 6);
        subtitle.setText("Cross-platform provider contract");
        subtitle.setTextSize(15);
        subtitle.setTextColor(Color.rgb(102, 112, 133));
        DemoIdentity.bind(subtitle, "vilox-subtitle");

        Button nested = add(content, new Button(this), 12);
        nested.setText("Nested lists");nested.setAllCaps(false);DemoIdentity.bind(nested, "vilox-open-lists");
        nested.setOnClickListener(view -> showLists(scroll));

        Button hybrid = add(content, new Button(this), 8);
        hybrid.setText("Hybrid form"); hybrid.setAllCaps(false); DemoIdentity.bind(hybrid, "vilox-open-hybrid");
        hybrid.setOnClickListener(view -> showHybrid(scroll));
        Button business = add(content, new Button(this), 8);
        business.setText("Business network"); business.setAllCaps(false); DemoIdentity.bind(business, "vilox-open-business");
        business.setOnClickListener(view -> {
            if (businessPage != null) businessPage.close();
            businessPage = new BusinessPage(this, () -> setContentView(scroll));
            setContentView(businessPage.view);
        });

        EditText input = add(content, new EditText(this), 22);
        input.setHint("Enter test text");
        input.setSingleLine(true);
        input.setFilters(new InputFilter[]{new InputFilter.LengthFilter(10000)});
        input.setTextSize(17);
        input.setPadding(dp(14), dp(12), dp(14), dp(12));
        input.setBackground(background(Color.WHITE, 12, Color.rgb(216, 222, 232)));
        DemoIdentity.bind(input, "vilox-input");

        TextView echo = add(content, new TextView(this), 14);
        echo.setText("Value: ");
        echo.setTextSize(16);
        echo.setTextColor(Color.rgb(64, 80, 106));
        DemoIdentity.bind(echo, "vilox-echo");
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
        DemoIdentity.bind(submit, "vilox-submit");

        TextView submitted = add(content, new TextView(this), 14);
        submitted.setText("Submitted: ");
        submitted.setTextSize(16);
        submitted.setTextColor(Color.rgb(64, 80, 106));
        DemoIdentity.bind(submitted, "vilox-submitted");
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
        DemoIdentity.bind(counter, "vilox-counter");
        counter.setOnClickListener(view -> counter.setText("Tap count: " + (++taps)));

        TextView dialogResult=add(content,new TextView(this),12);dialogResult.setText("Dialog confirmations: 0");DemoIdentity.bind(dialogResult, "vilox-dialog-result");
        Button dialog=add(content,new Button(this),8);dialog.setText("Open dialog");dialog.setAllCaps(false);DemoIdentity.bind(dialog, "vilox-open-dialog");
        dialog.setOnClickListener(view->{
            android.app.AlertDialog shown=new android.app.AlertDialog.Builder(this).setTitle("Confirm action")
                .setMessage("The page stays unchanged until confirmation.").setNegativeButton("Cancel",(d,which)->{})
                .setPositiveButton("Confirm",(d,which)->dialogResult.setText("Dialog confirmations: "+(++confirmations))).show();
            shown.getButton(android.app.AlertDialog.BUTTON_POSITIVE).setAllCaps(false);
            shown.getButton(android.app.AlertDialog.BUTTON_NEGATIVE).setAllCaps(false);
        });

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
            DemoIdentity.bind(row, "vilox-row-" + index);
        }
        EditText proxy=add(content,new EditText(this),16);proxy.setSingleLine(true);proxy.setHint("Proxy host:port");DemoIdentity.bind(proxy, "vilox-proxy");proxy.setImeOptions(android.view.inputmethod.EditorInfo.IME_ACTION_DONE);proxy.setOnEditorActionListener((field,action,event)->{((android.view.inputmethod.InputMethodManager)getSystemService(INPUT_METHOD_SERVICE)).hideSoftInputFromWindow(proxy.getWindowToken(),0);proxy.clearFocus();return true;});
        TextView network=add(content,new TextView(this),8);network.setText("Network: idle");DemoIdentity.bind(network, "vilox-network-result");
        Button request=add(content,new Button(this),8);request.setText("Send request");request.setAllCaps(false);DemoIdentity.bind(request, "vilox-network-send");
        request.setOnClickListener(view->{String address=proxy.getText().toString();network.setText("Network: pending");new Thread(()->{java.net.HttpURLConnection connection=null;String result;try{String[] parts=address.split(":",-1);if(parts.length!=2)throw new Exception("Proxy host:port required");java.net.Proxy route=new java.net.Proxy(java.net.Proxy.Type.HTTP,new java.net.InetSocketAddress(parts[0],Integer.parseInt(parts[1])));connection=(java.net.HttpURLConnection)new java.net.URL("http://vilox.invalid/contract").openConnection(route);connection.setConnectTimeout(10000);connection.setReadTimeout(10000);try(java.io.InputStream responseStream=connection.getInputStream()){java.io.ByteArrayOutputStream bytes=new java.io.ByteArrayOutputStream();byte[] buffer=new byte[4096];int count;while((count=responseStream.read(buffer))!=-1){if(bytes.size()+count>65536)throw new Exception("Response too large");bytes.write(buffer,0,count);}String body=bytes.toString("UTF-8");result="Network: "+new org.json.JSONObject(body).getString("message");}}catch(Exception error){result="Network error: "+error.getMessage();}finally{if(connection!=null)connection.disconnect();}String text=result;runOnUiThread(()->network.setText(text));}).start();});
        android.widget.CheckBox toggle=add(content,new android.widget.CheckBox(this),12);toggle.setText("Enabled");DemoIdentity.bind(toggle, "vilox-toggle");
        setContentView(scroll);
    }

    private void showLists(ScrollView main) {
        ScrollView outer = new ScrollView(this);DemoIdentity.bind(outer, "vilox-nested-page");
        LinearLayout content = new LinearLayout(this);content.setOrientation(LinearLayout.VERTICAL);content.setPadding(dp(20),dp(20),dp(20),dp(20));outer.addView(content);
        Button back=add(content,new Button(this),0);back.setText("Back");DemoIdentity.bind(back, "vilox-close-lists");back.setOnClickListener(view->setContentView(main));
        TextView title=add(content,new TextView(this),12);title.setText("Independent lists");title.setTextSize(24);
        LinearLayout columns=add(content,new LinearLayout(this),20);columns.setOrientation(LinearLayout.HORIZONTAL);
        for(String side:new String[]{"left","right"}){
            android.widget.ListView pane=new android.widget.ListView(this);DemoIdentity.bind(pane, "vilox-pane-"+side);pane.setDividerHeight(dp(4));
            pane.setOnTouchListener((view,event)->{if(event.getActionMasked()==android.view.MotionEvent.ACTION_DOWN)view.getParent().requestDisallowInterceptTouchEvent(true);return false;});
            LinearLayout.LayoutParams size=new LinearLayout.LayoutParams(0,dp(280),1);size.setMargins(dp(4),0,dp(4),0);columns.addView(pane,size);
            pane.setAdapter(new android.widget.BaseAdapter(){
                public int getCount(){return 80;}
                public Object getItem(int index){return index;}
                public long getItemId(int index){return index;}
                public boolean hasStableIds(){return true;}
                public android.view.View getView(int index,android.view.View recycled,ViewGroup parent){
                    TextView row=recycled instanceof TextView?(TextView)recycled:new TextView(MainActivity.this);
                    row.setText("Repeated row "+index);row.setTextSize(14);row.setPadding(dp(8),dp(18),dp(8),dp(18));DemoIdentity.bind(row, "vilox-"+side+"-row-"+index);row.setBackground(background(Color.WHITE,8,Color.LTGRAY));return row;
                }
            });
        }
        android.widget.HorizontalScrollView horizontal=add(content,new android.widget.HorizontalScrollView(this),20);DemoIdentity.bind(horizontal, "vilox-horizontal");
        LinearLayout pages=new LinearLayout(this);pages.setOrientation(LinearLayout.HORIZONTAL);horizontal.addView(pages);
        for(int i=0;i<4;i++){TextView page=new TextView(this);page.setText("Horizontal page "+i);DemoIdentity.bind(page, "vilox-page-"+i);page.setGravity(android.view.Gravity.CENTER);pages.addView(page,new LinearLayout.LayoutParams(dp(240),dp(80)));}
        TextView pinchResult=add(content,new TextView(this),14);pinchResult.setText("Pinch count: 0");DemoIdentity.bind(pinchResult, "vilox-pinch-result");
        TextView pad=add(content,new TextView(this),8);pad.setText("Gesture pad");pad.setGravity(android.view.Gravity.CENTER);pad.setMinHeight(dp(180));DemoIdentity.bind(pad, "vilox-gesture-pad");pad.setBackground(background(Color.rgb(219,234,254),12,Color.TRANSPARENT));
        int[] pinches={0};android.view.ScaleGestureDetector detector=new android.view.ScaleGestureDetector(this,new android.view.ScaleGestureDetector.SimpleOnScaleGestureListener(){@Override public boolean onScale(android.view.ScaleGestureDetector d){return true;}@Override public void onScaleEnd(android.view.ScaleGestureDetector d){pinchResult.setText("Pinch count: "+(++pinches[0]));}});
        pad.setOnTouchListener((view,event)->{
            // A single-finger swipe still belongs to the surrounding ScrollView.
            // Keep the stream until a second pointer can start a real pinch.
            view.getParent().requestDisallowInterceptTouchEvent(event.getPointerCount()>1 || detector.isInProgress());
            detector.onTouchEvent(event);
            return true;
        });
        TextView dropResult=add(content,new TextView(this),14);dropResult.setText("Drop count: 0");DemoIdentity.bind(dropResult, "vilox-drag-result");
        LinearLayout dragRow=add(content,new LinearLayout(this),8);TextView source=new TextView(this),target=new TextView(this);source.setText("Drag source");target.setText("Drop target");DemoIdentity.bind(source, "vilox-drag-source");DemoIdentity.bind(target, "vilox-drag-target");source.setGravity(android.view.Gravity.CENTER);target.setGravity(android.view.Gravity.CENTER);dragRow.addView(source,new LinearLayout.LayoutParams(0,dp(70),1));dragRow.addView(target,new LinearLayout.LayoutParams(0,dp(70),1));
        int[] drops={0};source.setOnTouchListener((view,event)->{view.getParent().requestDisallowInterceptTouchEvent(true);if(event.getActionMasked()==android.view.MotionEvent.ACTION_UP){android.graphics.Rect destination=new android.graphics.Rect();target.getGlobalVisibleRect(destination);if(destination.contains((int)event.getRawX(),(int)event.getRawY()))dropResult.setText("Drop count: "+(++drops[0]));}return true;});
        TextView footer=add(content,new TextView(this),24);footer.setText("Each list scrolls independently.");footer.setPadding(0,0,0,dp(400));
        setContentView(outer);
    }
}
