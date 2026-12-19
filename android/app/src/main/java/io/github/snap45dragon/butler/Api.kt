package io.github.snap45dragon.butler

import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.channels.awaitClose
import kotlinx.coroutines.flow.Flow
import kotlinx.coroutines.flow.callbackFlow
import kotlinx.coroutines.withContext
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import okhttp3.MediaType.Companion.toMediaType
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.RequestBody.Companion.toRequestBody
import okhttp3.Response
import okhttp3.sse.EventSource
import okhttp3.sse.EventSourceListener
import okhttp3.sse.EventSources
import java.util.concurrent.TimeUnit

// The shapes in docs/app-protocol.md.

@Serializable
data class LockState(val status: String, val lock: String? = null, val door: String? = null)

@Serializable
data class LastCall(
    val button: Int,
    val outcome: String,
    val ended: String,
    val reason: String? = null,
    val answeredBy: String? = null,
)

@Serializable
data class CallState(
    val status: String,
    val since: String,
    val callId: String? = null,
    val button: Int? = null,
    val answeredBy: String? = null,
    val answeredName: String? = null,
    val last: LastCall? = null,
    val lock: LockState? = null,
)

@Serializable
data class Sdp(val type: String, val sdp: String)

@Serializable
data class Connected(val clientId: String, val handle: String, val unlock: Boolean, val answer: Sdp)

class ApiError(val status: Int, message: String) : Exception(message)

/** butler's API over HTTPS, signed in with the pairing token. */
class Api(private val pairing: Pairing) {
    private val base = "https://${pairing.host}"
    private val json = Json { ignoreUnknownKeys = true }
    private val http = OkHttpClient.Builder()
        .connectTimeout(10, TimeUnit.SECONDS)
        .readTimeout(45, TimeUnit.SECONDS) // the door may take a while to answer
        .addInterceptor { chain ->
            chain.proceed(chain.request().newBuilder().header("Authorization", "Bearer ${pairing.token}").build())
        }
        .build()

    suspend fun connect(offer: String): Connected =
        json.decodeFromString(post("/api/connect", buildJsonObject {
            put("offer", buildJsonObject { put("type", "offer"); put("sdp", offer) })
            put("name", pairing.name)
        }))

    suspend fun registerPhone(token: String, name: String) =
        post("/api/phones", buildJsonObject { put("type", "fcm"); put("token", token); put("name", name) })

    suspend fun removePhone(token: String) = post("/api/phones", buildJsonObject { put("token", token) }, "DELETE")

    suspend fun answer(clientId: String) = post("/api/answer", idBody(clientId))
    suspend fun hangup(clientId: String) = post("/api/hangup", idBody(clientId))
    suspend fun unlock(clientId: String) = post("/api/unlock", idBody(clientId))

    private fun idBody(clientId: String) = JsonObject(mapOf("clientId" to JsonPrimitive(clientId)))

    private suspend fun post(path: String, body: JsonObject, method: String = "POST"): String = withContext(Dispatchers.IO) {
        val request = Request.Builder().url(base + path)
            .method(method, body.toString().toRequestBody("application/json".toMediaType())).build()
        http.newCall(request).execute().use { res ->
            val text = res.body.string()
            if (!res.isSuccessful) throw ApiError(res.code, text.trim().ifEmpty { "HTTP ${res.code}" })
            text
        }
    }

    /** The call state as it changes; ends with an error when the stream drops. */
    fun events(): Flow<CallState> = callbackFlow {
        val listener = object : EventSourceListener() {
            override fun onEvent(eventSource: EventSource, id: String?, type: String?, data: String) {
                trySend(json.decodeFromString<CallState>(data))
            }

            override fun onFailure(eventSource: EventSource, t: Throwable?, response: Response?) {
                close(t ?: ApiError(response?.code ?: 0, "lost contact with butler"))
            }

            override fun onClosed(eventSource: EventSource) {
                close(ApiError(0, "butler closed the event stream"))
            }
        }
        val streaming = http.newBuilder().readTimeout(60, TimeUnit.SECONDS).build() // keep-alives every 25 s
        val source = EventSources.createFactory(streaming)
            .newEventSource(Request.Builder().url("$base/api/events").build(), listener)
        awaitClose { source.cancel() }
    }
}
