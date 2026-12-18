# Reproducible Simplified Chinese TUI Control Tower demo recording for agent-repos.
# Run from the repository root after generating the sanitized demo workspace:
#   ./scripts/demo-workspace.sh /tmp/agent-repos-demo
#   vhs scripts/tapes/tui-demo-zh.tape

Output "docs/assets/tui-demo-zh.gif"

Set Shell "bash"
Set FontFamily "JetBrains Mono, Noto Sans Mono CJK SC"
Set FontSize 15
Set Width 1280
Set Height 760
Set Padding 14
Set WindowBar Colorful
Set BorderRadius 10
Set Theme "TokyoNight"
Set Framerate 15
Set TypingSpeed 70ms

Hide
Type "export HOME=/tmp/agent-repos-demo/home XDG_STATE_HOME=/tmp/agent-repos-demo/xdg-state XDG_CONFIG_HOME=/tmp/agent-repos-demo/xdg-config AGENT_REPOS_ICONS=unicode AGENT_REPOS_UPDATE_CHECK=0"
Enter
Type "cd /tmp/agent-repos-demo/acme-workspace && clear"
Enter
Type "agent-repos tui --lang zh-CN --theme dark --no-fetch"
Enter
Sleep 1.5s
Show

# 1. Overview on apps/beacon-api (dirty repo with live preview)
Sleep 1.4s
Screenshot "docs/assets/tui-overview-zh.png"

# 2. Browse Attention repos with Neovim j/k navigation
Type "j"
Sleep 0.9s
Type "j"
Sleep 0.9s
Type "j"
Sleep 1.0s

# 3. Multi-select repos (Space) and open centered Action Menu (a)
Space
Sleep 0.4s
Type "k"
Sleep 0.3s
Space
Sleep 0.5s
Type "a"
Sleep 1.6s
Escape
Sleep 0.3s
Escape
Sleep 0.4s

# 4. Workspace-wide Script Picker (X) across .agent-repos.yaml & package.json
Type "X"
Sleep 0.7s
Type "qa"
Sleep 1.2s
Ctrl+j
Sleep 0.6s
Ctrl+j
Sleep 0.8s
Escape
Sleep 0.4s

# 5. Cross-repo streaming Live Grep (Ctrl+f -> Tab All Repos -> search "token")
Ctrl+f
Sleep 0.6s
Tab
Sleep 0.4s
Type "token"
Sleep 1.4s
Screenshot "docs/assets/tui-live-grep-zh.png"
Ctrl+j
Sleep 0.7s
Ctrl+j
Sleep 0.8s
Escape
Sleep 0.4s

# 6. Inspect Runtime @runtime group (both Git repo and v0.12.0 kind:dir link)
Type "G"
Sleep 0.4s
Enter
Sleep 0.6s
Type "j"
Sleep 0.7s
Type "j"
Sleep 1.5s

# 7. Quick keybindings overlay (?)
Type "?"
Sleep 1.3s
Escape
Sleep 0.4s
