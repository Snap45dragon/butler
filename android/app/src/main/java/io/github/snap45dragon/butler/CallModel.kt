package io.github.snap45dragon.butler

import android.app.Application
import android.util.Log
import androidx.lifecycle.AndroidViewModel
import androidx.lifecycle.viewModelScope
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch
import org.webrtc.VideoTrack

private const val TAG = "Butler"

data class Screen(
    val pairing: Pairing? = null,
    val call: CallState? = null,
    val handle: String? = null,
    val canUnlock: Boolean = false,
    val video: VideoTrack? = null,
    val note: String = "",
    val busy: Boolean = false,
    val networkBlocked: Boolean = false,
    val ringProblem: String? = null,
    val ringBlocked: String? = null,
)

/**
 * Keeps the event stream and one WebRTC connection to butler open while the app is
 * on screen (like the web page did), so Answer is instant.
 */
class CallModel(app: Application) : AndroidViewModel(app) {
    private val _screen = MutableStateFlow(Screen(pairing = Pairing.load(app)))
    val screen: StateFlow<Screen> = _screen

    private var api: Api? = null
    private var call: DoorCall? = null
    private var clientId: String? = null
    private var running: Job? = null
    private var videoJob: Job? = null
    private var answerOnStart = false
    var micAllowed = false

    /** Starts talking to butler; call when the app comes to the front. */
    fun start() {
        val pairing = _screen.value.pairing ?: return
        if (running?.isActive == true) return
        val api = Api(pairing).also { this.api = it }
        running = viewModelScope.launch {
            launch { follow(api) }
            launch { _screen.update { it.copy(ringProblem = Fcm.register(pairing)) } }
            keepConnected(api)
        }
        if (answerOnStart) {
            answerOnStart = false
            answer()
        }
    }

    /** Answer tapped on the ringing notification: answers once connected. */
    fun answerWhenReady() {
        if (api != null && running?.isActive == true) answer() else answerOnStart = true
    }

    /** Stops while in the background; the call itself is left alone. */
    fun stop() {
        running?.cancel()
        running = null
        dropCall()
    }

    /** Pairs with the scanned or pasted link; returns what went wrong, or null. */
    fun pair(link: String, name: String): String? {
        val (host, token) = Pairing.read(link).getOrElse { return it.message }
        val pairing = Pairing(host, token, name.trim().ifEmpty { "Phone" })
        try {
            pairing.save(getApplication())
        } catch (e: Exception) {
            Log.e(TAG, "saving the pairing failed", e)
            return "Couldn't store the pairing: $e"
        }
        stop()
        _screen.update { Screen(pairing = pairing, networkBlocked = it.networkBlocked, ringBlocked = it.ringBlocked) }
        start()
        return null
    }

    fun setNetworkBlocked(blocked: Boolean) = _screen.update { it.copy(networkBlocked = blocked) }

    fun setRingBlocked(why: String?) = _screen.update { it.copy(ringBlocked = why) }

    fun unpair() {
        _screen.value.pairing?.let { viewModelScope.launch { Fcm.unregister(it) } }
        stop()
        Pairing.clear(getApplication())
        _screen.update { Screen(networkBlocked = it.networkBlocked, ringBlocked = it.ringBlocked) }
    }

    /** Waits up to 15 s for the connection: butler answers 409 until media can flow. */
    fun answer() = act {
        Ringing.stop(getApplication(), null)
        repeat(30) { tries ->
            val id = clientId
            if (id != null) {
                try {
                    it.answer(id)
                    return@act
                } catch (e: ApiError) {
                    if (e.status != 409 || "not connected" !in (e.message ?: "") || tries == 29) throw e
                }
            }
            note("Connecting…")
            delay(500)
        }
    }

    fun hangup() = act { api -> clientId?.let { api.hangup(it) } }

    fun unlock() = act { api ->
        note("Unlocking…")
        clientId?.let { api.unlock(it) }
        note("Unlocked")
    }

    private fun act(block: suspend (Api) -> Unit) {
        val api = api ?: return
        viewModelScope.launch {
            _screen.update { it.copy(busy = true, note = "") }
            try {
                block(api)
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                note(e.message ?: "Something went wrong")
            } finally {
                _screen.update { it.copy(busy = false) }
            }
        }
    }

    private suspend fun follow(api: Api) {
        while (true) {
            try {
                api.events().collect { s ->
                    if (s.status != "ringing" && _screen.value.call?.status == "ringing") Ringing.stop(getApplication(), null)
                    _screen.update { it.copy(call = s, note = if (it.note.startsWith("Lost contact")) "" else it.note) }
                    call?.talk(view(s, _screen.value.handle).talking)
                }
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                Log.w(TAG, "event stream failed", e)
                if (e is ApiError && e.status == 401) return note("butler no longer accepts this phone: pair again")
                note("Lost contact with butler, retrying… ($e)")
            }
            delay(3_000)
        }
    }

    /** Connects, and replaces a dropped connection every few seconds until it works. */
    private suspend fun keepConnected(api: Api) {
        while (true) {
            if (call == null) {
                val fresh = DoorCall(getApplication(), micAllowed) { viewModelScope.launch { dropCall() } }
                try {
                    val c = fresh.connect(api)
                    call = fresh
                    clientId = c.clientId
                    _screen.update { it.copy(handle = c.handle, canUnlock = c.unlock, video = null, note = if (it.note.startsWith("Couldn't set up")) "" else it.note) }
                    videoJob = viewModelScope.launch { fresh.video.collect { v -> _screen.update { it.copy(video = v) } } }
                } catch (e: CancellationException) {
                    fresh.close()
                    throw e
                } catch (e: Exception) {
                    fresh.close()
                    Log.w(TAG, "connecting the call failed", e)
                    note("Couldn't set up the call connection, retrying… ($e)")
                    if (e is ApiError && e.status == 401) return note("butler no longer accepts this phone: pair again")
                }
            }
            delay(3_000)
        }
    }

    private fun dropCall() {
        videoJob?.cancel()
        call?.close()
        call = null
        clientId = null
        _screen.update { it.copy(handle = null, video = null) }
    }

    private fun note(text: String) = _screen.update { it.copy(note = text) }

    override fun onCleared() = stop()
}
