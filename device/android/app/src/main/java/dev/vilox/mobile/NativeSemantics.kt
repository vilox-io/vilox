package dev.vilox.mobile

/** Roles normalize declared native types. Unlisted nonempty types are generic. */
internal object NativeSemantics {
    // Android exposes contentDescription as an explicit accessible name. A
    // non-editable visible text value is the platform's next name source;
    // editable values, password values and showing-hint text are not names.
    fun label(description: String?, text: String?, editable: Boolean, password: Boolean, showingHint: Boolean): String? {
        if (!description.isNullOrEmpty()) return description
        if (editable || password || showingHint) return description
        return text ?: description
    }

    fun role(className: String, editable: Boolean): String? = if (editable) "textbox" else when (className) {
        "android.widget.Button", "android.widget.ImageButton", "android.widget.ToggleButton" -> "button"
        "android.widget.CheckBox" -> "checkbox"
        "android.widget.RadioButton" -> "radio"
        "android.widget.Switch" -> "switch"
        "android.widget.SeekBar" -> "slider"
        "android.widget.ProgressBar" -> "progressbar"
        "android.widget.ImageView" -> "img"
        "android.widget.ListView", "android.widget.GridView" -> "list"
        else -> if (className.isEmpty()) null else "generic"
    }
}
