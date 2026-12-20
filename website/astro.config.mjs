import { execFileSync } from 'node:child_process';
import starlight from '@astrojs/starlight';
import tailwindcss from '@tailwindcss/vite';
import { defineConfig } from 'astro/config';

const base = '/agent-repos';

function resolveLatestVersion() {
  const fromEnv = (process.env.PUBLIC_LATEST_VERSION || '').trim();
  if (/^v\d+\.\d+\.\d+(?:[-+][0-9A-Za-z.-]+)?$/.test(fromEnv)) {
    return fromEnv;
  }
  try {
    const tags = execFileSync('git', ['tag', '--list', 'v*', '--sort=-v:refname'], {
      encoding: 'utf8',
      stdio: ['ignore', 'pipe', 'ignore'],
    })
      .split(/\r?\n/)
      .map((line) => line.trim())
      .filter((tag) => /^v\d+\.\d+\.\d+$/.test(tag));
    return tags[0] ?? '';
  } catch {
    return '';
  }
}

export default defineConfig({
  site: 'https://mudssky.github.io',
  base,
  vite: {
    plugins: [tailwindcss()],
    define: {
      __AGENT_REPOS_VERSION__: JSON.stringify(resolveLatestVersion()),
    },
  },
  integrations: [
    starlight({
      title: 'agent-repos',
      description:
        'A multi-repo Git control tower for humans and coding agents — interactive two-pane TUI, plan-first sync, streaming Live Grep, runtime links, and deterministic JSON.',
      favicon: '/favicon.svg',
      logo: {
        src: './public/favicon.svg',
        alt: 'agent-repos',
      },
      defaultLocale: 'root',
      locales: {
        root: {
          label: 'English',
          lang: 'en',
        },
        'zh-cn': {
          label: '简体中文',
          lang: 'zh-CN',
        },
      },
      social: [
        {
          icon: 'github',
          label: 'GitHub',
          href: 'https://github.com/mudssky/agent-repos',
        },
      ],
      customCss: [
        '@fontsource-variable/space-grotesk',
        '@fontsource-variable/jetbrains-mono',
        './src/styles/control-tower.css',
      ],
      head: [
        {
          tag: 'meta',
          attrs: {
            property: 'og:type',
            content: 'website',
          },
        },
        {
          tag: 'script',
          content: `
            (function () {
              // Default first-time visitors to dark mode so the Control Tower palette hits immediately.
              try {
                if (!localStorage.getItem('starlight-theme')) {
                  localStorage.setItem('starlight-theme', 'dark');
                  document.documentElement.dataset.theme = 'dark';
                }
              } catch {}

              // First-visit smart locale routing on the root landing page only; respects explicit user choice.
              try {
                var key = 'agent-repos-lang-pref';
                var path = window.location.pathname;
                var base = '${base}';
                var isRoot = path === base || path === base + '/';
                var isZh = path.indexOf(base + '/zh-cn') === 0;
                if (isZh) {
                  localStorage.setItem(key, 'zh-cn');
                } else if (isRoot) {
                  var saved = localStorage.getItem(key);
                  var lang = (navigator.language || '').toLowerCase();
                  if (!saved && lang.indexOf('zh') === 0) {
                    window.location.replace(base + '/zh-cn/' + window.location.search + window.location.hash);
                  }
                }
                document.addEventListener('change', function (ev) {
                  var target = ev.target;
                  if (target && target.tagName === 'SELECT' && target.closest('starlight-lang-select')) {
                    var val = String(target.value || '');
                    localStorage.setItem(key, val.indexOf('/zh-cn') !== -1 ? 'zh-cn' : 'en');
                  }
                });
              } catch {}
            })();
          `,
        },
      ],
      sidebar: [
        {
          label: 'Guides',
          translations: { 'zh-CN': '使用指南' },
          items: [
            {
              label: 'Getting Started',
              translations: { 'zh-CN': '快速开始' },
              slug: 'guides/getting-started',
            },
            {
              label: 'Control Tower TUI',
              translations: { 'zh-CN': '控制塔 TUI' },
              slug: 'guides/tui-control-tower',
            },
            {
              label: 'Manifest & Runtime Links',
              translations: { 'zh-CN': '清单与运行链接' },
              slug: 'guides/manifest-and-links',
            },
            {
              label: 'Safe Sync & Worktree Views',
              translations: { 'zh-CN': '安全同步与多仓视图' },
              slug: 'guides/sync-and-views',
            },
            {
              label: 'Coding Agent Integration',
              translations: { 'zh-CN': '编程 Agent 集成' },
              slug: 'guides/agent-integration',
            },
          ],
        },
        {
          label: 'Reference',
          translations: { 'zh-CN': '命令速查' },
          items: [
            {
              label: 'CLI Commands & Aliases',
              translations: { 'zh-CN': 'CLI 命令与短别名' },
              slug: 'reference/commands',
            },
          ],
        },
        {
          label: 'Resources',
          translations: { 'zh-CN': '相关链接' },
          items: [
            {
              label: 'GitHub Releases',
              translations: { 'zh-CN': 'GitHub Releases 下载' },
              link: 'https://github.com/mudssky/agent-repos/releases/latest',
              attrs: { target: '_blank', rel: 'noopener noreferrer' },
            },
            {
              label: 'Source Repository',
              translations: { 'zh-CN': '源码仓库' },
              link: 'https://github.com/mudssky/agent-repos',
              attrs: { target: '_blank', rel: 'noopener noreferrer' },
            },
          ],
        },
      ],
    }),
  ],
});
