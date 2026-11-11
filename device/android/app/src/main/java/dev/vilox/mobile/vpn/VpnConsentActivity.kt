package dev.vilox.mobile.vpn

import android.app.Activity
import android.content.Intent
import android.net.VpnService
import android.os.Bundle

/** Opened only by an explicit user-facing preparation action. Never taps or bypasses consent. */
class VpnConsentActivity : Activity() {
    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        val captureId = requireNotNull(intent.getStringExtra("captureId"))
        val generation = requireNotNull(intent.getStringExtra("generation"))
        if (!VpnCaptureRuntime.controller.attachConsent(this, captureId, generation)) { cancelConsent(); return }
        if (savedInstanceState != null) return
        val consent = VpnService.prepare(this)
        if (consent == null) {
            VpnCaptureRuntime.controller.consentResult(this, captureId, generation, true)
            finish()
        } else {
            @Suppress("DEPRECATION")
            startActivityForResult(consent, REQUEST)
        }
    }

    internal fun cancelConsent() {
        finishActivity(REQUEST)
        finish()
    }

    override fun onDestroy() {
        try { super.onDestroy() } finally { VpnCaptureRuntime.controller.consentDestroyed(this) }
    }

    companion object { private const val REQUEST = 1 }

    @Deprecated("Android result callback required for the platform VPN consent activity")
    override fun onActivityResult(requestCode: Int, resultCode: Int, data: Intent?) {
        super.onActivityResult(requestCode, resultCode, data)
        if (requestCode != REQUEST) return
        VpnCaptureRuntime.controller.consentResult(this, requireNotNull(intent.getStringExtra("captureId")),
            requireNotNull(intent.getStringExtra("generation")), resultCode == RESULT_OK)
        finish()
    }
}
