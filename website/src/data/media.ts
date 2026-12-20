export const SITE_META = {
  version: typeof __AGENT_REPOS_VERSION__ === 'string' ? __AGENT_REPOS_VERSION__ : '',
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
 * Bilingual media configuration (PV-010).
 * Videos are served from GitHub Releases (v0.12.0) to keep the Git repository slim,
 * while WebVTT caption tracks and posters are served same-origin from GitHub Pages.
 */
export const BILINGUAL_MEDIA: Record<'en' | 'zh', VideoTrackConfig> = {
  en: {
    src: 'https://github.com/mudssky/agent-repos/releases/download/v0.12.0/agent-repos-intro-en-720p.mp4',
    vtt: 'media/intro-en.vtt',
    poster: 'media/intro-poster-en.jpg',
    fallbackGif: 'media/tui-demo.gif',
    srclang: 'en',
    label: 'English',
  },
  zh: {
    src: 'https://github.com/mudssky/agent-repos/releases/download/v0.12.0/agent-repos-intro-zh-720p.mp4',
    vtt: 'media/intro-zh.vtt',
    poster: 'media/intro-poster-zh.jpg',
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
