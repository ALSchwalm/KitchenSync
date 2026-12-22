package com.kitchensync.app.data

import android.content.Context
import android.content.SharedPreferences
import androidx.security.crypto.EncryptedSharedPreferences
import androidx.security.crypto.MasterKey

data class PairedCredentials(
    val serverUrl: String,
    val deviceId: String,
    val deviceName: String,
    val deviceToken: String,
)

class SecurePrefs(context: Context) {
    private val prefs: SharedPreferences = run {
        val masterKey = MasterKey.Builder(context)
            .setKeyScheme(MasterKey.KeyScheme.AES256_GCM)
            .build()
        EncryptedSharedPreferences.create(
            context,
            "kitchensync_secure_prefs",
            masterKey,
            EncryptedSharedPreferences.PrefKeyEncryptionScheme.AES256_SIV,
            EncryptedSharedPreferences.PrefValueEncryptionScheme.AES256_GCM,
        )
    }

    fun getCredentials(): PairedCredentials? {
        val url = prefs.getString(KEY_SERVER_URL, null) ?: return null
        val id = prefs.getString(KEY_DEVICE_ID, null) ?: return null
        val name = prefs.getString(KEY_DEVICE_NAME, null) ?: "Android"
        val token = prefs.getString(KEY_DEVICE_TOKEN, null) ?: return null
        return PairedCredentials(url, id, name, token)
    }

    fun saveCredentials(creds: PairedCredentials) {
        prefs.edit()
            .putString(KEY_SERVER_URL, creds.serverUrl.trimEnd('/'))
            .putString(KEY_DEVICE_ID, creds.deviceId)
            .putString(KEY_DEVICE_NAME, creds.deviceName)
            .putString(KEY_DEVICE_TOKEN, creds.deviceToken)
            .apply()
    }

    fun clear() {
        prefs.edit().clear().apply()
    }

    companion object {
        private const val KEY_SERVER_URL = "server_url"
        private const val KEY_DEVICE_ID = "device_id"
        private const val KEY_DEVICE_NAME = "device_name"
        private const val KEY_DEVICE_TOKEN = "device_token"
    }
}
