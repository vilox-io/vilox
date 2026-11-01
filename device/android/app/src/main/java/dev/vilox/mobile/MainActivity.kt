package dev.vilox.mobile

import android.Manifest
import android.content.ActivityNotFoundException
import android.content.Intent
import android.content.pm.PackageManager
import android.net.Uri
import android.os.Build
import android.os.Bundle
import android.os.PowerManager
import android.provider.Settings
import android.widget.Toast
import androidx.activity.ComponentActivity
import androidx.activity.compose.setContent
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp

/** Local execution facts and system preparation; the computer owns test verdicts. */
class MainActivity : ComponentActivity() {
    private var notifications by mutableStateOf(false)
    private var powerExempt by mutableStateOf(false)
    private var stopping by mutableStateOf(false)
    private var message by mutableStateOf("测试程序未启动")
    private val requestNotifications = registerForActivityResult(ActivityResultContracts.RequestPermission()) { refreshSettings() }

    override fun onResume() { super.onResume(); refreshSettings() }

    private fun refreshSettings() {
        notifications = RuntimeService.notificationsEnabled(this)
        powerExempt = getSystemService(PowerManager::class.java).isIgnoringBatteryOptimizations(packageName)
        message = RuntimeState.message
        RuntimeService.refreshNotification(this)
    }

    private fun openSetting(intent: Intent) {
        try { startActivity(intent) }
        catch (_: ActivityNotFoundException) { Toast.makeText(this, "系统未提供此入口，请在系统设置中查找 Vilox Agent", Toast.LENGTH_LONG).show() }
    }

    private fun notificationSettings() = if (Build.VERSION.SDK_INT >= 26) {
        Intent(Settings.ACTION_APP_NOTIFICATION_SETTINGS).putExtra(Settings.EXTRA_APP_PACKAGE, packageName)
    } else appSettings()

    private fun appSettings() = Intent(Settings.ACTION_APPLICATION_DETAILS_SETTINGS, Uri.parse("package:$packageName"))

    private fun enableNotifications() {
        if (Build.VERSION.SDK_INT >= 33 && checkSelfPermission(Manifest.permission.POST_NOTIFICATIONS) != PackageManager.PERMISSION_GRANTED) {
            requestNotifications.launch(Manifest.permission.POST_NOTIFICATIONS)
        } else openSetting(notificationSettings())
    }

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        setContent {
            var diagnostics by remember { mutableStateOf(false) }
            MaterialTheme {
                Surface(modifier = Modifier.fillMaxSize()) {
                    Column(Modifier.fillMaxSize().systemBarsPadding().verticalScroll(rememberScrollState()).padding(20.dp),
                        verticalArrangement = Arrangement.spacedBy(16.dp)) {
                        Text("Vilox Agent", style = MaterialTheme.typography.headlineLarge)
                        Text("在电脑选择设备并开始测试，测试期间保持手机解锁。", style = MaterialTheme.typography.bodyMedium)
                        Card(Modifier.fillMaxWidth()) {
                            Column(Modifier.padding(16.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                                Text(message, style = MaterialTheme.typography.bodyMedium)
                                Text("测试执行过程和结果在电脑查看。", style = MaterialTheme.typography.bodySmall)
                            }
                        }
                        Card(Modifier.fillMaxWidth()) {
                            Column(Modifier.padding(16.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                                Text("运行通知", style = MaterialTheme.typography.titleMedium)
                                Text(if (notifications) "已允许通知，运行时可在通知栏查看状态。" else "通知未开启，通知栏不会显示运行状态。")
                                if (!notifications) Button(onClick = ::enableNotifications, modifier = Modifier.fillMaxWidth()) { Text("开启运行通知") }
                                TextButton(onClick = { openSetting(notificationSettings()) }) { Text("通知设置") }
                            }
                        }
                        Card(Modifier.fillMaxWidth()) {
                            Column(Modifier.padding(16.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                                Text("后台运行", style = MaterialTheme.typography.titleMedium)
                                Text("系统电池优化：" + if (powerExempt) "已豁免" else "未豁免")
                                Text("部分手机还需在本应用的电池设置中选择“允许后台运行”或“允许后台高耗电”。系统电池优化豁免不能代表厂商后台限制已解除。",
                                    style = MaterialTheme.typography.bodySmall)
                                Button(onClick = { openSetting(appSettings()) }, modifier = Modifier.fillMaxWidth()) { Text("本应用设置") }
                                TextButton(onClick = { openSetting(Intent(Settings.ACTION_IGNORE_BATTERY_OPTIMIZATION_SETTINGS)) }) { Text("系统电池优化设置") }
                            }
                        }
                        Button(onClick = {
                            stopping = true
                            Thread {
                                val confirmed = RuntimeState.stopLocal()
                                runOnUiThread {
                                    stopping = false
                                    message = RuntimeState.message
                                    RuntimeService.refreshNotification(this@MainActivity)
                                    if (!confirmed) Toast.makeText(this@MainActivity, "停止未确认，请在电脑核对设备", Toast.LENGTH_LONG).show()
                                }
                            }.start()
                        }, enabled = !stopping && RuntimeState.runtime != null,
                            modifier = Modifier.fillMaxWidth().heightIn(min = 48.dp),
                            colors = ButtonDefaults.buttonColors(containerColor = MaterialTheme.colorScheme.error)) {
                            Text(if (stopping) "正在停止" else "停止设备执行")
                        }
                        Text("正在执行的操作仍需在电脑核对实际结果。", style = MaterialTheme.typography.bodySmall)
                        TextButton(onClick = { diagnostics = !diagnostics }) { Text("本机诊断") }
                        if (diagnostics) {
                            val diagnostic = RuntimeDiagnostics.read(this@MainActivity)
                            Text("程序阶段：" + diagnostic.optString("phase", "未启动"), style = MaterialTheme.typography.bodySmall)
                            diagnostic.optString("errorClass").takeIf { it.isNotBlank() }?.let { Text("诊断：$it", style = MaterialTheme.typography.bodySmall) }
                        }
                    }
                }
            }
        }
    }
}
