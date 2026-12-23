import './styles.css';
import { SignalingClient, normalizeServerURL } from './signaling';
import { PublisherSession, ViewerSession, captureDisplay } from './webrtc';
import type {
  Envelope,
  PeerInfo,
  QualityPreset,
  SavedSettings,
  SourceType,
  StreamInfo,
  TrayState,
} from './types';

const STORAGE_KEY = 'streambuddy.settings.v1';

const DEFAULT_SETTINGS: SavedSettings = {
  serverUrl: 'localhost:8080',
  displayName: '',
  includeAudio: true,
  quality: '1080p30',
  remember: true,
};

// DOM elements
const $ = <T extends HTMLElement>(id: string): T => {
  const el = document.getElementById(id);
  if (!el) throw new Error(`Missing DOM element #${id}`);
  return el as T;
};

const connectView = $<HTMLElement>('connect-view');
const mainView = $<HTMLElement>('main-view');
const connectForm = $<HTMLFormElement>('connect-form');
const inputServer = $<HTMLInputElement>('input-server');
const inputName = $<HTMLInputElement>('input-name');
const inputPassword = $<HTMLInputElement>('input-password');
const inputRemember = $<HTMLInputElement>('input-remember');
const connectError = $<HTMLParagraphElement>('connect-error');
const btnConnect = $<HTMLButtonElement>('btn-connect');

const meNameEl = $<HTMLElement>('me-name');
const serverLabelEl = $<HTMLElement>('server-label');
const btnDisconnect = $<HTMLButtonElement>('btn-disconnect');

const broadcastBadge = $<HTMLElement>('broadcast-badge');
const broadcastIdle = $<HTMLElement>('broadcast-idle');
const broadcastLive = $<HTMLElement>('broadcast-live');
const btnShareDesktop = $<HTMLButtonElement>('btn-share-desktop');
const btnShareWindow = $<HTMLButtonElement>('btn-share-window');
const optAudio = $<HTMLInputElement>('opt-audio');
const optQuality = $<HTMLSelectElement>('opt-quality');
const liveSourceTitle = $<HTMLElement>('live-source-title');
const liveSourceSub = $<HTMLElement>('live-source-sub');
const btnToggleMute = $<HTMLButtonElement>('btn-toggle-mute');
const btnStopStream = $<HTMLButtonElement>('btn-stop-stream');

const streamsCountEl = $<HTMLElement>('streams-count');
const streamsListEl = $<HTMLElement>('streams-list');
const peersCountEl = $<HTMLElement>('peers-count');
const peersListEl = $<HTMLUListElement>('peers-list');

const toastEl = $<HTMLElement>('toast');
const stageEmpty = $<HTMLElement>('stage-empty');
const stagePlayer = $<HTMLElement>('stage-player');
const playerTitle = $<HTMLElement>('player-title');
const playerMeta = $<HTMLElement>('player-meta');
const playerStats = $<HTMLElement>('player-stats');
const btnTogglePreview = $<HTMLButtonElement>('btn-toggle-preview');
const btnLeaveStream = $<HTMLButtonElement>('btn-leave-stream');
const videoShell = $<HTMLElement>('video-shell');
const stageVideo = $<HTMLVideoElement>('stage-video');
const previewHiddenBanner = $<HTMLElement>('preview-hidden-banner');
const btnShowPreview = $<HTMLButtonElement>('btn-show-preview');
const viewerControls = $<HTMLElement>('viewer-controls');
const btnViewerMute = $<HTMLButtonElement>('btn-viewer-mute');
const viewerVolume = $<HTMLInputElement>('viewer-volume');
const playerAudioState = $<HTMLElement>('player-audio-state');
const btnFullscreen = $<HTMLButtonElement>('btn-fullscreen');

// App State
const signaling = new SignalingClient();
let myClientId = '';
let myName = '';
let iceServers: RTCIceServer[] = [];
let streams: StreamInfo[] = [];
let peers: PeerInfo[] = [];
let publisher: PublisherSession | null = null;
let viewer: ViewerSession | null = null;
let watchingStreamId = '';
let previewHidden = false;
let isConnected = false;
let lastTrayJSON = '';
let toastTimer: number | null = null;
let statsTimer: number | null = null;
let lastStatsBytes = 0;
let lastStatsTime = 0;

// Settings persistence (Wails Go bindings with localStorage fallback)
async function loadSettings(): Promise<SavedSettings> {
  try {
    if (window.go?.main?.App?.LoadSettings) {
      const s = await window.go.main.App.LoadSettings();
      return { ...DEFAULT_SETTINGS, ...s };
    }
  } catch {
    // fallback below
  }
  try {
    const raw = localStorage.getItem(STORAGE_KEY);
    if (raw) return { ...DEFAULT_SETTINGS, ...JSON.parse(raw) };
  } catch {
    // ignore
  }
  return { ...DEFAULT_SETTINGS };
}

async function saveSettings(s: SavedSettings): Promise<void> {
  try {
    if (window.go?.main?.App?.SaveSettings) {
      await window.go.main.App.SaveSettings(s);
      return;
    }
  } catch {
    // fallback below
  }
  try {
    localStorage.setItem(STORAGE_KEY, JSON.stringify(s));
  } catch {
    // ignore
  }
}

function currentSettings(): SavedSettings {
  return {
    serverUrl: inputServer.value.trim(),
    displayName: inputName.value.trim(),
    includeAudio: optAudio.checked,
    quality: (optQuality.value as QualityPreset) || '1080p30',
    remember: inputRemember.checked,
  };
}

function showToast(text: string): void {
  toastEl.textContent = text;
  toastEl.classList.remove('hidden');
  if (toastTimer !== null) window.clearTimeout(toastTimer);
  toastTimer = window.setTimeout(() => {
    toastEl.classList.add('hidden');
  }, 3500);
}

function showConnectError(message: string): void {
  if (!message) {
    connectError.classList.add('hidden');
    connectError.textContent = '';
    return;
  }
  connectError.textContent = message;
  connectError.classList.remove('hidden');
}

// Connection Lifecycle
connectForm.addEventListener('submit', async (ev) => {
  ev.preventDefault();
  showConnectError('');

  let wsURL: string;
  try {
    wsURL = normalizeServerURL(inputServer.value);
  } catch (err) {
    showConnectError(err instanceof Error ? err.message : 'Invalid server address');
    return;
  }

  const name = inputName.value.trim();
  const password = inputPassword.value;
  if (!name) {
    showConnectError('Enter a display name');
    return;
  }

  btnConnect.disabled = true;
  btnConnect.textContent = 'Connecting…';

  try {
    const welcome = await signaling.connect(wsURL, name, password, {
      onMessage: handleServerMessage,
      onClose: (reason) => {
        isConnected = false;
        teardownSessions(false);
        mainView.classList.add('hidden');
        connectView.classList.remove('hidden');
        showConnectError(reason);
        syncTrayState();
      },
    });

    isConnected = true;
    myClientId = welcome.clientId || '';
    myName = welcome.name || name;
    iceServers = welcome.iceServers || [];
    streams = welcome.streams || [];
    peers = welcome.peers || [];

    if (inputRemember.checked) {
      void saveSettings(currentSettings());
    } else {
      void saveSettings({ ...DEFAULT_SETTINGS, remember: false });
    }

    meNameEl.textContent = myName;
    serverLabelEl.textContent = new URL(wsURL).host;

    connectView.classList.add('hidden');
    mainView.classList.remove('hidden');
    renderAll();
  } catch (err) {
    showConnectError(err instanceof Error ? err.message : 'Could not connect');
  } finally {
    btnConnect.disabled = false;
    btnConnect.textContent = 'Connect';
  }
});

btnDisconnect.addEventListener('click', () => {
  isConnected = false;
  teardownSessions(true);
  signaling.disconnect();
  mainView.classList.add('hidden');
  connectView.classList.remove('hidden');
  showConnectError('');
  syncTrayState();
});

// Signaling Message Dispatch
function handleServerMessage(msg: Envelope): void {
  switch (msg.type) {
    case 'streams_update':
      streams = msg.streams || [];
      peers = msg.peers || [];
      renderAll();
      break;

    case 'publish_answer':
      if (publisher && msg.streamId && msg.sdp) {
        publisher
          .setAnswer(msg.streamId, msg.sdp)
          .catch((err) => showToast(`Publish negotiation error: ${err}`));
      }
      break;

    case 'publish_ice':
      if (publisher && msg.candidate) {
        void publisher.addICECandidate(msg.candidate);
      }
      break;

    case 'watch_offer':
      if (viewer && msg.streamId === viewer.streamId && msg.sdp) {
        viewer
          .handleOffer(msg.sdp)
          .then((answerSDP) => {
            signaling.send({
              type: 'watch_answer',
              streamId: msg.streamId,
              sdp: answerSDP,
            });
          })
          .catch((err) => showToast(`Playback negotiation error: ${err}`));
      }
      break;

    case 'watch_ice':
      if (viewer && msg.streamId === viewer.streamId && msg.candidate) {
        void viewer.addICECandidate(msg.candidate);
      }
      break;

    case 'stream_ended':
      if (msg.streamId && msg.streamId === watchingStreamId) {
        stopWatching(false);
        showToast(msg.reason ? `Stream ended: ${msg.reason}` : 'Stream ended');
      }
      break;

    case 'error':
      showToast(msg.message || 'Server error');
      break;
  }
}

// Publishing (Share Desktop or Share Window)
async function startSharing(sourceType: SourceType): Promise<void> {
  const includeAudio = optAudio.checked;
  const quality = (optQuality.value as QualityPreset) || '1080p30';

  if (inputRemember.checked) {
    void saveSettings(currentSettings());
  }

  let mediaStream: MediaStream;
  try {
    // Must be called immediately in click handler for transient user activation!
    mediaStream = await captureDisplay(sourceType, includeAudio, quality);
  } catch (err) {
    if (err instanceof DOMException && (err.name === 'NotAllowedError' || err.name === 'AbortError')) {
      return; // user cancelled picker
    }
    showToast(err instanceof Error ? err.message : 'Screen capture failed');
    return;
  }

  if (publisher) {
    stopPublishing(true);
  }

  previewHidden = false;
  const session = new PublisherSession(
    mediaStream,
    sourceType,
    quality,
    iceServers,
    (candidate) => {
      signaling.send({ type: 'publish_ice', candidate });
    },
    () => {
      stopPublishing(true);
      showToast('Screen sharing stopped');
    },
  );
  publisher = session;

  try {
    const offerSDP = await session.createOfferSDP();
    signaling.send({
      type: 'publish_offer',
      sourceType,
      title: session.title,
      hasAudio: session.hasAudio(),
      sdp: offerSDP,
    });
  } catch (err) {
    stopPublishing(false);
    showToast(err instanceof Error ? err.message : 'Could not start stream');
    return;
  }

  if (includeAudio && !session.hasAudio()) {
    showToast('Streaming video only (no audio track selected in picker)');
  }

  renderAll();
}

function stopPublishing(notifyServer: boolean): void {
  if (!publisher) return;
  publisher.close();
  publisher = null;
  previewHidden = false;
  if (notifyServer) {
    signaling.send({ type: 'publish_stop' });
  }
  renderAll();
}

btnShareDesktop.addEventListener('click', () => {
  void startSharing('desktop');
});

btnShareWindow.addEventListener('click', () => {
  void startSharing('window');
});

btnStopStream.addEventListener('click', () => {
  stopPublishing(true);
});

function toggleStreamMute(): void {
  if (!publisher || !publisher.hasAudio()) return;
  const nextMuted = !publisher.isAudioMuted();
  const actualMuted = publisher.setAudioMuted(nextMuted);
  signaling.send({
    type: 'publish_update',
    hasAudio: publisher.hasAudio(),
    audioMuted: actualMuted,
  });
  renderBroadcastPanel();
  syncTrayState();
}

btnToggleMute.addEventListener('click', () => {
  toggleStreamMute();
});

optAudio.addEventListener('change', () => {
  if (inputRemember.checked) void saveSettings(currentSettings());
});
optQuality.addEventListener('change', () => {
  if (inputRemember.checked) void saveSettings(currentSettings());
});

// Watching a Friend's Stream
function startWatching(streamId: string): void {
  if (watchingStreamId === streamId && viewer) {
    return;
  }

  stopWatching(true);

  watchingStreamId = streamId;
  viewer = new ViewerSession(
    streamId,
    iceServers,
    (candidate) => {
      signaling.send({ type: 'watch_ice', streamId, candidate });
    },
    (mediaStream) => {
      if (watchingStreamId !== streamId) return;
      attachVideoStream(mediaStream, false);
    },
    () => {
      if (watchingStreamId === streamId) {
        showToast('Stream connection lost');
        stopWatching(true);
      }
    },
  );

  signaling.send({ type: 'watch', streamId });
  renderAll();
}

function stopWatching(notifyServer: boolean): void {
  const wasWatching = watchingStreamId !== '' || viewer !== null;
  if (viewer) {
    viewer.close();
    viewer = null;
  }
  watchingStreamId = '';
  if (notifyServer && wasWatching) {
    signaling.send({ type: 'unwatch' });
  }
  renderAll();
}

function teardownSessions(notifyServer: boolean): void {
  stopWatching(notifyServer);
  stopPublishing(notifyServer);
  stopStatsLoop();
  stageVideo.srcObject = null;
}

btnLeaveStream.addEventListener('click', () => {
  stopWatching(true);
});

btnTogglePreview.addEventListener('click', () => {
  previewHidden = !previewHidden;
  renderStage();
  syncTrayState();
});

btnShowPreview.addEventListener('click', () => {
  previewHidden = false;
  renderStage();
  syncTrayState();
});

btnViewerMute.addEventListener('click', () => {
  stageVideo.muted = !stageVideo.muted;
  btnViewerMute.textContent = stageVideo.muted ? 'Unmute' : 'Mute';
});

viewerVolume.addEventListener('input', () => {
  const vol = Number(viewerVolume.value);
  stageVideo.volume = vol;
  if (vol > 0 && stageVideo.muted) {
    stageVideo.muted = false;
  }
  btnViewerMute.textContent = stageVideo.muted || vol === 0 ? 'Unmute' : 'Mute';
});

btnFullscreen.addEventListener('click', () => {
  if (document.fullscreenElement) {
    void document.exitFullscreen();
  } else {
    void videoShell.requestFullscreen();
  }
});

function attachVideoStream(stream: MediaStream | null, muted: boolean): void {
  if (stageVideo.srcObject !== stream) {
    stageVideo.srcObject = stream;
  }
  stageVideo.muted = muted;
  if (stream) {
    void stageVideo.play().catch(() => {
      // If autoplay with sound is blocked, start muted and let user unmute.
      stageVideo.muted = true;
      btnViewerMute.textContent = 'Unmute';
      void stageVideo.play().catch(() => {});
    });
  }
}

function syncTrayState(): void {
  const update = window.go?.main?.App?.UpdateTrayState;
  if (!update) return;

  const mine = publisher ? streams.find((s) => s.publisherId === myClientId) : undefined;
  const watched = watchingStreamId ? streams.find((s) => s.id === watchingStreamId) : undefined;

  const state: TrayState = {
    connected: isConnected,
    streaming: publisher !== null,
    sourceType: publisher?.sourceType ?? '',
    streamTitle: publisher?.title ?? '',
    hasAudio: publisher ? publisher.hasAudio() : false,
    audioMuted: publisher ? publisher.isAudioMuted() : false,
    previewHidden,
    viewerCount: mine?.viewerCount ?? 0,
    watching: viewer !== null && watchingStreamId !== '',
    watchingName: watched?.publisherName ?? '',
  };

  const serialized = JSON.stringify(state);
  if (serialized === lastTrayJSON) return;
  lastTrayJSON = serialized;
  void update(state);
}

// Rendering
function renderAll(): void {
  renderBroadcastPanel();
  renderStreamsList();
  renderPeersList();
  renderStage();
  syncTrayState();
}

function renderBroadcastPanel(): void {
  if (!publisher) {
    broadcastBadge.classList.add('hidden');
    broadcastIdle.classList.remove('hidden');
    broadcastLive.classList.add('hidden');
    return;
  }

  broadcastBadge.classList.remove('hidden');
  broadcastIdle.classList.add('hidden');
  broadcastLive.classList.remove('hidden');

  const mine = streams.find((s) => s.publisherId === myClientId);
  const viewerCount = mine?.viewerCount ?? 0;
  const kindLabel = publisher.sourceType === 'window' ? 'Window' : 'Desktop';

  liveSourceTitle.textContent = `${kindLabel}: ${publisher.title}`;
  liveSourceSub.textContent =
    viewerCount === 1 ? '1 friend watching' : `${viewerCount} friends watching`;

  if (!publisher.hasAudio()) {
    btnToggleMute.disabled = true;
    btnToggleMute.textContent = 'No Audio';
  } else {
    btnToggleMute.disabled = false;
    btnToggleMute.textContent = publisher.isAudioMuted() ? 'Unmute Audio' : 'Mute Audio';
  }
}

function renderStreamsList(): void {
  streamsCountEl.textContent = String(streams.length);
  streamsListEl.innerHTML = '';

  if (streams.length === 0) {
    const empty = document.createElement('div');
    empty.className = 'list-empty';
    empty.textContent = 'No active streams';
    streamsListEl.appendChild(empty);
    return;
  }

  for (const s of streams) {
    const isMine = s.publisherId === myClientId;
    const isWatching = s.id === watchingStreamId;

    const card = document.createElement('button');
    card.type = 'button';
    card.className = `stream-card${isWatching ? ' active' : ''}${isMine ? ' mine' : ''}`;

    const top = document.createElement('div');
    top.className = 'stream-card-top';

    const name = document.createElement('strong');
    name.textContent = isMine ? `${s.publisherName} (You)` : s.publisherName;

    const pill = document.createElement('span');
    pill.className = 'source-pill';
    pill.textContent = s.sourceType === 'window' ? 'Window' : 'Desktop';

    top.append(name, pill);

    const sub = document.createElement('div');
    sub.className = 'stream-card-sub';
    const audioText = !s.hasAudio ? 'Video only' : s.audioMuted ? 'Audio muted' : 'Audio on';
    sub.textContent = `${s.viewerCount} watching · ${audioText}`;

    card.append(top, sub);

    if (isMine) {
      card.title = 'Your live stream';
      card.addEventListener('click', () => {
        if (watchingStreamId) {
          stopWatching(true);
        }
      });
    } else {
      card.addEventListener('click', () => startWatching(s.id));
    }

    streamsListEl.appendChild(card);
  }
}

function renderPeersList(): void {
  peersCountEl.textContent = String(peers.length);
  peersListEl.innerHTML = '';

  for (const p of peers) {
    const li = document.createElement('li');
    li.className = 'peer-row';

    const dot = document.createElement('span');
    dot.className = `status-dot ${p.streaming ? 'live' : 'online'}`;

    const name = document.createElement('span');
    name.className = 'peer-name';
    name.textContent = p.id === myClientId ? `${p.name} (you)` : p.name;

    li.append(dot, name);

    if (p.streaming) {
      const tag = document.createElement('span');
      tag.className = 'peer-tag';
      tag.textContent = 'LIVE';
      li.appendChild(tag);
    }

    peersListEl.appendChild(li);
  }
}

function renderStage(): void {
  // Priority 1: Watching someone else's stream
  if (viewer && watchingStreamId) {
    const info = streams.find((s) => s.id === watchingStreamId);
    stageEmpty.classList.add('hidden');
    stagePlayer.classList.remove('hidden');
    btnLeaveStream.classList.remove('hidden');
    btnTogglePreview.classList.add('hidden');
    previewHiddenBanner.classList.add('hidden');
    stageVideo.classList.remove('hidden');
    viewerControls.classList.remove('hidden');

    if (info) {
      playerTitle.textContent = `${info.publisherName} — ${info.title}`;
      const kind = info.sourceType === 'window' ? 'Window' : 'Desktop';
      playerMeta.textContent = `${kind} · ${info.viewerCount} watching`;
      if (!info.hasAudio) {
        playerAudioState.textContent = 'Stream has no audio';
      } else if (info.audioMuted) {
        playerAudioState.textContent = 'Streamer muted audio';
      } else {
        playerAudioState.textContent = '';
      }
    }

    attachVideoStream(viewer.mediaStream, stageVideo.muted);
    stageVideo.volume = Number(viewerVolume.value);
    btnViewerMute.textContent = stageVideo.muted ? 'Unmute' : 'Mute';
    startStatsLoop(viewer.pc, 'inbound-rtp');
    return;
  }

  // Priority 2: Local preview of your own live stream
  if (publisher) {
    stageEmpty.classList.add('hidden');
    stagePlayer.classList.remove('hidden');
    btnLeaveStream.classList.add('hidden');
    btnTogglePreview.classList.remove('hidden');
    viewerControls.classList.add('hidden');

    const mine = streams.find((s) => s.publisherId === myClientId);
    const kind = publisher.sourceType === 'window' ? 'Window' : 'Desktop';
    playerTitle.textContent = `Your Stream — ${publisher.title}`;
    playerMeta.textContent = `${kind} · ${mine?.viewerCount ?? 0} watching`;
    btnTogglePreview.textContent = previewHidden ? 'Show Preview' : 'Hide Preview';

    if (previewHidden) {
      stageVideo.srcObject = null;
      stageVideo.classList.add('hidden');
      previewHiddenBanner.classList.remove('hidden');
    } else {
      previewHiddenBanner.classList.add('hidden');
      stageVideo.classList.remove('hidden');
      attachVideoStream(publisher.stream, true);
    }
    startStatsLoop(publisher.pc, 'outbound-rtp');
    return;
  }

  // Idle empty state
  stopStatsLoop();
  stageVideo.srcObject = null;
  stagePlayer.classList.add('hidden');
  stageEmpty.classList.remove('hidden');
}

// Lightweight WebRTC telemetry (polled every 2s only while actively streaming/watching)
function startStatsLoop(pc: RTCPeerConnection, reportType: 'inbound-rtp' | 'outbound-rtp'): void {
  stopStatsLoop();
  lastStatsBytes = 0;
  lastStatsTime = 0;

  const poll = async () => {
    try {
      const stats = await pc.getStats();
      stats.forEach((report) => {
        if (report.type === reportType && report.kind === 'video') {
          const bytes =
            reportType === 'inbound-rtp'
              ? (report.bytesReceived as number | undefined) ?? 0
              : (report.bytesSent as number | undefined) ?? 0;
          const now = report.timestamp as number;
          const w = report.frameWidth as number | undefined;
          const h = report.frameHeight as number | undefined;
          const fps = report.framesPerSecond as number | undefined;

          let mbps = '';
          if (lastStatsTime > 0 && now > lastStatsTime && bytes >= lastStatsBytes) {
            const bits = (bytes - lastStatsBytes) * 8;
            const secs = (now - lastStatsTime) / 1000;
            mbps = `${(bits / secs / 1_000_000).toFixed(1)} Mbps`;
          }
          lastStatsBytes = bytes;
          lastStatsTime = now;

          const parts: string[] = [];
          if (w && h) parts.push(`${w}×${h}`);
          if (fps) parts.push(`${Math.round(fps)} fps`);
          if (mbps) parts.push(mbps);

          if (parts.length > 0) {
            playerStats.textContent = parts.join(' · ');
            playerStats.classList.remove('hidden');
          }
        }
      });
    } catch {
      // ignore transient stats errors
    }
  };

  statsTimer = window.setInterval(() => void poll(), 2000);
}

function stopStatsLoop(): void {
  if (statsTimer !== null) {
    window.clearInterval(statsTimer);
    statsTimer = null;
  }
  playerStats.classList.add('hidden');
  playerStats.textContent = '';
}

// Notification tray integration (Windows Wails runtime)
if (window.runtime?.EventsOn) {
  window.runtime.EventsOn('tray:toggle-mute', () => {
    toggleStreamMute();
  });
  window.runtime.EventsOn('tray:toggle-preview', () => {
    if (!publisher) return;
    previewHidden = !previewHidden;
    renderStage();
    syncTrayState();
  });
  window.runtime.EventsOn('tray:stop-stream', () => {
    stopPublishing(true);
  });
  window.runtime.EventsOn('tray:stop-watching', () => {
    stopWatching(true);
  });
  window.runtime.EventsOn('tray:quitting', () => {
    isConnected = false;
    teardownSessions(true);
    signaling.disconnect();
  });
}

document.addEventListener('visibilitychange', () => {
  if (document.hidden && window.go?.main?.App?.OnWindowMinimized) {
    void window.go.main.App.OnWindowMinimized();
  }
});

// Boot
void (async () => {
  const saved = await loadSettings();
  inputServer.value = saved.serverUrl || DEFAULT_SETTINGS.serverUrl;
  inputName.value = saved.displayName || '';
  optAudio.checked = saved.includeAudio;
  optQuality.value = saved.quality || '1080p30';
  inputRemember.checked = saved.remember;
  syncTrayState();
})();
