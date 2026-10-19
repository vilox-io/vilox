package dev.vilox.fixture

import android.app.Activity
import android.os.Bundle
import android.view.View
import android.view.MotionEvent
import android.view.KeyEvent
import android.text.TextWatcher
import android.text.Editable
import android.text.InputType
import android.widget.Button
import android.widget.EditText
import android.widget.LinearLayout
import android.widget.TextView
import java.net.HttpURLConnection
import java.net.URL
import org.json.JSONObject

class MainActivity : Activity() {
    override fun onCreate(state: Bundle?) {
        super.onCreate(state)
        val box = LinearLayout(this).apply {
            orientation = LinearLayout.VERTICAL
            setPadding(32, 64, 32, 32)
        }
        fun label(value: String, identifier: Int = 0): TextView {
            val view = TextView(this).apply { text = value; textSize = 20f; id = identifier }
            box.addView(view)
            return view
        }
        label("VILOX · 干净校准 App")
        val username = EditText(this).apply { hint = "账号"; id = R.id.username }
        val password = EditText(this).apply {
            hint = "密码"; id = R.id.password
            inputType = InputType.TYPE_CLASS_TEXT or InputType.TYPE_TEXT_VARIATION_PASSWORD
        }
        box.addView(username); box.addView(password)
        val greeting = label("请登录", R.id.greeting)
        val badge = label("普通会员", R.id.badge)
        val login = Button(this).apply { text = "登录"; id = R.id.login }
        box.addView(login)
        login.setOnClickListener {
            val backend = intent.getStringExtra("backend")
            if (backend == null) { greeting.text = "你好，林同学" }
            else {
                Thread {
                    try {
                        val connection = URL(backend + "/login").openConnection() as HttpURLConnection
                        connection.requestMethod = "POST"; connection.doOutput = true
                        connection.setRequestProperty("Content-Type", "application/json")
                        connection.connectTimeout = 5000; connection.readTimeout = 5000
                        connection.outputStream.use {
                            it.write(JSONObject().put("username", username.text.toString()).put("password", password.text.toString()).toString().toByteArray())
                        }
                        val result = connection.inputStream.bufferedReader().use { JSONObject(it.readText()) }
                        connection.disconnect()
                        runOnUiThread { greeting.text = "你好，" + result.getString("displayName"); badge.text = result.getString("label") }
                    } catch (_: Exception) { runOnUiThread { greeting.text = "测试后端不可用" } }
                }.start()
            }
        }
        var n = 0
        val counter = label("0", R.id.counter)
        val increment = Button(this).apply { text = "校准点击"; id = R.id.increment }
        increment.setOnClickListener { n++; counter.text = n.toString() }
        box.addView(increment)
        val submits = label("0", R.id.submitCount)
        var submitCount = 0
        username.setSingleLine(true)
        username.setOnKeyListener { _, code, event ->
            if(code==KeyEvent.KEYCODE_ENTER && event.action==KeyEvent.ACTION_UP) { submitCount++;submits.text=submitCount.toString() }
            false
        }
        val typed = label("", R.id.probeText)
        username.addTextChangedListener(object : TextWatcher {
            override fun beforeTextChanged(s: CharSequence?, start: Int, count: Int, after: Int) {}
            override fun onTextChanged(s: CharSequence?, start: Int, before: Int, count: Int) { typed.text = s ?: "" }
            override fun afterTextChanged(s: Editable?) {}
        })
        val gestures = label("0", R.id.gestureCount)
        val contact = label("0", R.id.activeContact)
        var count = 0
        val pad = object : View(this) {
            private var originX = 0f
            private var originY = 0f
            private var moved = false
            override fun onTouchEvent(event: MotionEvent): Boolean {
                when(event.actionMasked) {
                    MotionEvent.ACTION_DOWN -> { originX=event.x;originY=event.y;moved=false;contact.text="1" }
                    MotionEvent.ACTION_MOVE -> { if(kotlin.math.abs(event.x-originX)+kotlin.math.abs(event.y-originY)>24) moved=true }
                    MotionEvent.ACTION_UP -> { contact.text="0";if(moved){count++;gestures.text=count.toString()} }
                    MotionEvent.ACTION_CANCEL -> { contact.text="0" }
                }
                return true
            }
        }.apply { id=R.id.gesturePad;contentDescription="原生手势校准区域";isClickable=true;setBackgroundColor(0xffdae7ff.toInt()) }
        box.addView(pad, LinearLayout.LayoutParams(LinearLayout.LayoutParams.MATCH_PARENT,(96*resources.displayMetrics.density).toInt()))
        setContentView(box)
    }
}
