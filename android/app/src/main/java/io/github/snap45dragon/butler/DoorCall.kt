package io.github.snap45dragon.butler

import android.content.Context
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.withTimeoutOrNull
import org.webrtc.DataChannel
import org.webrtc.DefaultVideoDecoderFactory
import org.webrtc.DefaultVideoEncoderFactory
import org.webrtc.EglBase
import org.webrtc.IceCandidate
import org.webrtc.MediaConstraints
import org.webrtc.MediaStream
import org.webrtc.MediaStreamTrack
import org.webrtc.PeerConnection
import org.webrtc.PeerConnectionFactory
import org.webrtc.RtpTransceiver
import org.webrtc.SdpObserver
import org.webrtc.SessionDescription
import org.webrtc.VideoTrack
import org.webrtc.audio.JavaAudioDeviceModule

/**
 * One WebRTC connection to butler (docs/app-protocol.md, "The call"): sends the
 * microphone, muted until this phone holds the call, and receives the door's audio
 * and video. Made while idle so answering is instant.
 */
class DoorCall(context: Context, private val withMic: Boolean, private val onDropped: () -> Unit) {
    companion object {
        val egl: EglBase by lazy { EglBase.create() }
        private var factory: PeerConnectionFactory? = null

        private fun factory(context: Context): PeerConnectionFactory = factory ?: run {
            PeerConnectionFactory.initialize(
                PeerConnectionFactory.InitializationOptions.builder(context.applicationContext)
                    .createInitializationOptions(),
            )
            val audio = JavaAudioDeviceModule.builder(context.applicationContext)
                .setUseHardwareAcousticEchoCanceler(true)
                .setUseHardwareNoiseSuppressor(true)
                .createAudioDeviceModule()
            PeerConnectionFactory.builder()
                .setAudioDeviceModule(audio)
                .setVideoDecoderFactory(DefaultVideoDecoderFactory(egl.eglBaseContext))
                .setVideoEncoderFactory(DefaultVideoEncoderFactory(egl.eglBaseContext, true, true))
                .createPeerConnectionFactory()
                .also { factory = it }
        }
    }

    private val gathered = CompletableDeferred<Unit>()
    private val _video = MutableStateFlow<VideoTrack?>(null)
    val video: StateFlow<VideoTrack?> = _video
    private val factory = factory(context)
    private val mic = if (withMic) {
        factory.createAudioTrack("mic", factory.createAudioSource(MediaConstraints())).apply { setEnabled(false) }
    } else {
        null
    }
    private var closed = false

    private val pc: PeerConnection = checkNotNull(
        factory.createPeerConnection(
            PeerConnection.RTCConfiguration(emptyList()).apply { // LAN only: no STUN
                sdpSemantics = PeerConnection.SdpSemantics.UNIFIED_PLAN
            },
            object : PeerConnection.Observer {
                override fun onIceGatheringChange(state: PeerConnection.IceGatheringState) {
                    if (state == PeerConnection.IceGatheringState.COMPLETE) gathered.complete(Unit)
                }

                override fun onConnectionChange(state: PeerConnection.PeerConnectionState) {
                    if (state == PeerConnection.PeerConnectionState.FAILED && !closed) onDropped()
                }

                override fun onTrack(transceiver: RtpTransceiver) {
                    (transceiver.receiver.track() as? VideoTrack)?.let { _video.value = it }
                }

                override fun onSignalingChange(state: PeerConnection.SignalingState) {}
                override fun onIceConnectionChange(state: PeerConnection.IceConnectionState) {}
                override fun onIceConnectionReceivingChange(receiving: Boolean) {}
                override fun onIceCandidate(candidate: IceCandidate) {}
                override fun onIceCandidatesRemoved(candidates: Array<out IceCandidate>) {}
                override fun onAddStream(stream: MediaStream) {}
                override fun onRemoveStream(stream: MediaStream) {}
                override fun onDataChannel(channel: DataChannel) {}
                override fun onRenegotiationNeeded() {}
            },
        ),
    ) { "WebRTC could not create a connection" }

    init {
        val recvOnly = RtpTransceiver.RtpTransceiverInit(RtpTransceiver.RtpTransceiverDirection.RECV_ONLY)
        if (mic != null) pc.addTrack(mic, listOf("butler")) else pc.addTransceiver(MediaStreamTrack.MediaType.MEDIA_TYPE_AUDIO, recvOnly)
        pc.addTransceiver(MediaStreamTrack.MediaType.MEDIA_TYPE_VIDEO, recvOnly)
        // No audio in or out until this phone talks: an open voice stream makes Android treat
        // the phone as on a call, which lowers ringing and notification sounds.
        pc.setAudioPlayout(false)
        pc.setAudioRecording(false)
    }

    /** Offers, waits for all ICE candidates (butler takes no trickle ICE), and applies butler's answer. */
    suspend fun connect(api: Api): Connected {
        val offer = sdp<SessionDescription> { pc.createOffer(it, MediaConstraints()) }
        sdp<Unit> { pc.setLocalDescription(it, offer) }
        withTimeoutOrNull(3_000) { gathered.await() }
        val connected = api.connect(pc.localDescription.description)
        sdp<Unit> { pc.setRemoteDescription(it, SessionDescription(SessionDescription.Type.ANSWER, connected.answer.sdp)) }
        return connected
    }

    /** The door's audio and the microphone run only while this phone holds the call. */
    fun talk(on: Boolean) {
        if (closed) return
        pc.setAudioPlayout(on)
        pc.setAudioRecording(on && mic != null)
        mic?.setEnabled(on)
    }

    /** Mutes this phone's microphone while talking. */
    fun mute(muted: Boolean) {
        if (!closed) mic?.setEnabled(!muted)
    }

    fun close() {
        closed = true
        pc.dispose()
    }

    @Suppress("UNCHECKED_CAST")
    private suspend fun <T> sdp(start: (SdpObserver) -> Unit): T {
        val done = CompletableDeferred<T>()
        start(object : SdpObserver {
            override fun onCreateSuccess(description: SessionDescription) {
                done.complete(description as T)
            }

            override fun onSetSuccess() {
                done.complete(Unit as T)
            }

            override fun onCreateFailure(error: String) {
                done.completeExceptionally(IllegalStateException(error))
            }

            override fun onSetFailure(error: String) {
                done.completeExceptionally(IllegalStateException(error))
            }
        })
        return done.await()
    }
}
