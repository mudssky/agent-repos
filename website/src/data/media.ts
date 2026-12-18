export const SITE_META = {
  version: 'v0.12.0',
  repoUrl: 'https://github.com/mudssky/agent-repos',
  releasesUrl: 'https://github.com/mudssky/agent-repos/releases/latest',
  installScriptUnix: 'https://raw.githubusercontent.com/mudssky/agent-repos/main/scripts/install.sh',
  installScriptWin: 'https://raw.githubusercontent.com/mudssky/agent-repos/main/scripts/install.ps1',
};

export interface VideoTrackConfig {
  /** Direct MP4 URL (e.g. GitHub Release asset or media/intro-en.mp4). Empty string activates the interactive TUI cinema fallback. */
  src: string;
  /** WebVTT subtitle URL (optional). */
  vtt: string;
  /** Poster image relative to BASE_URL. */
  poster: string;
  /** Fallback animated GIF relative to BASE_URL. */
  fallbackGif: string;
  /** Subtitle language code. */
  srclang: string;
  /** Subtitle track label. */
  label: string;
}

/**
 * Bilingual media configuration.
 * When PV-008 narrated videos are published, fill `src` and `vtt` here to switch the
 * Theater section automatically into the native HTML5 bilingual MP4 + WebVTT player.
 */
export const BILINGUAL_MEDIA: Record<'en' | 'zh', VideoTrackConfig> = {
  en: {
    src: '',
    vtt: '',
    poster: 'media/tui-overview-en.png',
    fallbackGif: 'media/tui-demo.gif',
    srclang: 'en',
    label: 'English',
  },
  zh: {
    src: '',
    vtt: '',
    poster: 'media/tui-overview-zh.png',
    fallbackGif: 'media/tui-demo-zh.gif',
    srclang: 'zh-CN',
    label: '简体中文',
  },
};

export const SCREENSHOTS = {
  en: {
    gif: 'media/tui-demo.gif',
    grep: 'media/tui-live-grep-en.png',
    overview: 'media/tui-overview-en.png',
  },
  zh: {
    gif: 'media/tui-demo-zh.gif',
    grep: 'media/tui-live-grep-zh.png',
    overview: 'media/tui-overview-zh.png',
  },
} as const;
