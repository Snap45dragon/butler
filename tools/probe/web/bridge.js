'use strict';

// Phase 0 bridge test page. Shows the door's video, plays its audio, sends
// the microphone, and prints delay figures from WebRTC's own statistics.

const token = new URLSearchParams(location.search).get('t') ?? '';
const $ = (id) => document.getElementById(id);
const setStatus = (text) => { $('status').textContent = text; };

$('connect').addEventListener('click', () => {
  connect().catch((err) => {
    setStatus('Failed: ' + err.message);
    $('connect').disabled = false;
  });
});

async function connect() {
  $('connect').disabled = true;
  const pc = new RTCPeerConnection();

  // The mic needs a secure page: localhost, or https (-web-tls).
  let mic = null;
  if (navigator.mediaDevices?.getUserMedia) {
    try {
      mic = await navigator.mediaDevices.getUserMedia({
        audio: { echoCancellation: true, noiseSuppression: true, autoGainControl: true },
      });
    } catch (err) {
      setStatus('Microphone unavailable (' + err.name + '): listening only');
    }
  } else {
    setStatus('No microphone on an insecure page: listening only. Use localhost or -web-tls.');
  }
  if (mic) {
    pc.addTrack(mic.getAudioTracks()[0], mic);
  } else {
    pc.addTransceiver('audio', { direction: 'recvonly' });
  }
  pc.addTransceiver('video', { direction: 'recvonly' });

  const remote = new MediaStream();
  $('door').srcObject = remote;
  pc.ontrack = (e) => {
    remote.addTrack(e.track);
    $('door').play().catch(() => {});
  };
  pc.onconnectionstatechange = () => setStatus('Connection: ' + pc.connectionState);

  await pc.setLocalDescription(await pc.createOffer());
  await gatheringComplete(pc);
  const res = await fetch('offer', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', 'X-Bridge-Token': token },
    body: JSON.stringify(pc.localDescription),
  });
  if (!res.ok) {
    throw new Error('bridge said ' + res.status + ': ' + (await res.text()));
  }
  await pc.setRemoteDescription(await res.json());
  setStatus('Connected; waiting for a call');
  setInterval(() => showStats(pc), 1000);
}

// No trickle ICE: send the offer once every candidate is in it.
function gatheringComplete(pc) {
  if (pc.iceGatheringState === 'complete') return Promise.resolve();
  return new Promise((resolve) => {
    const done = () => {
      if (pc.iceGatheringState === 'complete') resolve();
    };
    pc.addEventListener('icegatheringstatechange', done);
    setTimeout(resolve, 3000); // use what we have
  });
}

const ms = (seconds) => (seconds * 1000).toFixed(0) + ' ms';

async function showStats(pc) {
  const lines = [];
  (await pc.getStats()).forEach((s) => {
    if (s.type === 'inbound-rtp') {
      const buffer = s.jitterBufferEmittedCount ? ms(s.jitterBufferDelay / s.jitterBufferEmittedCount) : '-';
      if (s.kind === 'audio') {
        lines.push(`door audio: ${s.packetsReceived} packets, ${s.packetsLost} lost, buffer ${buffer}`);
      } else {
        lines.push(`door video: ${s.frameWidth ?? '?'}x${s.frameHeight ?? '?'} @ ${s.framesPerSecond ?? 0} fps, ` +
          `${s.framesDecoded ?? 0} frames, ${s.keyFramesDecoded ?? 0} keyframes, ${s.freezeCount ?? 0} freezes, buffer ${buffer}`);
      }
    } else if (s.type === 'outbound-rtp' && s.kind === 'audio') {
      lines.push(`mic to door: ${s.packetsSent} packets`);
    } else if (s.type === 'candidate-pair' && s.nominated && s.state === 'succeeded') {
      lines.push(`network round trip: ${s.currentRoundTripTime !== undefined ? ms(s.currentRoundTripTime) : '-'}`);
    }
  });
  $('stats').textContent = lines.join('\n');
}
