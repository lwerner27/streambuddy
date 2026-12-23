import type { QualityPreset, SourceType } from './types';

export interface QualitySpec {
  width: number;
  height: number;
  frameRate: number;
  maxBitrate: number;
}

const QUALITY_MAP: Record<QualityPreset, QualitySpec> = {
  '720p30': { width: 1280, height: 720, frameRate: 30, maxBitrate: 2_500_000 },
  '1080p30': { width: 1920, height: 1080, frameRate: 30, maxBitrate: 4_500_000 },
  '1080p60': { width: 1920, height: 1080, frameRate: 60, maxBitrate: 6_500_000 },
};

// DisplayMediaStreamOptions extended with Chromium/WebView2 surface hints.
interface ExtendedDisplayMediaOptions extends DisplayMediaStreamOptions {
  selfBrowserSurface?: 'include' | 'exclude';
  surfaceSwitching?: 'include' | 'exclude';
  systemAudio?: 'include' | 'exclude';
  monitorTypeSurfaces?: 'include' | 'exclude';
}

/**
 * Must be invoked directly inside a user click event handler (transient user activation).
 */
export async function captureDisplay(
  sourceType: SourceType,
  includeAudio: boolean,
  quality: QualityPreset,
): Promise<MediaStream> {
  if (!navigator.mediaDevices || !navigator.mediaDevices.getDisplayMedia) {
    throw new Error('Screen capture is not supported in this runtime');
  }

  const spec = QUALITY_MAP[quality] ?? QUALITY_MAP['1080p30'];
  const options: ExtendedDisplayMediaOptions = {
    video: {
      displaySurface: sourceType === 'window' ? 'window' : 'monitor',
      width: { ideal: spec.width, max: spec.width },
      height: { ideal: spec.height, max: spec.height },
      frameRate: { ideal: spec.frameRate, max: spec.frameRate },
    } as MediaTrackConstraints,
    audio: includeAudio
      ? {
          echoCancellation: false,
          noiseSuppression: false,
          autoGainControl: false,
        }
      : false,
    selfBrowserSurface: 'exclude',
    surfaceSwitching: 'exclude',
    monitorTypeSurfaces: 'include',
    systemAudio: includeAudio ? 'include' : 'exclude',
  };

  return navigator.mediaDevices.getDisplayMedia(options);
}

export class PublisherSession {
  readonly pc: RTCPeerConnection;
  readonly stream: MediaStream;
  readonly sourceType: SourceType;
  readonly title: string;
  streamId = '';
  private remoteSet = false;
  private pendingICE: RTCIceCandidateInit[] = [];

  constructor(
    stream: MediaStream,
    sourceType: SourceType,
    quality: QualityPreset,
    iceServers: RTCIceServer[],
    onICECandidate: (candidate: RTCIceCandidateInit) => void,
    onEnded: () => void,
  ) {
    this.stream = stream;
    this.sourceType = sourceType;

    const videoTrack = stream.getVideoTracks()[0];
    const rawLabel = videoTrack?.label?.trim() || '';
    this.title = rawLabel || (sourceType === 'window' ? 'Window' : 'Desktop');

    // Hint to Chromium encoder to prioritize crisp text/detail or smooth motion.
    if (videoTrack && 'contentHint' in videoTrack) {
      try {
        videoTrack.contentHint = quality === '1080p60' ? 'motion' : 'detail';
      } catch {
        // optional browser hint
      }
    }

    this.pc = new RTCPeerConnection({ iceServers });

    const spec = QUALITY_MAP[quality] ?? QUALITY_MAP['1080p30'];
    for (const track of stream.getTracks()) {
      const sender = this.pc.addTrack(track, stream);
      if (track.kind === 'video') {
        const params = sender.getParameters();
        if (!params.encodings || params.encodings.length === 0) {
          params.encodings = [{}];
        }
        params.encodings[0].maxBitrate = spec.maxBitrate;
        params.encodings[0].maxFramerate = spec.frameRate;
        sender.setParameters(params).catch(() => {
          // ignore if browser rejects bitrate cap before negotiation
        });
      }
    }

    this.pc.onicecandidate = (ev) => {
      if (ev.candidate) {
        onICECandidate(ev.candidate.toJSON());
      }
    };

    if (videoTrack) {
      videoTrack.onended = () => onEnded();
    }
  }

  hasAudio(): boolean {
    return this.stream.getAudioTracks().length > 0;
  }

  isAudioMuted(): boolean {
    const audio = this.stream.getAudioTracks()[0];
    return !audio || !audio.enabled;
  }

  setAudioMuted(muted: boolean): boolean {
    const audio = this.stream.getAudioTracks()[0];
    if (!audio) return true;
    audio.enabled = !muted;
    return !audio.enabled;
  }

  async createOfferSDP(): Promise<string> {
    const offer = await this.pc.createOffer();
    await this.pc.setLocalDescription(offer);
    if (!offer.sdp) {
      throw new Error('Failed to generate publisher SDP');
    }
    return offer.sdp;
  }

  async setAnswer(streamId: string, sdp: string): Promise<void> {
    this.streamId = streamId;
    await this.pc.setRemoteDescription({ type: 'answer', sdp });
    this.remoteSet = true;
    for (const c of this.pendingICE) {
      await this.pc.addIceCandidate(c).catch(() => {});
    }
    this.pendingICE = [];
  }

  async addICECandidate(candidate: RTCIceCandidateInit): Promise<void> {
    if (!this.remoteSet) {
      this.pendingICE.push(candidate);
      return;
    }
    await this.pc.addIceCandidate(candidate).catch(() => {});
  }

  close(): void {
    for (const track of this.stream.getTracks()) {
      track.onended = null;
      track.stop();
    }
    this.pc.onicecandidate = null;
    this.pc.close();
  }
}

export class ViewerSession {
  readonly pc: RTCPeerConnection;
  readonly streamId: string;
  readonly mediaStream = new MediaStream();
  private remoteSet = false;
  private pendingICE: RTCIceCandidateInit[] = [];

  constructor(
    streamId: string,
    iceServers: RTCIceServer[],
    onICECandidate: (candidate: RTCIceCandidateInit) => void,
    onTrackReady: (stream: MediaStream) => void,
    onConnectionLost: () => void,
  ) {
    this.streamId = streamId;
    this.pc = new RTCPeerConnection({ iceServers });

    this.pc.onicecandidate = (ev) => {
      if (ev.candidate) {
        onICECandidate(ev.candidate.toJSON());
      }
    };

    this.pc.ontrack = (ev) => {
      if (!this.mediaStream.getTracks().some((t) => t.id === ev.track.id)) {
        this.mediaStream.addTrack(ev.track);
      }
      onTrackReady(this.mediaStream);
    };

    this.pc.onconnectionstatechange = () => {
      if (this.pc.connectionState === 'failed') {
        onConnectionLost();
      }
    };
  }

  async handleOffer(sdp: string): Promise<string> {
    await this.pc.setRemoteDescription({ type: 'offer', sdp });
    this.remoteSet = true;
    for (const c of this.pendingICE) {
      await this.pc.addIceCandidate(c).catch(() => {});
    }
    this.pendingICE = [];

    const answer = await this.pc.createAnswer();
    await this.pc.setLocalDescription(answer);
    if (!answer.sdp) {
      throw new Error('Failed to generate viewer SDP answer');
    }
    return answer.sdp;
  }

  async addICECandidate(candidate: RTCIceCandidateInit): Promise<void> {
    if (!this.remoteSet) {
      this.pendingICE.push(candidate);
      return;
    }
    await this.pc.addIceCandidate(candidate).catch(() => {});
  }

  close(): void {
    this.pc.onicecandidate = null;
    this.pc.ontrack = null;
    this.pc.onconnectionstatechange = null;
    this.pc.close();
  }
}
