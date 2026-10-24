package dev.vilox.demo;

import android.graphics.Insets;
import android.view.View;
import android.view.ViewGroup;
import android.view.WindowInsets;
import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.Robolectric;
import org.robolectric.RobolectricTestRunner;
import org.robolectric.annotation.Config;
import static org.junit.Assert.*;

@RunWith(RobolectricTestRunner.class)
@Config(sdk = 35)
public class WindowInsetsTest {
    @Test public void allPagesStayInsideSystemBarsAndKeyboardWithoutAccumulatingPadding() {
        var controller = Robolectric.buildActivity(MainActivity.class).setup();
        try {
            MainActivity activity = controller.get();
            ViewGroup root = activity.findViewById(android.R.id.content);
            WindowInsets bars = new WindowInsets.Builder()
                    .setInsets(WindowInsets.Type.systemBars(), Insets.of(0, 96, 0, 72))
                    .setInsets(WindowInsets.Type.displayCutout(), Insets.of(0, 120, 0, 0)).build();
            assertTrue(root.dispatchApplyWindowInsets(bars).isConsumed());
            assertEquals(120, root.getPaddingTop());
            assertEquals(72, root.getPaddingBottom());

            find(root, "vilox-open-lists").performClick();
            assertNotNull(find(root, "vilox-drag-source"));
            root.dispatchApplyWindowInsets(bars);
            assertEquals(120, root.getPaddingTop());
            assertEquals(72, root.getPaddingBottom());

            WindowInsets keyboard = new WindowInsets.Builder(bars)
                    .setInsets(WindowInsets.Type.ime(), Insets.of(0, 0, 0, 800)).build();
            root.dispatchApplyWindowInsets(keyboard);
            assertEquals(800, root.getPaddingBottom());
            root.dispatchApplyWindowInsets(bars);
            assertEquals(72, root.getPaddingBottom());
        } finally { controller.pause().stop().destroy(); }
    }

    private static View find(View view, String description) {
        if (view.getContentDescription() != null && description.contentEquals(view.getContentDescription())) return view;
        if (view instanceof ViewGroup) {
            ViewGroup group = (ViewGroup) view;
            for (int index = 0; index < group.getChildCount(); index++) {
                View found = find(group.getChildAt(index), description);
                if (found != null) return found;
            }
        }
        return null;
    }
}
