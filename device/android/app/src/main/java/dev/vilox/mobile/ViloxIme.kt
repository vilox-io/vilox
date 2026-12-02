package dev.vilox.mobile

import android.inputmethodservice.InputMethodService
import android.view.View
import android.view.ViewGroup

class ViloxIme : InputMethodService() {
    override fun onCreateInputView(): View =
        View(this).apply {
            layoutParams = ViewGroup.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, (resources.displayMetrics.density * 260).toInt())
            setBackgroundColor(0xFFD1D5DB.toInt())
        }

    override fun onEvaluateInputViewShown(): Boolean = true

    override fun onEvaluateFullscreenMode(): Boolean = false
}
