package dev.vilox.demo;

import android.content.Context;
import android.graphics.Color;
import android.os.Handler;
import android.os.Looper;
import android.os.SystemClock;
import android.view.Choreographer;
import android.view.Gravity;
import android.view.View;
import android.view.ViewGroup;
import android.widget.Button;
import android.widget.FrameLayout;
import android.widget.LinearLayout;
import android.widget.TextView;

/** Ordinary native adversarial views; the executor has no knowledge of the scenarios. */
final class ExecutionProbeView extends LinearLayout implements AutoCloseable {
    private final String scenario;
    private final Handler handler = new Handler(Looper.getMainLooper());
    private final Choreographer choreographer = Choreographer.getInstance();
    private final TextView tick;
    private final TextView hitsLabel;
    private final TextView blockerHitsLabel;
    private final TextView earlyHitsLabel;
    private final TextView phaseLabel;
    private final Button target;
    private final Button blocker;
    private final View pulse;
    private Choreographer.FrameCallback animation;
    private String phase = "idle";
    private int hits;
    private int blockerHits;
    private int earlyHits;
    private boolean closed;

    ExecutionProbeView(Context context, String scenario) {
        super(context);
        this.scenario = scenario;
        setOrientation(VERTICAL);
        setGravity(Gravity.CENTER_HORIZONTAL);
        setPadding(dp(16), dp(24), dp(16), dp(24));

        TextView title = label("Execution probes", null, 0);
        title.setTextSize(26);
        label(scenario, "probe-scenario", 12);
        Button arm = button("Arm", "probe-arm");
        add(arm, new LayoutParams(dp(180), dp(48)), 12);

        FrameLayout pulseRegion = new FrameLayout(context);
        add(pulseRegion, new LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, dp(24)), 12);
        pulseRegion.setImportantForAccessibility(IMPORTANT_FOR_ACCESSIBILITY_NO_HIDE_DESCENDANTS);
        pulse = new View(context);
        pulse.setBackgroundColor(Color.rgb(255, 165, 0));
        pulseRegion.addView(pulse, new FrameLayout.LayoutParams(dp(48), dp(24), Gravity.CENTER));
        tick = label("Tick: 0", "probe-tick", 8);

        FrameLayout targetRegion = new FrameLayout(context);
        add(targetRegion, new LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, dp(88)), 12);
        target = button("Target", "probe-target");
        target.setEnabled(!scenario.equals("delayed_enabled"));
        targetRegion.addView(target, new FrameLayout.LayoutParams(dp(160), dp(56), Gravity.CENTER));
        blocker = button("Blocking overlay", "probe-blocker");
        blocker.setBackgroundColor(Color.RED);
        blocker.setTextColor(Color.WHITE);
        blocker.setVisibility(GONE);
        targetRegion.addView(blocker, new FrameLayout.LayoutParams(dp(210), dp(72), Gravity.CENTER));

        hitsLabel = label("Hits: 0", "probe-hits", 12);
        blockerHitsLabel = label("Blocker hits: 0", "probe-blocker-hits", 8);
        earlyHitsLabel = label("Early hits: 0", "probe-early-hits", 8);
        phaseLabel = label(phase, "probe-phase", 8);
        target.setOnClickListener(view -> {
            hitsLabel.setText("Hits: " + (++hits));
            if (!scenario.equals("unrelated_animation") && !phase.equals("ready")) {
                earlyHitsLabel.setText("Early hits: " + (++earlyHits));
            }
        });
        blocker.setOnClickListener(view -> blockerHitsLabel.setText("Blocker hits: " + (++blockerHits)));
        arm.setOnClickListener(view -> {
            arm.setEnabled(false);
            phase("running");
            runScenario();
        });
    }

    private int dp(int value) {
        return Math.round(value * getResources().getDisplayMetrics().density);
    }

    private void add(View view, LayoutParams size, int top) {
        size.topMargin = dp(top);
        addView(view, size);
    }

    private TextView label(String text, String id, int top) {
        TextView label = new TextView(getContext());
        label.setText(text);
        label.setTextSize(16);
        if (id != null) DemoIdentity.bind(label, id);
        add(label, new LayoutParams(ViewGroup.LayoutParams.WRAP_CONTENT, ViewGroup.LayoutParams.WRAP_CONTENT), top);
        return label;
    }

    private Button button(String text, String id) {
        Button button = new Button(getContext());
        button.setText(text);
        button.setAllCaps(false);
        DemoIdentity.bind(button, id);
        return button;
    }

    private void phase(String value) {
        phase = value;
        phaseLabel.setText(value);
    }

    private void layoutOffset(View view, int offset) {
        // Change real layout geometry rather than a drawing-only transform.
        FrameLayout.LayoutParams size = (FrameLayout.LayoutParams) view.getLayoutParams();
        size.leftMargin = dp(offset);
        view.setLayoutParams(size);
    }

    private void runScenario() {
        switch (scenario) {
            case "unrelated_animation":
            case "moving_target":
                animateLayout();
                return;
            case "delayed_enabled":
                handler.postDelayed(() -> {
                    target.setEnabled(true);
                    phase("ready");
                }, 2000);
                return;
            case "overlay":
                blocker.setVisibility(VISIBLE);
                handler.postDelayed(() -> {
                    blocker.setVisibility(GONE);
                    phase("ready");
                }, 2000);
                return;
            default:
                phase("unknown_scenario");
                return;
        }
    }

    private void animateLayout() {
        // Own the scenario clock so system animation scale cannot shorten its
        // two-second admission challenge or stop the unrelated moving layout.
        long started = SystemClock.uptimeMillis();
        animation = new Choreographer.FrameCallback() {
            @Override public void doFrame(long frameTimeNanos) {
                long elapsed = SystemClock.uptimeMillis() - started;
                if (scenario.equals("unrelated_animation")) {
                    long cycle = elapsed % 80;
                    float fraction = (cycle <= 40 ? cycle : 80 - cycle) / 40f;
                    layoutOffset(pulse, Math.round(-40 + 80 * fraction));
                    tick.setText("Tick: " + (1 + elapsed / 40));
                } else {
                    int step = Math.round(80 * Math.min(elapsed, 2000) / 2000f);
                    layoutOffset(target, step);
                    tick.setText("Tick: " + step);
                    if (elapsed >= 2000) {
                        animation = null;
                        phase("ready");
                        return;
                    }
                }
                choreographer.postFrameCallback(this);
            }
        };
        choreographer.postFrameCallback(animation);
    }

    @Override public void close() {
        if (closed) return;
        closed = true;
        handler.removeCallbacksAndMessages(null);
        if (animation != null) {
            choreographer.removeFrameCallback(animation);
            animation = null;
        }
    }
}
