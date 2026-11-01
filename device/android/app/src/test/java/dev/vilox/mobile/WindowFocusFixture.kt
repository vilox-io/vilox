package dev.vilox.mobile

import android.os.Build
import android.os.ParcelFileDescriptor

internal fun focusDump(app: String = "dev.vilox.demo", sdk: Int = Build.VERSION.SDK_INT, user: Int = 0, display: Int = 0): String =
    (if (sdk >= 29) "Display: mDisplayId=$display\n" else "") +
        """
          mCurrentFocus=Window{a u$user $app/$app.MainActivity}
          mFocusedApp=ActivityRecord{b u$user $app/.MainActivity t4}
          Window #0 Window{a u$user $app/$app.MainActivity}:
            mDisplayId=$display rootTaskId=4
            mOwnerUid=${user * 100000 + 10149} showForAllUsers=false package=$app appop=NONE
            mBaseLayer=21000 mSubLayer=0 mToken=ActivityRecord{b u$user $app/.MainActivity t4}
            mActivityRecord=ActivityRecord{b u$user $app/.MainActivity t4}
        """.trimIndent() + "\n"

internal fun focusDescriptor(output: String): ParcelFileDescriptor {
    val pipe = ParcelFileDescriptor.createPipe()
    ParcelFileDescriptor.AutoCloseOutputStream(pipe[1]).use { it.write(output.toByteArray(Charsets.UTF_8)) }
    return pipe[0]
}
