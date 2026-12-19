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
import okhttp3.HttpUrl.Companion.toHttpUrl
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.RequestBody.Companion.toRequestBody
import okhttp3.Response
import okhttp3.sse.EventSource
import okhttp3.sse.EventSourceListener
import okhttp3.sse.EventSources
import java.util.concurrent.TimeUnit

// The shapes in docs/app-protocol.md.

const val FIRST_DOOR = "1"

/** A door station butler answers, with its lock if it has one. */
@Serializable
data class DoorInfo(
    val id: String,
    val name: String,
    val unlock: Boolean,
    val buttons: Int = 0,
    val buttonNames: List<String> = emptyList(), // e.g. "First floor"; empty from older butlers
) {
    /** Its call buttons; butlers before button counts had KV8413 doors with four. */
    val buttonCount: Int get() = maxOf(buttons, buttonNames.size).takeIf { it > 0 } ?: 4

    fun buttonName(button: Int): String = buttonLabel(button, buttonNames.getOrNull(button - 1))
}

@Serializable
data class LockState(val status: String, val lock: String? = null, val door: String? = null)

@Serializable
data class LastCall(
    val button: Int,
    val outcome: String,
    val ended: String,
    val reason: String? = null,
    val answeredBy: String? = null,
    val answeredName: String? = null,
    val buttonName: String? = null,
)

@Serializable
data class CallState(
    val status: String,
    val door: String = FIRST_DOOR, // which door station; butlers before multi-door have one
    val doorName: String? = null,
    val since: String,
    val callId: String? = null,
    val button: Int? = null,
    val buttonName: String? = null, // e.g. "First floor": whom the visitor wants
    val answeredBy: String? = null,
    val answeredName: String? = null,
    val last: LastCall? = null,
    val lock: LockState? = null,
    val picture: String? = null, // the call id once butler has the visitor's photo (GET /api/picture)
)

/** One line of butler's history (`GET /api/history`): a call's outcome or an unlock. */
@Serializable
data class HistoryEvent(
    val type: String,
    val time: String,
    val door: String? = null, // the door's name, on butlers with several
    val button: Int? = null,
    val buttonName: String? = null,
    val outcome: String? = null,
    val by: String? = null,
    val ok: Boolean? = null,
)

@Serializable
private data class HistoryPage(val events: List<HistoryEvent>)

@Serializable
data class Sdp(val type: String, val sdp: String)

@Serializable
data class Connected(
    val clientId: String,
    val handle: String,
    val unlock: Boolean = false, // door "1"'s, from servers before doors[]
    val answer: Sdp,
    val doors: List<DoorInfo> = emptyList(), // empty from butlers before multi-door
) {
    val doorList: List<DoorInfo> get() = doors.ifEmpty { listOf(DoorInfo(FIRST_DOOR, "Front door", unlock)) }
}

/** Seconds of silence after which the event stream counts as broken: two missed check-ins. */
const val STREAM_SILENCE_S = 20L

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

    suspend fun history(): List<HistoryEvent> = withContext(Dispatchers.IO) {
        http.newCall(Request.Builder().url("$base/api/history").build()).execute().use { res ->
            val text = res.body.string()
            if (!res.isSuccessful) throw ApiError(res.code, text.trim().ifEmpty { "HTTP ${res.code}" })
            json.decodeFromString<HistoryPage>(text).events
        }
    }

    /** The visitor's photo, a JPEG, for [door]'s call [callId]. */
    suspend fun picture(door: String, callId: String): ByteArray = withContext(Dispatchers.IO) {
        val url = "$base/api/picture".toHttpUrl().newBuilder()
            .addQueryParameter("door", door).addQueryParameter("call", callId).build()
        http.newCall(Request.Builder().url(url).build()).execute().use { res ->
            if (!res.isSuccessful) throw ApiError(res.code, "no photo of the visitor: HTTP ${res.code}")
            res.body.bytes()
        }
    }

    suspend fun answer(clientId: String, door: String) = post("/api/answer", idBody(clientId, door))
    suspend fun hangup(clientId: String, door: String) = post("/api/hangup", idBody(clientId, door))
    suspend fun unlock(clientId: String, door: String) = post("/api/unlock", idBody(clientId, door))

    private fun idBody(clientId: String, door: String) =
        JsonObject(mapOf("clientId" to JsonPrimitive(clientId), "door" to JsonPrimitive(door)))

    private suspend fun post(path: String, body: JsonObject, method: String = "POST"): String = withContext(Dispatchers.IO) {
        val request = Request.Builder().url(base + path)
            .method(method, body.toString().toRequestBody("application/json".toMediaType())).build()
        http.newCall(request).execute().use { res ->
            val text = res.body.string()
            if (!res.isSuccessful) throw ApiError(res.code, text.trim().ifEmpty { "HTTP ${res.code}" })
            text
        }
    }

    /** Every door's call state as it changes; ends with an error when the stream drops. */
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
        // butler checks in every 10 s, so 20 s of silence means the connection broke (e.g. on a
        // Wi-Fi handover): give up and reconnect rather than wait.
        val streaming = http.newBuilder().readTimeout(STREAM_SILENCE_S, TimeUnit.SECONDS).build()
        val source = EventSources.createFactory(streaming)
            .newEventSource(Request.Builder().url("$base/api/events?doors=all").build(), listener)
        awaitClose { source.cancel() }
    }
}
