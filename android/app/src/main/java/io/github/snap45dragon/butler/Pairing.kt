package io.github.snap45dragon.butler

import android.content.Context
import android.security.keystore.KeyGenParameterSpec
import android.security.keystore.KeyProperties
import android.util.Base64
import java.net.URI
import java.net.URLDecoder
import java.security.KeyStore
import javax.crypto.Cipher
import javax.crypto.KeyGenerator
import javax.crypto.SecretKey
import javax.crypto.spec.GCMParameterSpec

/** Which butler this phone talks to, from the QR code printed by `python -m butler.pair`. */
data class Pairing(val host: String, val token: String, val name: String) {
    companion object {
        private const val FILE = "pairing" // app-private and excluded from backups (see the manifest)
        private const val KEY = "butler-token"

        /** Reads `butler://pair?host=<name[:port]>&token=<token>`; null if it isn't one. */
        fun parse(link: String): Pair<String, String>? = read(link).getOrNull()

        /** Like [parse], but a failure says what is wrong (never the token itself). */
        fun read(link: String): Result<Pair<String, String>> {
            fun bad(why: String) = Result.failure<Pair<String, String>>(IllegalArgumentException(why))
            val text = link.trim()
            val uri = runCatching { URI(text) }.getOrNull() ?: return bad("That isn't a valid link (${text.length} characters).")
            if (uri.scheme != "butler" || uri.host != "pair") {
                return bad("That isn't a butler pairing code: it starts with \"${text.take(14)}\".")
            }
            val query = uri.rawQuery.orEmpty().split('&').associate {
                val (k, v) = (it.split('=', limit = 2) + "").take(2)
                k to URLDecoder.decode(v, "UTF-8") // the Charset overload needs Android 13
            }
            val host = query["host"].orEmpty()
            if (host.isBlank() || host.any { c -> c in "/@?#" || c.isWhitespace() }) {
                return bad("The code's host \"$host\" isn't a server name.")
            }
            val token = query["token"].orEmpty()
            if (token.length < 16) return bad("The code's token is missing or too short (${token.length} characters).")
            return Result.success(host to token)
        }

        fun load(context: Context): Pairing? {
            val p = context.getSharedPreferences(FILE, Context.MODE_PRIVATE)
            val sealed = p.getString("token", null) ?: return null
            val token = runCatching { open(sealed) }.getOrNull() ?: return null // key lost: pair again
            return Pairing(p.getString("host", null) ?: return null, token, p.getString("name", null) ?: return null)
        }

        fun clear(context: Context) = context.getSharedPreferences(FILE, Context.MODE_PRIVATE).edit().clear().apply()

        // The token opens the door, so it is stored encrypted with a key that never
        // leaves the Android Keystore.
        private fun key(): SecretKey {
            val store = KeyStore.getInstance("AndroidKeyStore").apply { load(null) }
            (store.getKey(KEY, null) as? SecretKey)?.let { return it }
            val spec = KeyGenParameterSpec.Builder(KEY, KeyProperties.PURPOSE_ENCRYPT or KeyProperties.PURPOSE_DECRYPT)
                .setBlockModes(KeyProperties.BLOCK_MODE_GCM)
                .setEncryptionPaddings(KeyProperties.ENCRYPTION_PADDING_NONE)
                .build()
            return KeyGenerator.getInstance(KeyProperties.KEY_ALGORITHM_AES, "AndroidKeyStore")
                .apply { init(spec) }.generateKey()
        }

        private fun seal(text: String): String {
            val cipher = Cipher.getInstance("AES/GCM/NoPadding").apply { init(Cipher.ENCRYPT_MODE, key()) }
            return Base64.encodeToString(cipher.iv + cipher.doFinal(text.toByteArray()), Base64.NO_WRAP)
        }

        private fun open(sealed: String): String {
            val bytes = Base64.decode(sealed, Base64.NO_WRAP)
            val cipher = Cipher.getInstance("AES/GCM/NoPadding")
            cipher.init(Cipher.DECRYPT_MODE, key(), GCMParameterSpec(128, bytes, 0, 12))
            return String(cipher.doFinal(bytes, 12, bytes.size - 12))
        }
    }

    fun save(context: Context) =
        context.getSharedPreferences(FILE, Context.MODE_PRIVATE).edit()
            .putString("host", host).putString("token", seal(token)).putString("name", name).apply()
}
