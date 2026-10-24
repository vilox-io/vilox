package dev.vilox.mobile

import java.net.ServerSocket

/** Local preparation and emergency fence; test progress belongs to the computer. */
internal object RuntimeState {
    @Volatile var journal: Journal? = null
    @Volatile var server: ServerSocket? = null
    @Volatile var message = "测试程序未启动"

    fun stopLocal(): Boolean = try {
        val active = journal
        if (active == null) {
            message = "设备程序未启动；停止须由电脑处理"
            false
        } else {
            active.fence()
            message = "后续操作已拦截；正在执行的操作仍需在电脑核对"
            true
        }
    } catch (_: Exception) {
        message = "停止未确认；请在电脑核对设备"
        false
    }
}
