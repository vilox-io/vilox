package dev.vilox.mobile

import android.os.Build
import android.os.ParcelFileDescriptor

internal fun focusDump(app: String = "dev.vilox.demo", sdk: Int = Build.VERSION.SDK_INT): String =
    (if (sdk >= 29) "Display: mDisplayId=0\n" else "") +
        "  mCurrentFocus=Window{a u0 $app/$app.MainActivity}\n  mFocusedApp=ActivityRecord{b u0 $app/.MainActivity t4}\n"

internal fun focusDescriptor(output: String): ParcelFileDescriptor {
    val pipe = ParcelFileDescriptor.createPipe()
    ParcelFileDescriptor.AutoCloseOutputStream(pipe[1]).use { it.write(output.toByteArray(Charsets.UTF_8)) }
    return pipe[0]
}
