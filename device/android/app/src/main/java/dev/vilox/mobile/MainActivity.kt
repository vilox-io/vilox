package dev.vilox.mobile

import android.os.Bundle
import androidx.activity.ComponentActivity
import androidx.activity.compose.setContent
import androidx.compose.foundation.layout.*
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp

/** Local preparation and emergency fence. Device control belongs to Studio. */
class MainActivity : ComponentActivity() {
    private var message by mutableStateOf("测试程序未启动")
    private var stopping by mutableStateOf(false)

    override fun onResume() {
        super.onResume()
        message = RuntimeState.message
    }

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        setContent {
            var diagnostics by remember { mutableStateOf(false) }
            MaterialTheme {
                Surface(modifier = Modifier.fillMaxSize()) {
                    Column(Modifier.padding(24.dp), verticalArrangement = Arrangement.spacedBy(20.dp)) {
                        Text("Vilox Mobile", style = MaterialTheme.typography.headlineLarge)
                        Text(message, style = MaterialTheme.typography.titleLarge)
                        Text("连接 USB，或在电脑配置 Wi-Fi 调试后，在 Vilox Studio 中选择本机并准备测试。保持手机解锁。")
                        Text("设备权限和测试程序由 Studio 检查；此页面无需单独连接或授权。")
                        Button(onClick = {
                            stopping = true
                            Thread {
                                RuntimeState.stopLocal()
                                runOnUiThread { message = RuntimeState.message; stopping = false }
                            }.start()
                        }, enabled = !stopping && RuntimeState.journal != null,
                            modifier = Modifier.fillMaxWidth().heightIn(min = 48.dp),
                            colors = ButtonDefaults.buttonColors(containerColor = MaterialTheme.colorScheme.error)) {
                            Text(if (stopping) "正在登记停止" else "停止本机运行")
                        }
                        Text("本机停止会持久化围栏，拦截后续输入；正在执行的操作仍需在电脑核对实际结果。",
                            style = MaterialTheme.typography.bodySmall)
                        TextButton(onClick = { diagnostics = !diagnostics; message = RuntimeState.message }) { Text("本机诊断") }
                        if (diagnostics) {
                            val diagnostic = RuntimeDiagnostics.read(this@MainActivity)
                            Text("程序阶段：" + diagnostic.optString("phase", "未启动"), style = MaterialTheme.typography.bodySmall)
                            Text("原生程序：" + NativeIdentity.sourceHash.take(12), style = MaterialTheme.typography.bodySmall)
                        }
                    }
                }
            }
        }
    }
}
