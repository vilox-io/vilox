package dev.vilox.mobile

import android.content.ActivityNotFoundException
import android.content.Intent
import android.net.Uri
import android.os.Bundle
import android.os.PowerManager
import android.provider.Settings
import android.widget.Toast
import androidx.activity.ComponentActivity
import androidx.activity.SystemBarStyle
import androidx.activity.compose.setContent
import androidx.activity.enableEdgeToEdge
import androidx.compose.foundation.BorderStroke
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.systemBarsPadding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.shadow
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.Path
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp

// 冰川白:浅色冰川底、立体磨砂光晕、蓝色流线、白色半透明卡。
// 全部静态绘制,无动画、无轮询,Canvas 只随尺寸变化重绘。
class MainActivity : ComponentActivity() {
    private var powerExempt by mutableStateOf(false)

    override fun onResume() {
        super.onResume()
        powerExempt = getSystemService(PowerManager::class.java).isIgnoringBatteryOptimizations(packageName)
    }

    private fun openSettings(intent: Intent) {
        try {
            startActivity(intent)
        } catch (_: ActivityNotFoundException) {
            Toast.makeText(this, "请在系统设置中搜索 Vilox Agent，查看电池用量", Toast.LENGTH_LONG).show()
        }
    }

    override fun onCreate(savedInstanceState: Bundle?) {
        enableEdgeToEdge(
            statusBarStyle = SystemBarStyle.light(android.graphics.Color.TRANSPARENT, android.graphics.Color.TRANSPARENT),
            navigationBarStyle = SystemBarStyle.light(android.graphics.Color.TRANSPARENT, android.graphics.Color.TRANSPARENT),
        )
        super.onCreate(savedInstanceState)
        val version = packageManager.getPackageInfo(packageName, 0).versionName
        setContent {
            Box(Modifier.fillMaxSize()) {
                GlacierBackdrop()
                Column(
                    modifier = Modifier.fillMaxSize().systemBarsPadding().padding(horizontal = 24.dp),
                    horizontalAlignment = Alignment.CenterHorizontally,
                ) {
                    Column(
                        modifier = Modifier.weight(1f).verticalScroll(rememberScrollState()).padding(vertical = 24.dp),
                        horizontalAlignment = Alignment.CenterHorizontally,
                        verticalArrangement = Arrangement.Center,
                    ) {
                        GlassCard()
                    }
                    Text(
                        if (powerExempt) "系统电池优化已豁免" else "后台运行受限时，请检查电池设置",
                        color = Color(0xE6466080), fontSize = 13.sp, textAlign = TextAlign.Center,
                    )
                    Spacer(Modifier.height(12.dp))
                    Row(horizontalArrangement = Arrangement.spacedBy(12.dp)) {
                        GlacierButton("电池优化设置") {
                            openSettings(Intent(Settings.ACTION_IGNORE_BATTERY_OPTIMIZATION_SETTINGS))
                        }
                        GlacierButton("本应用设置") {
                            openSettings(Intent(Settings.ACTION_APPLICATION_DETAILS_SETTINGS, Uri.parse("package:$packageName")))
                        }
                    }
                    Spacer(Modifier.height(14.dp))
                    Text(
                        "Android · v$version",
                        color = Color(0xE6607A98), fontSize = 13.sp,
                        modifier = Modifier.padding(bottom = 32.dp),
                    )
                }
            }
        }
    }
}

// 背景铺满全屏(状态栏、导航栏后方同样延伸):纵向冰川渐变、三块磨砂
// 光晕、三条流线。流线坐标沿用设计稿 300×640 画布,随屏幕等比缩放;
// 每条先铺极淡的连续波带,再叠边缘渐隐的蓝色主线,静态呈现流动高光。
@Composable
private fun GlacierBackdrop() {
    Canvas(Modifier.fillMaxSize()) {
        val w = size.width
        val h = size.height

        drawRect(
            Brush.verticalGradient(
                listOf(Color(0xFFF7FBFF), Color(0xFFE9F2FC), Color(0xFFEEF5FD)),
                startY = 0f, endY = h,
            ),
        )

        drawRect(
            Brush.radialGradient(
                listOf(Color(0xF2FFFFFF), Color(0x8CC6E0F8), Color(0x00E9F2FC)),
                center = Offset(w * 0.92f, h * 0.03f), radius = w * 0.72f,
            ),
        )
        drawRect(
            Brush.radialGradient(
                listOf(Color(0xE6FFFFFF), Color(0x80B2D4F6), Color(0x00EEF5FD)),
                center = Offset(w * 0.06f, h * 0.97f), radius = w * 0.70f,
            ),
        )
        drawRect(
            Brush.radialGradient(
                listOf(Color(0x99D6ECFC), Color(0x00E9F2FC)),
                center = Offset(w * -0.02f, h * 0.36f), radius = w * 0.48f,
            ),
        )

        val sx = w / 300f
        val sy = h / 640f
        fun cubic(points: FloatArray): Path {
            val path = Path()
            path.moveTo(points[0] * sx, points[1] * sy)
            var i = 2
            while (i + 5 < points.size) {
                path.cubicTo(
                    points[i] * sx, points[i + 1] * sy,
                    points[i + 2] * sx, points[i + 3] * sy,
                    points[i + 4] * sx, points[i + 5] * sy,
                )
                i += 6
            }
            return path
        }

        val wave1 = cubic(floatArrayOf(-30f, 470f, 60f, 430f, 110f, 505f, 190f, 465f, 250f, 435f, 280f, 450f, 330f, 420f))
        val wave2 = cubic(floatArrayOf(-30f, 520f, 70f, 485f, 130f, 550f, 210f, 510f, 270f, 480f, 290f, 495f, 330f, 470f))
        val wave3 = cubic(floatArrayOf(-30f, 150f, 80f, 120f, 140f, 180f, 220f, 140f, 270f, 116f, 300f, 130f, 330f, 110f))

        drawPath(wave1, Color(0x284096F0), style = Stroke(width = 3.dp.toPx()))
        drawPath(wave2, Color(0x1C4096F0), style = Stroke(width = 2.dp.toPx()))
        drawPath(wave3, Color(0x174096F0), style = Stroke(width = 1.5f.dp.toPx()))

        val streamBrush = Brush.horizontalGradient(
            listOf(
                Color(0x000A84FF),
                Color(0xD92F9DFF),
                Color(0xE67CC7FF),
                Color(0x007CC7FF),
            ),
            startX = 0f, endX = w,
        )
        drawPath(wave1, streamBrush, alpha = 0.9f, style = Stroke(width = 2.6f.dp.toPx()))
        drawPath(wave2, streamBrush, alpha = 0.55f, style = Stroke(width = 2.dp.toPx()))
        drawPath(wave3, streamBrush, alpha = 0.4f, style = Stroke(width = 1.5f.dp.toPx()))
    }
}

// 白色半透明玻璃卡:蓝调环境投影、纵向白渐变,内容居中。
@Composable
private fun GlassCard() {
    val shape = RoundedCornerShape(28.dp)
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .shadow(
                elevation = 18.dp, shape = shape, clip = false,
                ambientColor = Color(0x2E5484BC), spotColor = Color(0x4D5484BC),
            )
            .clip(shape)
            .background(Brush.verticalGradient(listOf(Color(0xBFFFFFFF), Color(0x61FFFFFF))))
            .padding(horizontal = 12.dp, vertical = 30.dp),
        horizontalAlignment = Alignment.CenterHorizontally,
    ) {
        Box(contentAlignment = Alignment.Center) {
            // 图标后方的冰蓝径向光晕,对应设计稿的多层柔和投影。
            Box(
                Modifier
                    .size(88.dp)
                    .background(Brush.radialGradient(listOf(Color(0x5578B4F6), Color(0x0078B4F6)))),
            )
            Image(
                painterResource(R.drawable.vilox_icon), contentDescription = null,
                modifier = Modifier.size(88.dp).clip(RoundedCornerShape(22.dp)),
            )
        }
        Spacer(Modifier.height(22.dp))
        Text("Vilox Agent", color = Color(0xFF0E2138), fontSize = 28.sp, fontWeight = FontWeight.SemiBold)
        Spacer(Modifier.height(12.dp))
        Text(
            "在 Vilox Studio 选择这台设备\n测试期间请保持设备解锁",
            color = Color(0xEB466080), fontSize = 16.sp, lineHeight = 26.sp, textAlign = TextAlign.Center,
        )
    }
}

@Composable
private fun GlacierButton(label: String, onClick: () -> Unit) {
    Surface(
        onClick = onClick,
        shape = CircleShape,
        color = Color(0x1A0A84FF),
        border = BorderStroke(1.dp, Color(0x380A84FF)),
    ) {
        Text(
            label,
            color = Color(0xFF0A6FDC), fontSize = 13.sp, fontWeight = FontWeight.SemiBold,
            modifier = Modifier.padding(horizontal = 16.dp, vertical = 7.dp),
        )
    }
}
