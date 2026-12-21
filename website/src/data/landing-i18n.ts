export type LandingLang = 'en' | 'zh';

export interface InstallMethod {
  id: string;
  label: string;
  note: string;
  cmd: string;
}

export interface KeyHint {
  key: string;
  label: string;
  detail: string;
}

export interface LandingCopy {
  badge: string;
  heroTitleLead: string;
  heroTitleAccent: string;
  heroSubtitle: string;
  primaryCta: string;
  secondaryCta: string;
  githubCta: string;
  docsHref: string;
  cliRefHref: string;
  altLangLabel: string;
  altLangHref: string;
  stats: Array<{ value: string; label: string }>;
  installLabel: string;
  installAliasNote: string;
  copyLabel: string;
  copiedLabel: string;
  installMethods: InstallMethod[];
  stageTabs: {
    gif: string;
    grep: string;
    overview: string;
  };
  stageCaption: {
    gif: string;
    grep: string;
    overview: string;
  };
  keyHudHint: string;
  keyHints: KeyHint[];
  topologyEyebrow: string;
  topologyTitle: string;
  topologySubtitle: string;
  topologyPillars: Array<{ tag: string; title: string; desc: string }>;
  topologyTreeTitle: string;
  topologyTreeBadge: string;
  topologyTreeCaption: string;
  topologyTreeLines: Array<{ path: string; note: string; accent?: 'emerald' | 'cyan' | 'amber' | 'muted' }>;
  topologyLeftTitle: string;
  topologyLeftItems: Array<{ file: string; role: string }>;
  topologyEngineTitle: string;
  topologyEnginePills: string[];
  topologyZones: Array<{
    path: string;
    badge: string;
    tone: 'emerald' | 'amber' | 'cyan' | 'indigo';
    desc: string;
  }>;
  bentoEyebrow: string;
  bentoTitle: string;
  bentoSubtitle: string;
  bento: {
    tui: { tag: string; title: string; desc: string };
    sync: { tag: string; title: string; desc: string };
    agent: { tag: string; title: string; desc: string };
    links: { tag: string; title: string; desc: string };
    views: { tag: string; title: string; desc: string };
    scale: { tag: string; title: string; desc: string };
  };
  dualEyebrow: string;
  dualTitle: string;
  dualSubtitle: string;
  dualHumanTab: string;
  dualAgentTab: string;
  dualHumanSteps: Array<{ step: string; cmd: string; desc: string }>;
  dualAgentSteps: Array<{ step: string; cmd: string; desc: string }>;
  theaterEyebrow: string;
  theaterTitle: string;
  theaterSubtitle: string;
  theaterStatusReady: string;
  theaterStatusPreview: string;
  theaterChapters: Array<{ id: string; title: string; detail: string }>;
  faqEyebrow: string;
  faqTitle: string;
  faqSubtitle: string;
  faqScenariosHeading: string;
  faqScenarios: Array<{ tag: string; title: string; desc: string }>;
  faqItems: Array<{
    tag: string;
    tone: 'emerald' | 'cyan' | 'indigo' | 'amber';
    question: string;
    verdict: string;
    answer: string;
    pills: string[];
  }>;
  finalEyebrow: string;
  finalTitle: string;
  finalSubtitle: string;
  finalDocsBtn: string;
  finalRefBtn: string;
  finalReleaseBtn: string;
}

export const LANDING_COPY: Record<LandingLang, LandingCopy> = {
  en: {
    badge: 'CONTROL TOWER ONLINE · SINGLE GO BINARY · ZERO RUNTIME DEPS',
    heroTitleLead: 'One Control Tower for Every Repo — ',
    heroTitleAccent: 'Built for Humans & Coding Agents.',
    heroSubtitle:
      'In the AI coding era, repos pile up by the dozens—daily momentum stays in 3–5 active projects, and deep work only fits one at a time. Keep the long tail quiet, inspect every repo in milliseconds, preview plans before touching a branch, stream cross-repo Live Grep in a two-pane TUI, and expose deterministic JSON to Claude Code & Codex.',
    primaryCta: 'Get Started',
    secondaryCta: 'Watch Walkthrough',
    githubCta: 'Star on GitHub',
    docsHref: 'guides/getting-started/',
    cliRefHref: 'reference/commands/',
    altLangLabel: '切换到中文官网',
    altLangHref: 'zh-cn/',
    stats: [
      { value: '< 50ms', label: 'Cached Workspace Scan' },
      { value: '2-Pane', label: 'Neovim-Style TUI + Mouse' },
      { value: 'JSON', label: 'Deterministic Agent Protocol' },
      { value: 'repo + dir', label: 'Runtime Link Mapping' },
    ],
    installLabel: 'Quick Install',
    installAliasNote: 'Installs both agent-repos and short alias repos',
    copyLabel: 'Copy',
    copiedLabel: 'Copied!',
    installMethods: [
      {
        id: 'brew',
        label: 'Homebrew',
        note: 'macOS & Linux · installs agent-repos + repos',
        cmd: 'brew install mudssky/tap/agent-repos',
      },
      {
        id: 'shell',
        label: 'Shell',
        note: 'macOS & Linux · SHA-256 verified binary',
        cmd: 'curl -fsSL https://raw.githubusercontent.com/mudssky/agent-repos/main/scripts/install.sh | sh',
      },
      {
        id: 'ps',
        label: 'PowerShell',
        note: 'Windows · SHA-256 verified + repos.cmd',
        cmd: 'irm https://raw.githubusercontent.com/mudssky/agent-repos/main/scripts/install.ps1 | iex',
      },
      {
        id: 'scoop',
        label: 'Scoop',
        note: 'Windows · scoop bucket',
        cmd: 'scoop bucket add mudssky https://github.com/mudssky/scoop-bucket && scoop install mudssky/agent-repos',
      },
    ],
    stageTabs: {
      gif: 'Live TUI Tour',
      grep: 'Live Grep Modal',
      overview: 'Split Control Tower',
    },
    stageCaption: {
      gif: 'Sanitized demo workspace (acme-workspace) — navigation, batch selection, script picker & streaming Live Grep.',
      grep: 'Press Ctrl+f anywhere in the TUI for streaming cross-repo search with syntax-highlighted context preview.',
      overview: 'Folded status groups keep dirty, ahead/behind, missing, deferred, and @runtime repos crystal clear.',
    },
    keyHudHint: 'Hover or click a keycap to inspect',
    keyHints: [
      { key: 'j / k', label: 'Navigate', detail: 'Move across grouped repos & expand/collapse sections with l / h' },
      { key: 'Space', label: 'Batch Select', detail: 'Toggle multi-repo selection for scoped sync, fetch, or scripts' },
      { key: 'Ctrl+f', label: 'Live Grep', detail: 'Telescope-scale streaming search across all or selected repos' },
      { key: 'x / X', label: 'Scripts', detail: 'Fuzzy-find and run package.json / Makefile / custom repo scripts' },
      { key: 'g', label: 'Lazygit', detail: 'Jump straight into lazygit (or custom Git TUI) for the focused repo' },
      { key: 'a', label: 'Actions', detail: 'Open contextual action menu: sync, pull, status, open in $EDITOR' },
    ],
    topologyEyebrow: 'AGENT-ERA MULTI-REPO ARCHITECTURE',
    topologyTitle: 'One root workspace. Panoramic visibility across every repo & agent config.',
    topologySubtitle:
      'In the coding-agent era, apps, shared libs, upstream reference code, and local agent configs belong to one working context — without forcing them into a monolithic Git repo.',
    topologyPillars: [
      {
        tag: 'ROOT AGENT CONFIG · SKILLS · HOOKS',
        title: 'One root rulebook for every Agent session',
        desc: 'Centralize AGENTS.md, workspace skills, and governance hooks at the root so every coding agent starts with full cross-repo context.',
      },
      {
        tag: 'PUBLIC · PRIVATE · FORKS · RUNTIME',
        title: 'Unify open-source, private repos & .agents',
        desc: 'Co-manage public GitHub repos, private self-hosted repos, personal forks, and linked ~/.claude / ~/.agents dirs without mixing boundaries.',
      },
      {
        tag: 'PARALLEL OPS · ZERO SUBMODULE TAX',
        title: 'Fast independent clones, zero pointer pain',
        desc: 'Avoid recursive Git submodule slowdowns, detached HEAD traps, and noisy pointer commits while running parallel scans, scripts & Worktree views.',
      },
    ],
    topologyTreeTitle: 'Recommended Layout · One Root, Full Context',
    topologyTreeBadge: 'agent-repos.yaml + linkTemplates',
    topologyTreeCaption:
      'Share the standard layout across machines via agent-repos.yaml; isolate single-machine path exceptions in git-ignored agent-repos.local.yaml.',
    topologyTreeLines: [
      { path: 'my-workspace/', note: '# Plain Git root (manifest, root skills & workspace hooks)', accent: 'emerald' },
      { path: '├── AGENTS.md', note: '# Unified root Agent config, shared skills & hook policies', accent: 'emerald' },
      { path: '├── agent-repos.yaml', note: '# Shared manifest: public/private repos, groups & linkTemplates', accent: 'cyan' },
      { path: '├── agent-repos.local.yaml', note: '# Git-ignored per-machine path & scanExplicit overrides', accent: 'muted' },
      { path: '├── apps/ & libs/', note: '# Active public & private independent clones (no submodule tax)', accent: 'amber' },
      { path: '├── reference/github/*/*', note: '# Read-only upstream source for agents (lazy · clone --ref)', accent: 'muted' },
      { path: '├── forks/ & archive/', note: '# Personal forks (clone --fork) & folded archived repos', accent: 'muted' },
      { path: '└── live/', note: '# Host-local runtime links (@runtime via linkTemplates)', accent: 'emerald' },
      { path: '    ├── agent-config/*', note: '#   kind: repo → ~/.claude, ~/.codex, ~/.config/opencode', accent: 'emerald' },
      { path: '    └── dot_agents/', note: '#   kind: dir  → ~/.agents (non-Git shared skills & prompts)', accent: 'cyan' },
    ],
    topologyLeftTitle: 'Declarative Control Plane',
    topologyLeftItems: [
      { file: 'agent-repos.yaml', role: 'Shared repo catalog, groups, remotes, tags & linkTemplates' },
      { file: 'agent-repos.local.yaml', role: 'Git-ignored per-machine overrides, scanExplicit & cacheTTL' },
    ],
    topologyEngineTitle: 'agent-repos Engine',
    topologyEnginePills: ['Tiered Concurrency', 'Plan-First Preflight', '2-Tier Scan Cache', 'Streaming Grep'],
    topologyZones: [
      {
        path: 'apps/* · libs/*',
        badge: '3 changes · ↑2 · ↓1',
        tone: 'amber',
        desc: 'Active clones tracked in real time with folded Clean / Attention sections.',
      },
      {
        path: 'reference/github/*',
        badge: 'lazy · scanExplicit',
        tone: 'indigo',
        desc: 'Read-only third-party codebases skipped by default sync & scan until requested.',
      },
      {
        path: 'live/dot_agents · @runtime',
        badge: 'kind: dir & repo',
        tone: 'emerald',
        desc: 'Platform-aware symlinks mapping ~/.claude, ~/.codex, and non-Git ~/.agents dirs.',
      },
      {
        path: '.views/feat-auth/*',
        badge: 'worktree view',
        tone: 'cyan',
        desc: 'Multi-repo Git worktrees created together for cross-service feature branches.',
      },
    ],
    bentoEyebrow: 'CORE CAPABILITIES',
    bentoTitle: 'Engineered for high-velocity multi-repo workflows',
    bentoSubtitle: 'Every command obeys the same contract: fast read-only visibility first, explicit scoped mutations second.',
    bento: {
      tui: {
        tag: 'INTERACTIVE TUI',
        title: 'Neovim-grade two-pane Control Tower',
        desc: 'Navigate 70+ repos with zero lag, inspect live diffs and recent commits in the right pane, click or scroll with full mouse support, and hand off directly to lazygit or $EDITOR.',
      },
      sync: {
        tag: 'PLAN-FIRST SAFETY',
        title: 'Sync cleanly with --skip-blocked',
        desc: 'Fast-forward every clean repo while safely skipping dirty, diverged, or uncloned checkouts — returning actionable options instead of failing halfway.',
      },
      agent: {
        tag: 'CODING AGENTS',
        title: 'Deterministic --json & built-in Skill',
        desc: 'Zero interactive traps. Agents inspect state with plan --json, dry-run before writing, and install official workflows via agent-repos skill install.',
      },
      links: {
        tag: 'RUNTIME LINKS',
        title: 'Map both Git repos & plain dirs (kind: dir)',
        desc: 'Bind ~/.claude, ~/.codex, or plain non-Git directories like ~/.agents into your workspace with linkTemplates — searchable by Live Grep while skipping Git ops.',
      },
      views: {
        tag: 'WORKTREE VIEWS',
        title: 'Coordinated multi-repo feature slices',
        desc: 'Spin up synchronized Git worktrees across API, web, and SDK repos in one command so agents and humans work in parallel without stashing.',
      },
      scale: {
        tag: 'BUILT FOR SCALE',
        title: 'Multi-platform clone & zero-noise selectors',
        desc: 'Clone straight into reference/ or forks/ with clone --ref/--fork, slice scopes via @group, !tag, and --since 30d, and defer heavy repos with scanExplicit + cacheTTL.',
      },
    },
    dualEyebrow: 'DUAL-MODE WORKFLOW',
    dualTitle: 'Built equally for your fingertips and your coding agent',
    dualSubtitle: 'Switch between the keyboard-driven Control Tower TUI and the deterministic JSON loop that powers autonomous agents.',
    dualHumanTab: 'Human · Control Tower TUI',
    dualAgentTab: 'Coding Agent · --json Loop',
    dualHumanSteps: [
      { step: '01', cmd: 'repos tui', desc: 'Open the two-pane Control Tower; Attention repos surface immediately at top.' },
      { step: '02', cmd: 'Ctrl+f  →  token', desc: 'Stream matches across 70+ repos and local runtime dirs in milliseconds.' },
      { step: '03', cmd: 'Space  →  a  →  g', desc: 'Batch-select dirty services, run scoped QA scripts, or jump into lazygit.' },
    ],
    dualAgentSteps: [
      { step: '01', cmd: 'agent-repos plan --json', desc: 'Read-only inspection returning repo states, attention items, and safe plans.' },
      { step: '02', cmd: 'agent-repos sync --skip-blocked --dry-run --json', desc: 'Preflight exact fast-forward targets and classify blocked repos before touching disk.' },
      { step: '03', cmd: 'agent-repos sync --skip-blocked --json', desc: 'Apply cleanly on healthy repos and report structured nextSteps for human review.' },
    ],
    theaterEyebrow: 'INTERACTIVE WALKTHROUGH & VIDEO',
    theaterTitle: 'See the Control Tower in motion',
    theaterSubtitle:
      'Switch between English and Chinese walkthroughs right here. Native narrated bilingual MP4 streams with WebVTT captions plug directly into this theater.',
    theaterStatusReady: 'BILINGUAL MP4 + WEBVTT READY',
    theaterStatusPreview: 'INTERACTIVE TUI CINEMA · NARRATED MP4 SLOT READY',
    theaterChapters: [
      { id: '01', title: 'Folded Control Tower', detail: 'Attention, Clean, Missing, Deferred & @runtime groups' },
      { id: '02', title: 'Multi-Select & Actions', detail: 'Space batch toggle + contextual action modal' },
      { id: '03', title: 'Workspace Script Picker', detail: 'Fuzzy-filter QA & test scripts across every repo' },
      { id: '04', title: 'Streaming Live Grep', detail: 'Sub-second cross-repo search with inline code context' },
    ],
    faqEyebrow: 'WHEN IT CLICKS & ARCHITECTURE BOUNDARIES',
    faqTitle: 'Why a parent workspace — and why it does not pollute Agent context',
    faqSubtitle:
      'Unified visibility for humans and cross-repo agents at the root, with zero forced coupling when you want strict single-repo or Worktree isolation.',
    faqScenariosHeading: 'When agent-repos pays off immediately',
    faqScenarios: [
      {
        tag: 'SOLO · MULTI-REPO',
        title: 'Dozens on disk, focus on a few',
        desc: 'AI makes spinning up apps, CLIs, docs, and tools effortless while daily focus stays in 3–5 active repos — fold the long tail away, hydrate a new machine in one command, and spot dirty or behind repos at a glance.',
      },
      {
        tag: 'CROSS-REPO WORK',
        title: 'Parallel multi-service delivery',
        desc: 'Coordinate API, web, and SDK repos together with synchronized Worktree views instead of juggling stashes and half-switched branches.',
      },
      {
        tag: 'NO SUBMODULE PAIN',
        title: 'Escaping Git submodule drag',
        desc: 'Keep the ergonomic grouped layout of a parent repo without recursive submodule slowdowns, detached HEAD traps, or noisy pointer commits.',
      },
      {
        tag: 'MIXED BOUNDARIES',
        title: 'Public, private, forks & runtime',
        desc: 'Browse open-source repos, private services, read-only reference code, and ~/.claude / ~/.agents in one place while keeping every repo independent.',
      },
    ],
    faqItems: [
      {
        tag: 'AGENT CONTEXT',
        tone: 'emerald',
        question: 'Does putting dozens of repos under one parent root pollute AI Agent context?',
        verdict: 'No.',
        answer:
          'Modern coding agents retrieve files on demand via targeted search rather than loading the entire tree into the prompt. Every child stays an independent Git repo: stay at the root for cross-repo coordination, cd into a single repo for focused edits, or spin up isolated Worktrees via view create — while AGENTS.md, skills, and scanExplicit keep noisy repos out of sight.',
        pills: ['On-demand retrieval', 'Independent Git repos', 'Single-repo sessions', 'Worktree isolation'],
      },
      {
        tag: 'GRANULARITY',
        tone: 'cyan',
        question: 'Do I have to put every repository into one giant mega-workspace?',
        verdict: 'Not at all.',
        answer:
          'Choose the boundary that matches your mental model: create smaller domain workspaces (e.g., core services, frontend apps, or personal tools) or run one unified personal control tower with groups, @tags, and scanExplicit folding archived and reference repos away by default.',
        pills: ['Domain workspaces', 'Or one personal hub', '@group & !tag filters', 'Folded archives'],
      },
      {
        tag: 'VS MONOREPO / SUBMODULE',
        tone: 'indigo',
        question: 'How is this different from a monolithic Monorepo or Git Submodules?',
        verdict: 'Unified orchestration without merging Git history.',
        answer:
          'A Monorepo cannot cleanly mix public repos, private company repos, personal forks, and local ~/.agents configs; Git Submodules add detached HEAD friction and parent pointer-commit churn. agent-repos declares topology in one lightweight YAML over plain Git clones.',
        pills: ['Separate permissions & CI', 'Zero pointer commits', 'Works with existing submodules'],
      },
      {
        tag: 'ADOPTION BAR',
        tone: 'amber',
        question: 'I only work on 2–3 repos today — is this overkill?',
        verdict: 'If plain git already feels effortless, stick with it.',
        answer:
          'agent-repos shines once you cross ~5+ active repos, run multiple agents in parallel, or keep reference codebases and agent configs alongside your code. Because it is a single zero-dependency binary that never rewrites child repo history, you can adopt or drop it at any time.',
        pills: ['Zero lock-in', 'Single Go binary', 'Non-invasive'],
      },
    ],
    finalEyebrow: 'READY FOR TAKEOFF',
    finalTitle: 'Take command of your multi-repo workspace',
    finalSubtitle: 'Install the single Go binary in seconds. Works on existing submodule workspaces immediately — no manifest required to start.',
    finalDocsBtn: 'Read the Docs',
    finalRefBtn: 'CLI Cheat Sheet',
    finalReleaseBtn: 'Download Release',
  },
  zh: {
    badge: '多仓控制塔就绪 · 单一 GO 二进制 · 零运行时依赖',
    heroTitleLead: '人与编程 Agent 共用的',
    heroTitleAccent: '多仓 Git 控制塔',
    heroSubtitle:
      'AI 时代，手里很容易攒出几十个仓库，日常高频推进的不过 3–5 个，而深度思考一次只容得下眼前这一个。把长尾安静折叠在后台，抬头毫秒级洞察全盘状态，先只读预演再安全同步，在 Neovim 风格双栏 TUI 中实时流式跨仓搜代码，同时向 Claude Code / Codex 输出确定性 JSON 协议。',
    primaryCta: '快速开始',
    secondaryCta: '观看交互演示',
    githubCta: 'GitHub 源码',
    docsHref: 'zh-cn/guides/getting-started/',
    cliRefHref: 'zh-cn/reference/commands/',
    altLangLabel: 'Switch to English',
    altLangHref: '',
    stats: [
      { value: '< 50ms', label: '缓存态全工作区扫描' },
      { value: '双栏 TUI', label: '键鼠协同 · 实时预览' },
      { value: 'JSON', label: '确定性 Agent 协议' },
      { value: 'repo + dir', label: '本机运行目录映射' },
    ],
    installLabel: '一行安装',
    installAliasNote: '同时安装 agent-repos 与短命令 repos',
    copyLabel: '复制',
    copiedLabel: '已复制',
    installMethods: [
      {
        id: 'brew',
        label: 'Homebrew',
        note: 'macOS / Linux · 同时安装 agent-repos 与 repos',
        cmd: 'brew install mudssky/tap/agent-repos',
      },
      {
        id: 'shell',
        label: 'Shell 脚本',
        note: 'macOS / Linux · 自动 SHA-256 校验',
        cmd: 'curl -fsSL https://raw.githubusercontent.com/mudssky/agent-repos/main/scripts/install.sh | sh',
      },
      {
        id: 'ps',
        label: 'PowerShell',
        note: 'Windows · 自动校验并附带 repos.cmd',
        cmd: 'irm https://raw.githubusercontent.com/mudssky/agent-repos/main/scripts/install.ps1 | iex',
      },
      {
        id: 'scoop',
        label: 'Scoop',
        note: 'Windows · Scoop 软件源',
        cmd: 'scoop bucket add mudssky https://github.com/mudssky/scoop-bucket && scoop install mudssky/agent-repos',
      },
    ],
    stageTabs: {
      gif: '完整交互动图',
      grep: '跨仓 Live Grep',
      overview: '双栏控制塔',
    },
    stageCaption: {
      gif: '全脱敏虚构工作区（acme-workspace）实录：分组导航、批量勾选、跨仓脚本检索与流式 Live Grep。',
      grep: '任意界面按 Ctrl+f 唤起 Telescope 级跨仓搜索，毫秒级流式返回命中行与上下文代码预览。',
      overview: '折叠分组让待处理、超前/落后、未克隆、延迟参考仓与 @runtime 运行仓一目了然。',
    },
    keyHudHint: '悬停或点击键帽查看说明',
    keyHints: [
      { key: 'j / k', label: '上下浏览', detail: '在状态分组间流畅移动，l / h 展开或折叠分组' },
      { key: 'Space', label: '批量勾选', detail: '多选目标仓库，一键执行限定范围的同步、拉取或脚本' },
      { key: 'Ctrl+f', label: '流式搜代码', detail: 'Telescope 级跨仓 Live Grep，Tab 切换当前仓/已选/全工作区' },
      { key: 'x / X', label: '脚本检索', detail: '模糊检索并执行各仓 package.json / Makefile / 自定义脚本' },
      { key: 'g', label: '直达 Lazygit', detail: '对当前聚焦仓库一键拉起 lazygit（或自定义 Git TUI）' },
      { key: 'a', label: '动作面板', detail: '打开上下文操作菜单：同步、刷新、打开编辑器或进入视图' },
    ],
    topologyEyebrow: 'AGENT 时代的多仓工作区架构',
    topologyTitle: '一个普通 Git 根仓，一览全部仓库与 Agent 配置',
    topologySubtitle:
      '在编程 Agent 时代，业务应用、公共库、第三方参考源码与本机 Agent 配置同属一个工作上下文——无需硬揉成巨型 Monorepo，也告别散落各处的盲区。',
    topologyPillars: [
      {
        tag: '父仓统一配置 · SKILL · HOOK',
        title: '一份根仓规约，全局 Agent 会话共享',
        desc: '在父仓统一维护 AGENTS.md、工作区 Skills 与 Hooks 校验规则，人类与编程 Agent 进门就看清全局上下文。',
      },
      {
        tag: '开源 · 闭源 · FORK · 运行目录',
        title: '一套视图共治开源/私仓与 .agents',
        desc: '把 GitHub 开源仓、自托管闭源仓、个人 Fork 及本机 ~/.claude / ~/.agents 统一纳管，各守独立提交与权限边界。',
      },
      {
        tag: '并行操作 · 告别 SUBMODULE 性能泥潭',
        title: '独立克隆极速并发，无指针噪音',
        desc: '彻底避开 Git Submodule 的递归卡顿、Detached HEAD 与父仓指针提交噪音，跨仓并行巡检/同步/Worktree 同样丝滑。',
      },
    ],
    topologyTreeTitle: '推荐目录布局 · 一个根仓一览全局',
    topologyTreeBadge: 'agent-repos.yaml + linkTemplates',
    topologyTreeCaption:
      '常规跨机路径写进 agent-repos.yaml 随 Git 同步；单机特例（如外接盘目录）留在 .gitignore 忽略的 agent-repos.local.yaml。',
    topologyTreeLines: [
      { path: 'my-workspace/', note: '# 普通 Git 根仓（清单、父仓 Skills 与工作区 Hooks）', accent: 'emerald' },
      { path: '├── AGENTS.md', note: '# 统一的父仓 Agent 规范、共享 Skills 与 Hooks 策略', accent: 'emerald' },
      { path: '├── agent-repos.yaml', note: '# 跨机共享清单：开源/闭源仓、分组、远端与 linkTemplates', accent: 'cyan' },
      { path: '├── agent-repos.local.yaml', note: '# 本机专属覆盖（不入库）：单机路径、scanExplicit 与 cacheTTL', accent: 'muted' },
      { path: '├── apps/ & libs/', note: '# 活跃开源/闭源独立克隆（无 Submodule 性能负担）', accent: 'amber' },
      { path: '├── reference/github/*/*', note: '# 供 Agent 查阅的第三方只读参考源码（lazy · clone --ref）', accent: 'muted' },
      { path: '├── forks/ & archive/', note: '# 个人 Fork（clone --fork）与默认折叠的归档仓库', accent: 'muted' },
      { path: '└── live/', note: '# 本机运行态软链映射（@runtime · linkTemplates）', accent: 'emerald' },
      { path: '    ├── agent-config/*', note: '#   kind: repo → ~/.claude、~/.codex、~/.config/opencode', accent: 'emerald' },
      { path: '    └── dot_agents/', note: '#   kind: dir  → ~/.agents（非 Git 共享 Skills / 提示词）', accent: 'cyan' },
    ],
    topologyLeftTitle: '声明式控制面',
    topologyLeftItems: [
      { file: 'agent-repos.yaml', role: '团队共享的仓库清单、分组、远端别名、标签与 linkTemplates' },
      { file: 'agent-repos.local.yaml', role: '本机专属覆盖（不入库）：路径覆盖、scanExplicit 与 cacheTTL' },
    ],
    topologyEngineTitle: 'agent-repos 核心引擎',
    topologyEnginePills: ['分层并发调度', '只读预演先行', '两级扫描缓存', '流式 Live Grep'],
    topologyZones: [
      {
        path: 'apps/* · libs/*',
        badge: '3 项改动 · ↑2 · ↓1',
        tone: 'amber',
        desc: '活跃开发仓库实时追踪，自动按「待处理 / 干净」折叠展示。',
      },
      {
        path: 'reference/github/*',
        badge: 'lazy · scanExplicit',
        tone: 'indigo',
        desc: '只读第三方参考仓默认跳过扫描与同步，需要时再显式查看。',
      },
      {
        path: 'live/dot_agents · @runtime',
        badge: 'kind: dir & repo',
        tone: 'emerald',
        desc: '跨平台软链模板，把 ~/.claude、~/.codex 及非 Git 的 ~/.agents 映射进工作区。',
      },
      {
        path: '.views/feat-auth/*',
        badge: 'worktree 视图',
        tone: 'cyan',
        desc: '一键跨多个仓库拉起联动 Worktree，人与 Agent 并行开发互不干扰。',
      },
    ],
    bentoEyebrow: '核心能力矩阵',
    bentoTitle: '为高频多仓协作与 Agent 时代打磨',
    bentoSubtitle: '每一条命令都遵守同一铁律：先快速只读看清全局，再按显式范围安全落地。',
    bento: {
      tui: {
        tag: '双栏控制塔 TUI',
        title: 'Neovim 级流畅体验，键鼠双全',
        desc: '70+ 仓库列表零卡顿浏览，右栏实时预览变更文件与最近提交；支持滚轮与点击，按 g 直达 lazygit，按 Ctrl+f 启动流式跨仓搜代码。',
      },
      sync: {
        tag: '安全同步',
        title: '只读预演 + sync --skip-blocked',
        desc: '健康仓库自动快进同步，遇到脏工作区、分叉或未克隆仓库优雅跳过并给出结构化处理选项，绝不中途误伤本地改动。',
      },
      agent: {
        tag: '编程 Agent 友好',
        title: '确定性 --json 契约与内置 Skill',
        desc: '杜绝交互式卡死。Agent 通过 plan --json 感知范围，先 dry-run 再执行，并可通过 agent-repos skill install 一键装配官方工作流。',
      },
      links: {
        tag: '本机运行链接',
        title: '同时映射 Git 仓与普通目录（kind: dir）',
        desc: '通过 linkTemplates 将 ~/.claude、~/.codex 或非 Git 目录 ~/.agents 软链进工作区：Live Grep 可直接检索，Git 同步自动安全跳过。',
      },
      views: {
        tag: '多仓 Worktree 视图',
        title: '跨仓联动特性分支切片',
        desc: '一条 view create 命令同时为后端、前端与 SDK 仓库创建隔离 Worktree，免去反复 stash 与切分支的心智负担。',
      },
      scale: {
        tag: '大工作区零噪音',
        title: '多平台快捷克隆与动态筛选器',
        desc: '支持 clone --ref / --fork 规范归位，配合 @分组、!排除、--since 30d、scanExplicit 与 cacheTTL，百仓工作区依然轻快如飞。',
      },
    },
    dualEyebrow: '人机双模工作流',
    dualTitle: '人类指尖顺滑可控，编程 Agent 稳定确定',
    dualSubtitle: '同一套工作区状态引擎，既服务于终端里的键盘控制塔，也服务于自动化代理的 JSON 闭环。',
    dualHumanTab: '人类视角 · 控制塔 TUI',
    dualAgentTab: 'Agent 视角 · --json 闭环',
    dualHumanSteps: [
      { step: '01', cmd: 'repos tui', desc: '打开双栏控制塔，有改动或分叉的仓库自动置顶在「待处理」分组。' },
      { step: '02', cmd: 'Ctrl+f  →  token', desc: '毫秒级流式检索 70+ 仓库与本机运行目录，实时预览命中代码行。' },
      { step: '03', cmd: 'Space  →  X  →  g', desc: '批量勾选改动服务，跨仓执行 QA 脚本，或一键切进 lazygit 精细提交。' },
    ],
    dualAgentSteps: [
      { step: '01', cmd: 'agent-repos plan --json', desc: '只读探测全工作区状态，返回各仓健康度、阻塞项与可执行安全方案。' },
      { step: '02', cmd: 'agent-repos sync --skip-blocked --dry-run --json', desc: '落盘前预演每个仓库的快进目标，并把脏仓/分叉仓分类为 attention 列表。' },
      { step: '03', cmd: 'agent-repos sync --skip-blocked --json', desc: '安全快进所有健康仓库，同时向人类清晰汇报需要确认的 nextSteps。' },
    ],
    theaterEyebrow: '双语实景演练与宣传片',
    theaterTitle: '沉浸式观看多仓控制塔运转',
    theaterSubtitle: '支持在线无缝切换英文 / 中文解说流，内置 720p 双语 MP4 实录与 WebVTT 字幕轨。',
    theaterStatusReady: '已接入双语 MP4 + WEBVTT 字幕',
    theaterStatusPreview: '双语交互动图剧场 · 支持 MP4 视频与字幕轨',
    theaterChapters: [
      { id: '01', title: '折叠状态控制塔', detail: '待处理、干净、未克隆、延迟与 @runtime 一屏掌握' },
      { id: '02', title: '批量勾选与动作面板', detail: 'Space 多选仓库，a 唤起上下文动作菜单' },
      { id: '03', title: '跨仓脚本检索器', detail: '模糊检索任意仓库的 QA、测试与构建脚本' },
      { id: '04', title: '流式跨仓 Live Grep', detail: '输入即搜，内置高亮上下文预览与编辑器跳转' },
    ],
    faqEyebrow: '适用场景与设计边界',
    faqTitle: '为什么用父仓组织多仓？会不会污染 Agent 上下文？',
    faqSubtitle:
      '在根工作区保留人与跨仓 Agent 的全局视野，同时不牺牲单仓精修与 Worktree 强隔离——统一管理面，按需收缩工作面。',
    faqScenariosHeading: '这 4 种时刻，agent-repos 会立刻派上用场',
    faqScenarios: [
      {
        tag: '长尾几十仓',
        title: '攒了几十个仓，日常只盯 3–5 个',
        desc: 'AI 让起新应用、工具、站点与技能库越来越快，但注意力只够盯住少数活跃仓；平时安静折叠其余长尾，换新机一键拉齐，抬头一眼看清脏状态与落后远端。',
      },
      {
        tag: '跨仓并行交付',
        title: '多服务联调与多 Agent 并行',
        desc: '后端、前端、SDK 分属不同仓库时，一条命令拉起多仓联动 Worktree，彻底告别反复 stash 切分支。',
      },
      {
        tag: '摆脱 SUBMODULE',
        title: '保留聚合便利，去掉指针痛苦',
        desc: '习惯把相关业务仓放进同一个父仓里查看，但受够了 Git Submodule 的递归卡顿、Detached HEAD 与父仓指针噪音。',
      },
      {
        tag: '多边界混管',
        title: '开源、私仓、参考仓与运行配置',
        desc: '把 GitHub 开源仓、公司私仓、第三方只读源码和本机 ~/.claude / ~/.agents 放进同一视图，各自守住独立边界。',
      },
    ],
    faqItems: [
      {
        tag: '上下文边界',
        tone: 'emerald',
        question: '把几十个仓库放进同一个父仓，会不会污染 AI Agent 的上下文？',
        verdict: '不会。',
        answer:
          '现代编程 Agent 依赖按需检索（glob / grep / 定点读文件），并非把整个目录全量塞进 Prompt。所有子仓都保持独立 Git 边界：跨仓联调站父仓，单仓精修直接切进子仓会话，需要强并发隔离时用 view create 开独立 Worktree；配合父仓 AGENTS.md、Skill 约束与 scanExplicit，反而比让 Agent 盲找路径更精准。',
        pills: ['按需检索非全量吞入', '独立 Git 子仓', '单仓随时下沉', 'Worktree 强隔离'],
      },
      {
        tag: '组织粒度',
        tone: 'cyan',
        question: '是不是必须把所有仓库都塞进同一个“大一统”总父仓？',
        verdict: '完全不必。',
        answer:
          '父仓粒度完全由你决定：你可以按业务域或分类建多个中小型父仓（同类仓库聚合在一起，打开 IDE 或终端很顺手），也可以把全部活跃仓统一收进个人总控台，用 groups、@分组和 scanExplicit 把归档仓与参考仓默认折叠隐藏。',
        pills: ['按分类建小父仓', '或全量总控台', '@group / !tag 切片', '归档仓默认折叠'],
      },
      {
        tag: '架构对比',
        tone: 'indigo',
        question: '这和巨型 Monorepo 或 Git Submodule 有什么区别？',
        verdict: '统一编排目录，但不强行合并 Git 历史。',
        answer:
          'Monorepo 很难混装开源仓、私仓、个人 Fork 和非 Git 的 ~/.agents 目录；Submodule 则在仓数上来后带来递归慢、Detached HEAD 和父仓频繁提交指针的问题。agent-repos 只在普通根仓放一份轻量 YAML 清单，子仓全是标准独立克隆。',
        pills: ['独立提交与权限', '无父仓指针噪音', '兼容已有 Submodule'],
      },
      {
        tag: '上手门槛',
        tone: 'amber',
        question: '如果我平时只维护 2–3 个仓库，现在用会不会太重？',
        verdict: '平时只开两三个仓，原生 git 就已经够轻快了。',
        answer:
          '当你开始跨 5 个以上仓库、同时开多个 Agent 干活，或希望把参考源码和本机 Agent 配置纳入统一搜索时，它的收益会立刻放大。单一 Go 二进制零侵入，绝不改写子仓历史，随时启用、随时可退。',
        pills: ['零锁定零侵入', '单一 Go 二进制', '随时可退'],
      },
    ],
    finalEyebrow: '立即起飞',
    finalTitle: '接管你的多仓开发工作区',
    finalSubtitle: '单一 Go 二进制秒级安装；已有 Git Submodule 工作区无需新建任何清单即可直接运行。',
    finalDocsBtn: '阅读完整文档',
    finalRefBtn: 'CLI 命令速查',
    finalReleaseBtn: '下载 Release',
  },
};
