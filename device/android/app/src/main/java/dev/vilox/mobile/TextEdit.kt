package dev.vilox.mobile

/** Text editing is independent of IME encoding, selection and caret position. */
internal object TextEdit {
    // Accessibility may expose the visual hint as text on an empty EditText.
    // A hint is not the editor value and must not participate in append/readback.
    fun exposedValue(text: String?, editable: Boolean, showingHint: Boolean): String =
        if (editable && showingHint) "" else text.orEmpty()

    fun value(replace: Boolean, original: String, text: String, protectedInput: Boolean): String =
        if (replace) text else {
            // Password accessibility text can be bullets, empty or plaintext depending on
            // the App. It cannot establish the original value for an atomic append.
            require(!protectedInput) { "protected field append unsupported; use replace" }
            original + text
        }
}
