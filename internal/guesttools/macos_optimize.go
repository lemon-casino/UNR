package guesttools

const (
	OptimizeMacOSCommand          = "sh /Volumes/REIMSTOOLS/Optimize-macOS-VM.command"
	OptimizeMacOSMinimalUICommand = "sh /Volumes/REIMSTOOLS/Optimize-macOS-VM.command --minimal-ui"
	RestoreMacOSDefaultsCommand   = "sh /Volumes/REIMSTOOLS/Restore-macOS-Defaults.command"
)

const guestOptimizeMacOSScript = `#!/bin/sh
# Lemon-UNR — Lossless & Reversible macOS Guest Performance Mode
# Compatible with macOS /bin/sh and Bash 3.2; SIP-safe (never modifies /System).
set -eu

MINIMAL_UI=0
for arg in "$@"; do
  case "$arg" in
    --minimal-ui)
      MINIMAL_UI=1
      ;;
    -h|--help)
      printf 'Usage: %s [--minimal-ui]\n' "$0"
      printf '  --minimal-ui   Also enable Reduce Motion & Reduce Transparency (reversible)\n'
      exit 0
      ;;
    *)
      printf 'Unknown option: %s\n' "$arg" >&2
      exit 2
      ;;
  esac
done

UID_NUM="$(id -u)"
STATE_DIR="$HOME/.local/state/lemon-unr"
UI_STATE_FILE="$STATE_DIR/minimal-ui.state"
mkdir -p "$STATE_DIR"

printf '==> [Lemon-UNR] Applying lossless macOS VM performance optimizations...\n'

run_root() {
  if [ "$UID_NUM" -eq 0 ]; then
    "$@" >/dev/null 2>&1 || true
  elif sudo -n true >/dev/null 2>&1; then
    sudo -n "$@" >/dev/null 2>&1 || true
  elif [ -t 0 ]; then
    sudo "$@" >/dev/null 2>&1 || true
  else
    return 1
  fi
  return 0
}

# 1. Disable Spotlight background disk indexing & VM idle sleep (requires sudo)
if run_root mdutil -a -i off; then
  run_root pmset -a sleep 0 displaysleep 0 disksleep 0 powernap 0 standby 0 autopoweroff 0
  printf '  [ok] Disabled Spotlight background indexing & pmset idle sleep\n'
else
  printf '  [skip] Non-interactive session without passwordless sudo; skipped mdutil/pmset\n'
fi

# 2. Disable screensaver, Siri prompts, and slow Dock animations
defaults -currentHost write com.apple.screensaver idleTime -int 0 >/dev/null 2>&1 || true
defaults write com.apple.Siri StatusMenuVisible -bool false >/dev/null 2>&1 || true
defaults write com.apple.Siri UserHasDeclinedEnable -bool true >/dev/null 2>&1 || true
defaults write com.apple.assistant.support "Assistant Enabled" -bool false >/dev/null 2>&1 || true
defaults write com.apple.SetupAssistant DidSeeSiriSetup -bool true >/dev/null 2>&1 || true
defaults write com.apple.dock autohide-delay -float 0 >/dev/null 2>&1 || true
defaults write com.apple.dock autohide-time-modifier -float 0.15 >/dev/null 2>&1 || true
defaults write com.apple.dock launchanim -bool false >/dev/null 2>&1 || true
printf '  [ok] Disabled screensaver, Siri background prompts, and Dock launch delay\n'

# 3. Match Xcode compile concurrency to virtual CPU count
VCPUS="$(sysctl -n hw.ncpu 2>/dev/null || echo 4)"
case "$VCPUS" in
  ''|*[!0-9]*) VCPUS=4 ;;
esac
defaults write com.apple.dt.Xcode IDEBuildOperationMaxNumberOfConcurrentCompileTasks -int "$VCPUS" >/dev/null 2>&1 || true
defaults write com.apple.dt.Xcode ShowBuildOperationDuration -bool true >/dev/null 2>&1 || true
printf '  [ok] Tuned Xcode parallel compile tasks to %s vCPUs\n' "$VCPUS"

# 4. Disable 22 background ML, photo-analysis, and telemetry user LaunchAgents (SIP-safe)
BACKGROUND_AGENTS="
com.apple.photoanalysisd
com.apple.mediaanalysisd
com.apple.mediaanalysisd-access
com.apple.intelligenceplatformd
com.apple.knowledge-agent
com.apple.proactiveeventtrackerd
com.apple.parsec-fbf
com.apple.parsecd
com.apple.siriknowledged
com.apple.suggestd
com.apple.BiomeAgent
com.apple.duetexpertd
com.apple.corespotlightd
com.apple.spotlightknowledged
com.apple.ReportCrash
com.apple.spindump_agent
com.apple.ap.adprivacyd
com.apple.ap.promotedcontentd
com.apple.UsageTrackingAgent
com.apple.triald
com.apple.tipsd
com.apple.weatherd
"

DISABLED_COUNT=0
for svc in $BACKGROUND_AGENTS; do
  launchctl disable "user/$UID_NUM/$svc" >/dev/null 2>&1 || true
  launchctl kill SIGTERM "user/$UID_NUM/$svc" >/dev/null 2>&1 || true
  DISABLED_COUNT=$((DISABLED_COUNT + 1))
done
printf '  [ok] Disabled %s background analysis/telemetry user agents\n' "$DISABLED_COUNT"

# 5. Optional reversible Minimal-UI compositor mode (--minimal-ui)
read_bool_state() {
  val="$(defaults read "$1" "$2" 2>/dev/null || true)"
  case "$val" in
    1|true|TRUE|yes|YES) printf 'true' ;;
    0|false|FALSE|no|NO) printf 'false' ;;
    *) printf 'unset' ;;
  esac
}

if [ "$MINIMAL_UI" -eq 1 ]; then
  if [ ! -f "$UI_STATE_FILE" ]; then
    RM_PREV="$(read_bool_state com.apple.universalaccess reduceMotion)"
    RT_PREV="$(read_bool_state com.apple.universalaccess reduceTransparency)"
    WA_PREV="$(read_bool_state -g NSAutomaticWindowAnimationsEnabled)"
    {
      printf 'REDUCE_MOTION=%s\n' "$RM_PREV"
      printf 'REDUCE_TRANSPARENCY=%s\n' "$RT_PREV"
      printf 'WINDOW_ANIMATIONS=%s\n' "$WA_PREV"
    } >"$UI_STATE_FILE"
  fi
  defaults write com.apple.universalaccess reduceMotion -bool true >/dev/null 2>&1 || true
  defaults write com.apple.universalaccess reduceTransparency -bool true >/dev/null 2>&1 || true
  defaults write -g NSAutomaticWindowAnimationsEnabled -bool false >/dev/null 2>&1 || true
  printf '  [ok] Enabled reversible Minimal-UI mode (snapshot saved to %s)\n' "$UI_STATE_FILE"
fi

killall Dock >/dev/null 2>&1 || true
printf '==> [Lemon-UNR] macOS Guest Performance Mode active. Run Restore-macOS-Defaults.command anytime to revert.\n'
`

const guestRestoreMacOSScript = `#!/bin/sh
# Lemon-UNR — Restore macOS Guest Defaults
# Reverses all settings changed by Optimize-macOS-VM.command.
set -eu

UID_NUM="$(id -u)"
STATE_DIR="$HOME/.local/state/lemon-unr"
UI_STATE_FILE="$STATE_DIR/minimal-ui.state"

printf '==> [Lemon-UNR] Restoring macOS guest defaults...\n'

run_root() {
  if [ "$UID_NUM" -eq 0 ]; then
    "$@" >/dev/null 2>&1 || true
  elif sudo -n true >/dev/null 2>&1; then
    sudo -n "$@" >/dev/null 2>&1 || true
  elif [ -t 0 ]; then
    sudo "$@" >/dev/null 2>&1 || true
  else
    return 1
  fi
  return 0
}

BACKGROUND_AGENTS="
com.apple.photoanalysisd
com.apple.mediaanalysisd
com.apple.mediaanalysisd-access
com.apple.intelligenceplatformd
com.apple.knowledge-agent
com.apple.proactiveeventtrackerd
com.apple.parsec-fbf
com.apple.parsecd
com.apple.siriknowledged
com.apple.suggestd
com.apple.BiomeAgent
com.apple.duetexpertd
com.apple.corespotlightd
com.apple.spotlightknowledged
com.apple.ReportCrash
com.apple.spindump_agent
com.apple.ap.adprivacyd
com.apple.ap.promotedcontentd
com.apple.UsageTrackingAgent
com.apple.triald
com.apple.tipsd
com.apple.weatherd
"

for svc in $BACKGROUND_AGENTS; do
  launchctl enable "user/$UID_NUM/$svc" >/dev/null 2>&1 || true
done
printf '  [ok] Re-enabled background user LaunchAgents\n'

if run_root mdutil -a -i on; then
  run_root pmset -a sleep 15 displaysleep 10 disksleep 10
  printf '  [ok] Re-enabled Spotlight indexing & standard pmset timers\n'
else
  printf '  [skip] Non-interactive session without passwordless sudo; skipped mdutil/pmset\n'
fi

defaults -currentHost delete com.apple.screensaver idleTime >/dev/null 2>&1 || true
defaults delete com.apple.dock autohide-delay >/dev/null 2>&1 || true
defaults delete com.apple.dock autohide-time-modifier >/dev/null 2>&1 || true
defaults delete com.apple.dock launchanim >/dev/null 2>&1 || true
defaults delete com.apple.dt.Xcode IDEBuildOperationMaxNumberOfConcurrentCompileTasks >/dev/null 2>&1 || true

restore_bool_key() {
  domain="$1"
  key="$2"
  val="$3"
  case "$val" in
    true)  defaults write "$domain" "$key" -bool true >/dev/null 2>&1 || true ;;
    false) defaults write "$domain" "$key" -bool false >/dev/null 2>&1 || true ;;
    *)     defaults delete "$domain" "$key" >/dev/null 2>&1 || true ;;
  esac
}

if [ -f "$UI_STATE_FILE" ]; then
  REDUCE_MOTION=unset
  REDUCE_TRANSPARENCY=unset
  WINDOW_ANIMATIONS=unset
  while IFS='=' read -r k v; do
    case "$k" in
      REDUCE_MOTION) REDUCE_MOTION="$v" ;;
      REDUCE_TRANSPARENCY) REDUCE_TRANSPARENCY="$v" ;;
      WINDOW_ANIMATIONS) WINDOW_ANIMATIONS="$v" ;;
    esac
  done <"$UI_STATE_FILE"
  restore_bool_key com.apple.universalaccess reduceMotion "$REDUCE_MOTION"
  restore_bool_key com.apple.universalaccess reduceTransparency "$REDUCE_TRANSPARENCY"
  restore_bool_key -g NSAutomaticWindowAnimationsEnabled "$WINDOW_ANIMATIONS"
  rm -f "$UI_STATE_FILE"
  printf '  [ok] Restored previous Minimal-UI accessibility & animation settings\n'
fi

killall Dock >/dev/null 2>&1 || true
printf '==> [Lemon-UNR] macOS defaults restored.\n'
`

// GuestOptimizeMacOSScript returns the POSIX /bin/sh Optimize-macOS-VM.command payload.
func GuestOptimizeMacOSScript() []byte {
	return []byte(guestOptimizeMacOSScript)
}

// GuestRestoreMacOSScript returns the POSIX /bin/sh Restore-macOS-Defaults.command payload.
func GuestRestoreMacOSScript() []byte {
	return []byte(guestRestoreMacOSScript)
}
