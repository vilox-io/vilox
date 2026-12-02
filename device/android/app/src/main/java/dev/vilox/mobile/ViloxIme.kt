package dev.vilox.mobile

import android.inputmethodservice.InputMethodService
import android.view.View
import android.view.ViewGroup

class ViloxIme : InputMethodService() {
    override fun onCreateInputView(): View =
        View(this).apply {
            layoutParams = ViewGroup.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, 0)
        }

    override fun onEvaluateInputViewShown(): Boolean = false
}
