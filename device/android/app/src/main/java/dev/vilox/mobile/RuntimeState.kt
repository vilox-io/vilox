package dev.vilox.mobile

import java.net.ServerSocket

/** The local UI references the runtime owner; test progress belongs to the computer. */
internal object RuntimeState {
    @Volatile var runtime: NativeRuntime? = null
    @Volatile var server: ServerSocket? = null
    @Volatile var message = "测试程序未启动"

    fun stopLocal(): Boolean = try {
        val active = runtime
        if (active == null) {
            message = "设备程序未启动；停止须由电脑处理"
            false
        } else {
            val state = active.stopLocal().getString("state")
            message = when (state) {
                "stopping" -> "正在停止；等待当前系统操作结束"
                "stopped" -> "设备执行会话已停止"
                else -> "执行器需要重新连接；请在电脑处理"
            }
            true
        }
    } catch (_: Exception) {
        message = "停止未确认；请在电脑核对设备"
        false
    }
}
