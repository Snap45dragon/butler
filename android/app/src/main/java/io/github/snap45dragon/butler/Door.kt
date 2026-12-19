package io.github.snap45dragon.butler

import android.app.Application
import android.graphics.BitmapFactory
import android.os.SystemClock
import android.util.Log
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.graphics.asImageBitmap
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Job
import kotlinx.coroutines.MainScope
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch
import org.webrtc.VideoTrack

private const val TAG = "Butler"

enum class Unlock { IDLE, WORKING, DONE, FAILED }

/** A visitor's photo, taken by butler when they rang. */
data class Photo(val door: String, val callId: String, val image: ImageBitmap) {
    fun of(call: CallState?) = isVisit(call, door, callId)
}

/** Whether [call] is the visit at [door] with [callId]. */
fun isVisit(call: CallState?, door: String, callId: String) = call != null && call.door == door && call.callId == callId

data class Screen(
    val pairing: Pairing? = null,
    val online: Boolean = false, // the event stream is up
    val calls: Map<String, CallState> = emptyMap(), // by door id
    val doors: List<DoorInfo> = emptyList(), // from the last connect
    val handle: String? = null,
    val video: VideoTrack? = null,
    val photo: Photo? = null, // the latest visitor's, from the door's camera
    val note: String = "",
    val busy: Boolean = false,
    val unlocks: Map<String, Unlock> = emptyMap(), // by door id; IDLE when missing
    val muted: Boolean = false,
    val loud: Boolean = true, // loudspeaker rather than earpiece
    val talkingSince: Long? = null, // elapsedRealtime when this phone started talking
    val history: List<HistoryEvent>? = null,
    val historyError: String? = null,
    val networkBlocked: Boolean = false,
    val ringProblem: String? = null,
    val ringBlocked: String? = null,
    val ringsOff: Set<String> = emptySet(), // doors and buttons this phone doesn't ring for (Rings)
) {
    /** The call that matters now: this phone's, a ringing one, or the latest visitor's. */
    val call: CallState? get() = active(calls.values, handle)
    val view: View get() = view(call, handle)
    val doorList: List<DoorInfo>
        get() = doors.ifEmpty { calls.values.map { DoorInfo(it.door, it.doorName ?: "Front door", false) } }

    fun unlock(door: String) = unlocks[door] ?: Unlock.IDLE
}

/**
 * The app's one link to butler, shared by the home and call screens: the event stream
 * and a WebRTC connection kept open while any screen is visible, so Answer is instant.
 */
class Door(private val app: Application) {
    private val scope = MainScope()
    private val _screen = MutableStateFlow(Screen(pairing = Pairing.load(app), ringsOff = Rings.off(app)))
    val screen: StateFlow<Screen> = _screen

    private var api: Api? = null
    private var call: DoorCall? = null
    private var clientId: String? = null
    private var running: Job? = null
    private var videoJob: Job? = null
    private var visible = 0
    private var answerOnStart: String? = null // the door Answer was tapped for, before connecting
    var micAllowed = false

    /** A screen came to the front; the link runs while at least one is visible. */
    fun attach() {
        visible++
        start()
    }

    fun detach() {
        visible = maxOf(0, visible - 1)
        if (visible == 0) stop()
    }

    /** Reconnects, e.g. after a permission changed. */
    fun restart() {
        stop()
        if (visible > 0) start()
    }

    private fun start() {
        val pairing = _screen.value.pairing ?: return
        if (running?.isActive == true) return
        val api = Api(pairing).also { this.api = it }
        running = scope.launch {
            launch { follow(api) }
            launch { _screen.update { it.copy(ringProblem = Fcm.register(pairing)) } }
            launch { refreshHistory() }
            keepConnected(api)
        }
        answerOnStart?.let {
            answerOnStart = null
            answer(it)
        }
    }

    private fun stop() {
        running?.cancel()
        running = null
        dropCall()
        _screen.update { it.copy(online = false) }
    }

    /** Pairs with the scanned or pasted link; returns what went wrong, or null. */
    fun pair(link: String, name: String): String? {
        val (host, token) = Pairing.read(link).getOrElse { return it.message }
        val pairing = Pairing(host, token, name.trim().ifEmpty { "Phone" })
        try {
            pairing.save(app)
        } catch (e: Exception) {
            Log.e(TAG, "saving the pairing failed", e)
            return "Couldn't store the pairing: $e"
        }
        _screen.value.pairing?.let { old -> scope.launch { Fcm.unregister(old) } }
        stop()
        _screen.update { Screen(pairing = pairing, networkBlocked = it.networkBlocked, ringBlocked = it.ringBlocked, ringsOff = it.ringsOff) }
        if (visible > 0) start()
        return null
    }

    /** Renames this phone; butler hears the new name on the next connect and registration. */
    fun rename(name: String) {
        val pairing = _screen.value.pairing?.copy(name = name.trim().take(40).ifEmpty { return }) ?: return
        pairing.save(app)
        _screen.update { it.copy(pairing = pairing) }
        restart()
    }

    fun unpair() {
        _screen.value.pairing?.let { scope.launch { Fcm.unregister(it) } }
        stop()
        Pairing.clear(app)
        _screen.update { Screen(networkBlocked = it.networkBlocked, ringBlocked = it.ringBlocked, ringsOff = it.ringsOff) }
    }

    fun setNetworkBlocked(blocked: Boolean) = _screen.update { it.copy(networkBlocked = blocked) }

    fun setRingBlocked(why: String?) = _screen.update { it.copy(ringBlocked = why) }

    /** Turns ringing on this phone on or off for one door. */
    /** Turns ringing for [door] on or off; with [button], only that button. */
    fun setRings(door: String, on: Boolean, button: Int? = null) {
        Rings.set(app, door, on, button)
        _screen.update { it.copy(ringsOff = Rings.off(app)) }
    }

    /** Answer tapped on the ringing notification: answers once connected. */
    fun answerWhenReady(door: String?) {
        val target = door ?: FIRST_DOOR
        if (api != null && running?.isActive == true) answer(target) else answerOnStart = target
    }

    /** Answers [door], or whichever door is ringing. */
    fun answer(door: String? = null) = act {
        val target = door ?: _screen.value.calls.values.firstOrNull { it.status == "ringing" }?.door ?: FIRST_DOOR
        Ringing.stop(app, null)
        withClient { api, id -> api.answer(id, target) }
    }

    /** Hangs up this phone's call, or ends [door]'s ringing call for every phone. */
    fun hangup(door: String? = null) = act { api ->
        val s = _screen.value
        val at = door ?: s.call?.takeIf { s.view.talking }?.door ?: FIRST_DOOR
        Ringing.stop(app, null)
        clientId?.let { api.hangup(it, at) }
    }

    /** Opens [door], with or without a visitor; the lock connects on demand. Ends the call there:
     *  this phone's, or a ringing one for every phone, as the visitor can come in. */
    fun unlock(door: String) {
        val api = api ?: return
        if (_screen.value.unlock(door) == Unlock.WORKING) return
        fun set(u: Unlock) = _screen.update { it.copy(unlocks = it.unlocks + (door to u)) }
        scope.launch {
            set(Unlock.WORKING)
            note("")
            val result = try {
                withClient { a, id -> a.unlock(id, door) }
                Unlock.DONE
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                note(e.message ?: "The lock didn't respond")
                Unlock.FAILED
            }
            set(result)
            // The visitor can come in: no need to keep talking, or to keep ringing.
            if (result == Unlock.DONE && _screen.value.let { (it.view.talking || it.view.ringing) && it.call?.door == door }) {
                hangup(door)
            }
            refreshHistory(api)
            delay(4_000)
            if (_screen.value.unlock(door) == result) set(Unlock.IDLE)
        }
    }

    fun mute(muted: Boolean) {
        _screen.update { it.copy(muted = muted) }
        call?.mute(muted)
    }

    fun loud(on: Boolean) = _screen.update { it.copy(loud = on) }

    fun refreshHistory() {
        api?.let { scope.launch { refreshHistory(it) } }
    }

    private suspend fun refreshHistory(api: Api) {
        try {
            val events = api.history()
            _screen.update { it.copy(history = events, historyError = null) }
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            Log.w(TAG, "loading the history failed", e)
            _screen.update { it.copy(historyError = "Couldn't load the history: ${e.message}") }
        }
    }

    /** Runs [block] once the call connection is up: butler answers 409 until media can flow. */
    private suspend fun withClient(block: suspend (Api, String) -> Unit) {
        val api = api ?: return
        repeat(30) { tries ->
            clientId?.let { id ->
                try {
                    return block(api, id)
                } catch (e: ApiError) {
                    if (e.status != 409 || "not connected" !in (e.message ?: "") || tries == 29) throw e
                }
            }
            delay(500)
        }
        throw ApiError(0, "Couldn't connect to butler")
    }

    private fun act(block: suspend (Api) -> Unit) {
        val api = api ?: return
        scope.launch {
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
                api.events().collect { s -> changed(s) }
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                Log.w(TAG, "event stream failed", e)
                _screen.update { it.copy(online = false) }
                if (e is ApiError && e.status == 401) return note("butler no longer accepts this phone: pair again")
            }
            delay(3_000)
        }
    }

    private fun changed(s: CallState) {
        val before = _screen.value.calls[s.door]
        if (s.picture != null && s.picture != before?.picture) fetchPhoto(s.door, s.picture)
        if (s.status != "ringing" && before?.status == "ringing") Ringing.stop(app, before.callId)
        _screen.update { it.copy(calls = it.calls + (s.door to s), online = true) }
        val talking = _screen.value.view.talking
        _screen.update {
            it.copy(
                talkingSince = if (talking) it.talkingSince ?: SystemClock.elapsedRealtime() else null,
                muted = if (talking) it.muted else false,
            )
        }
        call?.talk(talking)
        if (talking) call?.mute(_screen.value.muted)
        if (s.status == "idle" && before != null && before.status != "idle") refreshHistory()
    }

    /** Connects, and replaces a dropped connection every few seconds until it works. */
    private suspend fun keepConnected(api: Api) {
        while (true) {
            if (call == null) {
                val fresh = DoorCall(app, micAllowed) { scope.launch { dropCall() } }
                try {
                    val c = fresh.connect(api)
                    call = fresh
                    clientId = c.clientId
                    _screen.update { it.copy(handle = c.handle, doors = c.doorList, video = null) }
                    videoJob = scope.launch { fresh.video.collect { v -> _screen.update { it.copy(video = v) } } }
                } catch (e: CancellationException) {
                    fresh.close()
                    throw e
                } catch (e: Exception) {
                    fresh.close()
                    Log.w(TAG, "connecting the call failed", e)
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

    private fun fetchPhoto(door: String, callId: String) = scope.launch {
        val api = api ?: return@launch
        try {
            val jpeg = api.picture(door, callId)
            val image = BitmapFactory.decodeByteArray(jpeg, 0, jpeg.size)?.asImageBitmap() ?: return@launch
            _screen.update { it.copy(photo = Photo(door, callId, image)) }
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            Log.w(TAG, "fetching the visitor's photo failed", e) // the ringing screen keeps the bell
        }
    }

    private fun note(text: String) = _screen.update { it.copy(note = text) }
}
