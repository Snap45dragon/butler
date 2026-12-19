'use strict';

// The call page: rings when a button is pressed at the door, answers, shows
// the visitor and carries both directions of audio. The WebRTC connection is
// made as soon as the page opens, so one tap on Answer is enough, even when
// the app was just opened from a notification.

const $ = (id) => document.getElementById(id);
let clientId = null; // secret: proves this page's requests
let handle = null; // public: how other pages see who answered
let pc = null;
let micStream = null;
let micTrack = null;
let micDenied = false;
let reconnecting = false;
let audio = null; // AudioContext for the ring tone
let ringTimer = null;
let ready = null; // resolves once this page's first connection is made
let installPrompt = null;
let pushKey = null; // butler's VAPID public key, when alerts are set up
const NAME = 'butler-phone-name';

$('answer').addEventListener('click', answer);
$('hangup').addEventListener('click', () => act('/api/hangup'));
$('unlock').addEventListener('click', unlock);
$('install').addEventListener('click', install);
$('alerts-on').addEventListener('click', () => turnOnAlerts().catch((err) => setNote(err.message)));
$('alerts-test').addEventListener('click', () => testAlert().catch((err) => setNote(err.message)));
$('alerts-off').addEventListener('click', () => turnOffAlerts().catch((err) => setNote(err.message)));

function setStatus(text) { $('status').textContent = text; }
function setNote(text) { $('note').textContent = text; $('note').hidden = !text; }
function fail(err) { setStatus('Something went wrong'); setNote(err.message + ' (reload the page)'); }


async function start() {
  setStatus('Connecting…');
  audio = new AudioContext();
  // Chrome may hold sound until the first tap; an installed app usually may play at once.
  if (audio.state === 'suspended') {
    setNote('Tap the screen once to turn on the ring sound.');
    document.addEventListener('pointerdown', () => audio.resume().then(() => setNote('')), { once: true });
  }
  ready = connect();
  await ready;
  const events = new EventSource('api/events');
  events.onmessage = (e) => render(JSON.parse(e.data));
  events.onerror = () => setNote('Lost contact with butler, retrying…');
  setInterval(showStats, 2000);
}

// connect opens this page's WebRTC connection to butler. It runs again
// after a network drop (phone asleep, Wi-Fi change), reusing the microphone.
async function connect() {
  const conn = new RTCPeerConnection();
  if (!micStream && !micDenied) {
    try {
      micStream = await navigator.mediaDevices.getUserMedia({
        audio: { echoCancellation: true, noiseSuppression: true, autoGainControl: true },
      });
      micTrack = micStream.getAudioTracks()[0];
      micTrack.enabled = false; // silent until this page holds the call
    } catch (err) {
      micDenied = true;
      setNote('No microphone (' + err.name + '): you can listen but not talk.');
    }
  }
  if (micTrack) {
    conn.addTrack(micTrack, micStream);
  } else {
    conn.addTransceiver('audio', { direction: 'recvonly' });
  }
  conn.addTransceiver('video', { direction: 'recvonly' });

  const remote = new MediaStream();
  $('video').srcObject = remote;
  conn.ontrack = (e) => {
    remote.addTrack(e.track);
    $('video').play().catch(() => {});
  };
  conn.onconnectionstatechange = () => {
    if (conn.connectionState === 'failed' || conn.connectionState === 'closed') reconnect(conn);
  };

  await conn.setLocalDescription(await conn.createOffer());
  await gatheringComplete(conn);
  const res = await post('api/connect', { offer: conn.localDescription });
  await conn.setRemoteDescription(res.answer);
  pc = conn;
  clientId = res.clientId;
  handle = res.handle;
  $('unlock').hidden = !res.unlock;
}

// reconnect replaces a dead connection, retrying every few seconds.
async function reconnect(dead) {
  if (reconnecting || dead !== pc) return;
  reconnecting = true;
  setNote('Connection lost, reconnecting…');
  dead.close();
  for (;;) {
    try {
      await connect();
      setNote('');
      break;
    } catch (err) {
      await new Promise((r) => setTimeout(r, 3000));
    }
  }
  reconnecting = false;
}

// Send the offer once all candidates are in it (no trickle ICE).
function gatheringComplete(pc) {
  if (pc.iceGatheringState === 'complete') return Promise.resolve();
  return new Promise((resolve) => {
    pc.addEventListener('icegatheringstatechange', () => {
      if (pc.iceGatheringState === 'complete') resolve();
    });
    setTimeout(resolve, 3000);
  });
}

async function post(path, body) {
  const res = await fetch(path, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', 'X-Butler': '1' },
    body: JSON.stringify(body),
  });
  if (!res.ok) throw Object.assign(new Error((await res.text()).trim() || res.statusText), { status: res.status });
  return res.status === 204 ? null : res.json();
}

// answer works even if the page opened a moment ago: it waits for the
// connection (butler says 409 until media can flow), for up to 10 s.
async function answer() {
  $('answer').disabled = true;
  audio?.resume();
  $('video').play().catch(() => {}); // the tap allows the door's audio to play
  try {
    await ready;
    for (let tries = 0; ; tries++) {
      try {
        await post('api/answer', { clientId });
        return;
      } catch (err) {
        if (err.status !== 409 || !err.message.includes('not connected') || tries >= 20) throw err;
        setNote('Connecting…');
        await new Promise((r) => setTimeout(r, 500));
      }
    }
  } catch (err) {
    setNote(err.message);
  } finally {
    $('answer').disabled = false;
  }
}

async function act(path) {
  try {
    await post(path, { clientId });
  } catch (err) {
    setNote(err.message);
  }
}

// Unlocking opens the door, so it asks first.
async function unlock() {
  if (!confirm('Unlock the door?')) return;
  $('unlock').disabled = true;
  setNote('Unlocking…');
  try {
    await post('api/unlock', { clientId });
    setNote('Unlocked');
  } catch (err) {
    setNote(err.message);
  } finally {
    $('unlock').disabled = false;
  }
}

function render(s) {
  const mine = s.status === 'answered' && s.answeredBy === handle;
  if (micTrack) micTrack.enabled = mine;
  ring(s.status === 'ringing');
  $('answer').hidden = s.status !== 'ringing';
  $('hangup').hidden = !mine;
  $('video').hidden = !mine;

  if (s.status === 'ringing') {
    setStatus('Someone is at the door (button ' + s.button + ')');
  } else if (mine) {
    setStatus('Talking');
  } else if (s.status === 'answered') {
    setStatus('Answered on another device');
  } else if (s.last && s.last.outcome === 'missed') {
    setStatus('Missed call (button ' + s.last.button + ') at ' + new Date(s.last.ended).toLocaleTimeString());
  } else {
    setStatus('No one at the door');
  }
  if (s.status !== 'idle') setNote('');
  showLock(s.status !== 'idle' && s.lock);
}

// The Yale lock's state, only while a call is on.
const LOCK_WORDS = {
  LOCKED: 'locked', UNLOCKED: 'unlocked', LOCKING: 'locking', UNLOCKING: 'unlocking',
  JAMMED: 'jammed', SECUREMODE: 'locked (secure mode)', UNLATCHED: 'unlatched', UNLATCHING: 'unlatching',
};
const DOOR_WORDS = { CLOSED: 'door closed', OPENED: 'door open', AJAR: 'door ajar' };

function showLock(lock) {
  $('lock').hidden = !lock;
  if (!lock) return;
  const state = [LOCK_WORDS[lock.lock], DOOR_WORDS[lock.door]].filter(Boolean).join(', ');
  const text = {
    connecting: 'connecting…',
    connected: state || 'connected',
    retrying: "can't reach it, retrying…",
    unlocking: 'unlocking…',
    unlocked: 'unlocked',
  }[lock.status] ?? lock.status;
  const open = lock.status === 'unlocked' || lock.lock === 'UNLOCKED';
  $('lock').textContent = (open ? '🔓' : '🔒') + ' Lock: ' + text;
}

// A two-tone chime every 2 s while ringing.
function ring(on) {
  if (!on) {
    clearInterval(ringTimer);
    ringTimer = null;
    return;
  }
  if (ringTimer || !audio) return;
  const chime = () => {
    [660, 880].forEach((freq, i) => {
      const osc = audio.createOscillator();
      const gain = audio.createGain();
      const t = audio.currentTime + i * 0.35;
      osc.frequency.value = freq;
      gain.gain.setValueAtTime(0.25, t);
      gain.gain.exponentialRampToValueAtTime(0.001, t + 0.3);
      osc.connect(gain).connect(audio.destination);
      osc.start(t);
      osc.stop(t + 0.3);
    });
  };
  chime();
  ringTimer = setInterval(chime, 2000);
}

const ms = (s) => (s * 1000).toFixed(0) + ' ms';

async function showStats() {
  if (!pc || !$('stats').checkVisibility()) return;
  const lines = [];
  (await pc.getStats()).forEach((s) => {
    if (s.type === 'inbound-rtp') {
      const buffer = s.jitterBufferEmittedCount ? ms(s.jitterBufferDelay / s.jitterBufferEmittedCount) : '-';
      lines.push(s.kind === 'audio'
        ? `door audio: ${s.packetsReceived} packets, ${s.packetsLost} lost, buffer ${buffer}`
        : `door video: ${s.frameWidth ?? '?'}x${s.frameHeight ?? '?'} @ ${s.framesPerSecond ?? 0} fps, ${s.freezeCount ?? 0} freezes, buffer ${buffer}`);
    } else if (s.type === 'outbound-rtp' && s.kind === 'audio') {
      lines.push(`microphone: ${s.packetsSent} packets sent`);
    } else if (s.type === 'candidate-pair' && s.nominated && s.state === 'succeeded') {
      lines.push(`round trip: ${s.currentRoundTripTime !== undefined ? ms(s.currentRoundTripTime) : '-'}`);
    }
  });
  $('stats').textContent = lines.join('\n');
}

async function install() {
  installPrompt?.prompt();
  await installPrompt?.userChoice;
  installPrompt = null;
  $('install').hidden = true;
}

// Chrome offers installing once the page qualifies; the button shows it.
window.addEventListener('beforeinstallprompt', (e) => {
  e.preventDefault();
  installPrompt = e;
  $('install').hidden = false;
});
window.addEventListener('appinstalled', () => { $('install').hidden = true; });

// Doorbell alerts: a push subscription per phone, named so others can see
// who answered. Shown only when butler has alerts set up (--data).
async function setupAlerts() {
  if (!('PushManager' in window)) return;
  const res = await fetch('api/push/key');
  if (!res.ok) return;
  pushKey = (await res.json()).key;
  const sub = await subscription();
  const name = localStorage.getItem(NAME);
  if (sub && name && Notification.permission === 'granted') {
    await post('api/push/subscribe', { subscription: sub.toJSON(), name }); // in case butler lost its list
  }
  showAlerts(Boolean(sub && name && Notification.permission === 'granted'));
  $('alerts').hidden = false;
}

// This phone's subscription, unless it was made for an older butler key.
async function subscription() {
  const reg = await navigator.serviceWorker.ready;
  const sub = await reg.pushManager.getSubscription();
  const key = sub?.options.applicationServerKey;
  if (!sub || (key && b64(key) === pushKey)) return sub;
  await sub.unsubscribe();
  return null;
}

function b64(buffer) {
  return btoa(String.fromCharCode(...new Uint8Array(buffer))).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
}

function showAlerts(on) {
  $('alerts-state').textContent = on ? '🔔 Alerts on for ' + localStorage.getItem(NAME) : '';
  $('alerts-state').hidden = !on;
  $('alerts-on').hidden = on;
  $('alerts-test').hidden = !on;
  $('alerts-off').hidden = !on;
}

async function turnOnAlerts() {
  const name = prompt('A name for this phone (others see "Answered by …"):', localStorage.getItem(NAME) || '')?.trim();
  if (!name) return;
  if ((await Notification.requestPermission()) !== 'granted') {
    setNote('Notifications are blocked: allow them for Butler in the phone\'s settings, then try again.');
    return;
  }
  const reg = await navigator.serviceWorker.ready;
  const sub = (await subscription()) || (await reg.pushManager.subscribe({ userVisibleOnly: true, applicationServerKey: pushKey }));
  await post('api/push/subscribe', { subscription: sub.toJSON(), name });
  localStorage.setItem(NAME, name);
  showAlerts(true);
  await testAlert();
}

async function testAlert() {
  const sub = await subscription();
  if (!sub) return showAlerts(false);
  setNote('Sending a test alert…');
  await post('api/push/test', { endpoint: sub.endpoint });
  setNote('Test alert sent. It should show in a few seconds, even with the phone locked.');
}

async function turnOffAlerts() {
  const sub = await subscription();
  if (sub) {
    await post('api/push/unsubscribe', { endpoint: sub.endpoint });
    await sub.unsubscribe();
  }
  showAlerts(false);
  setNote('Alerts are off on this phone.');
}

if ('serviceWorker' in navigator) {
  navigator.serviceWorker.register('/sw.js').catch((err) => console.warn('service worker:', err));
  setupAlerts().catch((err) => console.warn('alerts:', err));
}
start().catch((err) => fail(err));
