package com.kitchensync.app.sync

import java.net.URI
import java.net.URLDecoder

data class ParsedPairingUri(
    val serverUrl: String,
    val token: String,
)

object PairingUri {
    fun parse(raw: String): ParsedPairingUri {
        val trimmed = raw.trim()
        val uri = try {
            URI(trimmed)
        } catch (e: Exception) {
            throw IllegalArgumentException("Invalid pairing URI: ${e.message}")
        }
        require(uri.scheme == "kitchensync" && uri.host == "pair") {
            "Pairing URI must start with kitchensync://pair"
        }
        val params = mutableMapOf<String, String>()
        val query = uri.rawQuery.orEmpty()
        for (part in query.split("&")) {
            val idx = part.indexOf('=')
            if (idx > 0) {
                val k = URLDecoder.decode(part.substring(0, idx), "UTF-8")
                val v = URLDecoder.decode(part.substring(idx + 1), "UTF-8")
                params[k] = v
            }
        }
        val url = params["url"]?.trim()?.trimEnd('/').orEmpty()
        val token = params["token"]?.trim().orEmpty()
        require(url.startsWith("http://") || url.startsWith("https://")) {
            "Pairing URI missing valid http(s) url"
        }
        require(token.isNotEmpty()) {
            "Pairing URI missing token"
        }
        return ParsedPairingUri(serverUrl = url, token = token)
    }
}
