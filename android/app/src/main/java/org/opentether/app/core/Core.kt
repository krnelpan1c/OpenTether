package org.opentether.app.core

import android.content.Context
import android.os.Build
import android.provider.Settings
import android.util.Log
import org.json.JSONObject
import org.opentether.app.service.AndroidPlatform
import org.opentether.core.mobile.Mobile
import org.opentether.core.mobile.Service

/** Parsed desktop-generated Wi-Fi Direct pairing QR invite. */
data class ScannedInvite(
    val ssid: String,
    val passphrase: String,
    val token: String,
    val port: Int,
    val clientName: String,
)

/**
 * Process-wide handle on the Go relay core. The identity and pairing token
 * live in the app's files directory, so they survive restarts.
 */
object Core {
    val platform = AndroidPlatform()

    lateinit var relay: Service
        private set

    lateinit var deviceName: String
        private set

    val version: String get() = Mobile.version()

    fun init(context: Context) {
        deviceName = Settings.Global.getString(context.contentResolver, Settings.Global.DEVICE_NAME)
            ?.takeIf { it.isNotBlank() }
            ?: "${Build.MANUFACTURER.replaceFirstChar { it.uppercase() }} ${Build.MODEL}"
        relay = Mobile.newService(context.filesDir.absolutePath, deviceName, platform)
        TetherController.update {
            it.copy(fingerprint = relay.shortFingerprint(), pairingCode = relay.token())
        }
        Log.i(TAG, "core ${Mobile.version()} ready, fingerprint ${relay.shortFingerprint()}")
    }

    /** Issues a new pairing token, disconnecting every computer. */
    fun rotatePairing(): String {
        val token = relay.rotateToken()
        TetherController.update { it.copy(pairingCode = token) }
        return token
    }

    /** Adopts the pairing token from a scanned desktop QR invite. */
    fun applyScannedToken(token: String) {
        relay.setToken(token)
        TetherController.update { it.copy(pairingCode = token) }
    }

    /** Parses and validates a desktop-generated opentether://invite QR URI. */
    fun parseInvite(uri: String): Result<ScannedInvite> = runCatching {
        val raw = Mobile.parseInviteJSON(uri)
        val o = JSONObject(raw)
        ScannedInvite(
            ssid = o.getString("ssid"),
            passphrase = o.getString("passphrase"),
            token = o.getString("token"),
            port = o.optInt("port", WIFI_PORT),
            clientName = o.optString("clientName", ""),
        )
    }

    const val TAG = "OpenTether"
    const val WIFI_PORT = 47100
    const val PROXY_PORT = 8080
}
