export type SourceType = 'desktop' | 'window';
export type QualityPreset = '720p30' | '1080p30' | '1080p60';

export interface StreamInfo {
  id: string;
  publisherId: string;
  publisherName: string;
  sourceType: SourceType;
  title: string;
  hasAudio: boolean;
  audioMuted: boolean;
  viewerCount: number;
  startedAt: string;
}

export interface PeerInfo {
  id: string;
  name: string;
  streaming: boolean;
  watchingStreamId?: string;
}

export interface Envelope {
  type: string;
  name?: string;
  password?: string;
  clientId?: string;
  iceServers?: RTCIceServer[];
  streams?: StreamInfo[];
  peers?: PeerInfo[];
  streamId?: string;
  sourceType?: SourceType;
  title?: string;
  hasAudio?: boolean;
  audioMuted?: boolean;
  sdp?: string;
  candidate?: RTCIceCandidateInit;
  code?: string;
  message?: string;
  reason?: string;
}

export interface SavedSettings {
  serverUrl: string;
  displayName: string;
  includeAudio: boolean;
  quality: QualityPreset;
  remember: boolean;
}

export interface TrayState {
  connected: boolean;
  streaming: boolean;
  sourceType: string;
  streamTitle: string;
  hasAudio: boolean;
  audioMuted: boolean;
  previewHidden: boolean;
  viewerCount: number;
  watching: boolean;
  watchingName: string;
}

declare global {
  interface Window {
    go?: {
      main?: {
        App?: {
          LoadSettings: () => Promise<SavedSettings>;
          SaveSettings: (s: SavedSettings) => Promise<void>;
          UpdateTrayState: (state: TrayState) => Promise<void>;
          HideToTray: () => Promise<void>;
          OnWindowMinimized: () => Promise<void>;
        };
      };
    };
    runtime?: {
      EventsOn: (eventName: string, callback: (...data: unknown[]) => void) => () => void;
    };
  }
}
