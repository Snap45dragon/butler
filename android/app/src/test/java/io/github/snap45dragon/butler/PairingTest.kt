package io.github.snap45dragon.butler

import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test

class PairingTest {
    private val token = "t".repeat(32)

    @Test
    fun `reads the link butler pair prints`() {
        assertEquals("butler.example.com" to token, Pairing.parse("butler://pair?host=butler.example.com&token=$token"))
        assertEquals("b.example:8443" to token, Pairing.parse("butler://pair?host=b.example%3A8443&token=$token\n"))
    }

    @Test
    fun `rejects anything else`() {
        listOf(
            "https://butler.example.com/?token=$token",
            "butler://other?host=b.example&token=$token",
            "butler://pair?host=b.example&token=short",
            "butler://pair?host=evil.example%2Fx&token=$token",
            "butler://pair?host=a%40evil.example&token=$token",
            "butler://pair?token=$token",
            "not a link",
        ).forEach { assertNull(it, Pairing.parse(it)) }
    }
}

class PairingProblemTest {
    private val token = "s3cret".repeat(4)

    @Test
    fun `says what is wrong without showing the token`() {
        listOf(
            "https://butler.example.com" to "isn't a butler pairing code",
            "butler://pair?host=b.example&token=short" to "too short (5 characters)",
            "butler://pair?token=$token" to "isn't a server name",
            "has spaces in it" to "isn't a valid link",
        ).forEach { (link, why) ->
            val message = Pairing.read(link).exceptionOrNull()?.message.orEmpty()
            org.junit.Assert.assertTrue("$link -> $message", why in message)
            org.junit.Assert.assertFalse(token in message)
        }
    }

    @Test
    fun `crash reports hide the token`() {
        assertEquals("GET /x <token> y", CrashLog.redact("GET /x $token y", token))
        assertEquals("plain", CrashLog.redact("plain", null))
    }
}
