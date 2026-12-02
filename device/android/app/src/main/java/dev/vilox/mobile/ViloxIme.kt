package dev.vilox.mobile

import android.inputmethodservice.InputMethodService
import android.view.View
import android.widget.FrameLayout

class ViloxIme : InputMethodService() {
    override fun onCreateInputView(): View =
        FrameLayout(this).apply {
            minimumHeight = (resources.displayMetrics.density * 260).toInt()
            setBackgroundColor(0xFFD1D5DB.toInt())
        }

    override fun onEvaluateInputViewShown(): Boolean = true

    override fun onEvaluateFullscreenMode(): Boolean = false
}
