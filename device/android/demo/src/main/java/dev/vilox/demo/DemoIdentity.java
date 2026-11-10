package dev.vilox.demo;

import android.view.View;
import android.view.accessibility.AccessibilityNodeInfo;

/** Publishes the Demo's explicit cross-platform author identifiers. */
final class DemoIdentity {
    static void bind(View view, String identifier) {
        String entry = identifier.replace('-', '_');
        int id = view.getResources().getIdentifier(entry, "id", view.getContext().getPackageName());
        if (id == 0) throw new IllegalArgumentException("Demo identity resource missing: " + identifier);
        view.setId(id);
        // These programmatic views previously had NO_ID and were not saved.
        // Publishing an identity must not introduce view-state restoration.
        view.setSaveEnabled(false);
        view.setContentDescription(identifier);
        view.setAccessibilityDelegate(new View.AccessibilityDelegate() {
            @Override public void onInitializeAccessibilityNodeInfo(View host, AccessibilityNodeInfo info) {
                super.onInitializeAccessibilityNodeInfo(host, info);
                // The App explicitly publishes its author identifier, separately
                // from Android's package-qualified resource name and the label.
                info.setViewIdResourceName(identifier);
            }
        });
    }

    private DemoIdentity() {}
}
