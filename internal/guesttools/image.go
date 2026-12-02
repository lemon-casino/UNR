package guesttools

import (
	"bytes"
	_ "embed"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/lemon-casino/UNR/internal/installer"
)

func shellSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

const (
	ToolsVolumeName = "REIMSTOOLS"
	InstallCommand  = "sh /Volumes/REIMSTOOLS/Install-Reims-Tools.command"
)

//go:embed file_sync.sh
var guestFileSync string

//go:embed dns-proxy.pl
var guestDNSProxy []byte

//go:embed Apply-Host-DNS.command
var guestApplyHostDNS []byte

//go:embed Disable-Host-DNS.command
var guestDisableHostDNS []byte

// BuildToolsDiskImage creates a small read-only HFS+ disk image ("REIMSTOOLS")
// containing the per-VM Bearer token config, the POSIX guest agent script
// (text + PNG image clipboard with long-poll, WebDAV live mount with fallback
// sync, caffeinate prevent-sleep daemon, optional host proxy shell sync,
// bidirectional drag-and-drop, timezone sync, and Host DNS status), plus
// install/uninstall/pmset/DNS/timezone scripts.
func BuildToolsDiskImage(outPath string, cfg VMConfig) error {
	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		return err
	}
	confBytes := []byte(fmt.Sprintf("REIMS_HOST_URL='http://10.0.2.2:%d'\nREIMS_HOST_PORT='%d'\nREIMS_TOKEN=%s\nREIMS_VM=%s\n",
		cfg.Port, cfg.Port, shellSingleQuote(cfg.Token), shellSingleQuote(cfg.VMName)))
	agentBytes := GuestAgentScript()
	installBytes := GuestInstallScript()
	uninstallBytes := GuestUninstallScript()
	pmsetBytes := GuestPmsetScript()

	files := []installer.HFSFile{
		{
			Name: "config",
			Mode: 0o100600,
			Size: int64(len(confBytes)),
			Open: func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(confBytes)), nil },
		},
		{
			Name: "guest-tools.sh",
			Mode: 0o100755,
			Size: int64(len(agentBytes)),
			Open: func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(agentBytes)), nil },
		},
		{
			Name: "Install-Reims-Tools.command",
			Mode: 0o100755,
			Size: int64(len(installBytes)),
			Open: func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(installBytes)), nil },
		},
		{
			Name: "Uninstall-Reims-Tools.command",
			Mode: 0o100755,
			Size: int64(len(uninstallBytes)),
			Open: func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(uninstallBytes)), nil },
		},
		{
			Name: "Apply-Prevent-Sleep-pmset.command",
			Mode: 0o100755,
			Size: int64(len(pmsetBytes)),
			Open: func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(pmsetBytes)), nil },
		},
		{
			Name: "set-timezone.sh",
			Mode: 0o100755,
			Size: int64(len(guestTimezoneHelper)),
			Open: func() (io.ReadCloser, error) { return io.NopCloser(strings.NewReader(guestTimezoneHelper)), nil },
		},
		{
			Name: "Apply-Timezone.command",
			Mode: 0o100755,
			Size: int64(len(guestApplyTimezone)),
			Open: func() (io.ReadCloser, error) { return io.NopCloser(strings.NewReader(guestApplyTimezone)), nil },
		},
	}
	for _, script := range []struct {
		name string
		data []byte
	}{
		{"dns-proxy.pl", guestDNSProxy},
		{"Apply-Host-DNS.command", guestApplyHostDNS},
		{"Disable-Host-DNS.command", guestDisableHostDNS},
	} {
		// The Windows checkout may have CRLF line endings.
		data := bytes.ReplaceAll(script.data, []byte("\r\n"), []byte("\n"))
		files = append(files, installer.HFSFile{
			Name: script.name,
			Mode: 0o100755,
			Size: int64(len(data)),
			Open: func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(data)), nil },
		})
	}
	return installer.BuildHFSPlusDiskImage(outPath, ToolsVolumeName, files)
}

// GuestAgentScript returns the Guest Tools 12 stock-macOS POSIX shell daemon
// (no Xcode or Python required):
//   - Two-way UTF-8 text + PNG screenshot clipboard with server long-polling
//   - Zero-duplication WebDAV shared folder mount (~/Desktop/ReimsShare) with automatic sync fallback
//   - Host-controlled read-only Windows fixed-drive mounts with automatic unmount
//   - Host-controlled custom shared folder mounts
//   - Host-controlled optional shell proxy env sync (one-click enable/clear)
//   - Bidirectional file & folder drag-and-drop (Windows <-> macOS Desktop)
//   - Live host-controlled prevent-sleep guard via `caffeinate -dims` (no sudo required)
//   - Timezone sync and Host DNS status reporting
func GuestAgentScript() []byte {
	return []byte(`#!/bin/sh
# Reims Guest Tools 12: clipboard, WebDAV shares, Windows drives, proxy sync, bidirectional DnD, prevent-sleep, timezone sync, Host DNS.
set -u

# Force UTF-8 for macOS pbpaste/pbcopy under launchd (otherwise Simplified
# Chinese macOS defaults __CF_USER_TEXT_ENCODING to GB18030/GBK, causing
# mojibake when decoded as UTF-8 on Windows).
export LANG="en_US.UTF-8"
export LC_ALL="en_US.UTF-8"
export __CF_USER_TEXT_ENCODING="0x$(printf '%X' "$(id -u)"):0x08000100:0x08000100"

APP_DIR="$HOME/Library/Application Support/ReimsGuestTools"
CONF="$APP_DIR/config"
SHARE_SYNC="$HOME/ReimsShare"
SHARE_MOUNT="$HOME/ReimsShareMount"
DRIVE_MOUNT_ROOT="$HOME/ReimsWindowsDrives"
FOLDER_MOUNT_ROOT="$HOME/ReimsSharedFolders"
FOLDER_MODE_DIR="$APP_DIR/folder_modes"
FOLDER_DESKTOP_LINK="$HOME/Desktop/ReimsSharedFolders"
DESKTOP_LINK="$HOME/Desktop/ReimsShare"
TMP_DIR="$APP_DIR/tmp"
INJECT_LOCK="$TMP_DIR/injecting"
mkdir -p "$APP_DIR" "$SHARE_SYNC" "$SHARE_MOUNT" "$DRIVE_MOUNT_ROOT" "$TMP_DIR"
rm -f "$INJECT_LOCK" 2>/dev/null || true

CAFFEINATE_PID=""
TEXT_INPUT_PID=""
DND_INBOX_PID=""
DND_OUT_PID=""
` + guestTimezoneAgent + guestTimezoneConfig + `

cleanup() {
    if [ -n "$CAFFEINATE_PID" ]; then
        kill "$CAFFEINATE_PID" 2>/dev/null || true
    fi
    if [ -n "$TEXT_INPUT_PID" ]; then
        kill "$TEXT_INPUT_PID" 2>/dev/null || true
    fi
    if [ -n "$DND_INBOX_PID" ]; then
        kill "$DND_INBOX_PID" 2>/dev/null || true
    fi
    if [ -n "$DND_OUT_PID" ]; then
        kill "$DND_OUT_PID" 2>/dev/null || true
    fi
    rm -f "$INJECT_LOCK" 2>/dev/null || true
}
trap cleanup EXIT INT TERM

` + guestIdentityHelpers + `

load_conf() {
    if [ -f "/Volumes/REIMSTOOLS/config" ] &&
        { [ ! -f "$CONF" ] || same_guest_identity "$CONF" "/Volumes/REIMSTOOLS/config"; }; then
        cp "/Volumes/REIMSTOOLS/config" "$CONF" 2>/dev/null || true
        chmod 600 "$CONF" 2>/dev/null || true
    fi
    if [ -f "$CONF" ]; then
        # shellcheck disable=SC1090
        . "$CONF"
    fi
}

REIMS_HOST_URL=""
REIMS_HOST_PORT=""
REIMS_TOKEN=""
REIMS_VM=""
load_conf

` + guestURLencode + `

hash_file() {
    shasum -a 256 "$1" 2>/dev/null | awk '{print $1}'
}

hash_png_file() {
    # Matches server payloadHash(ClipPNG): sha256("png:" + bytes)
    { printf 'png:'; cat "$1"; } | shasum -a 256 2>/dev/null | awk '{print $1}'
}

update_desktop_link() {
    target="$1"
    if [ -L "$DESKTOP_LINK" ]; then
        cur=$(readlink "$DESKTOP_LINK" 2>/dev/null || true)
        [ "$cur" = "$target" ] && return 0
        rm -f "$DESKTOP_LINK" 2>/dev/null || true
    elif [ -e "$DESKTOP_LINK" ]; then
        return 0
    fi
    ln -s "$target" "$DESKTOP_LINK" 2>/dev/null || true
}

mount_mode="sync"

ensure_webdav_mount() {
    [ -n "$REIMS_HOST_URL" ] && [ -n "$REIMS_TOKEN" ] && [ -n "$REIMS_VM" ] || return 0
    if is_reims_dav_mounted "$SHARE_MOUNT" "/dav/$(urlencode "$REIMS_VM")/"; then
        mount_mode="webdav"
        update_desktop_link "$SHARE_MOUNT"
        return 0
    fi
    if is_drive_mounted "$SHARE_MOUNT" || ! command -v mount_webdav >/dev/null 2>&1; then
        mount_mode="sync"
        update_desktop_link "$SHARE_SYNC"
        return 0
    fi
    host_addr=${REIMS_HOST_URL#http://}
    host_addr=${host_addr#https://}
    host_addr=${host_addr%/}
    dav_url="http://reims:${REIMS_TOKEN}@${host_addr}/dav/$(urlencode "$REIMS_VM")/"
    mkdir -p "$SHARE_MOUNT"
    if mount_webdav -v "ReimsShare" "$dav_url" "$SHARE_MOUNT" >/dev/null 2>&1 || \
       mount_webdav "$dav_url" "$SHARE_MOUNT" >/dev/null 2>&1; then
        mount_mode="webdav"
        update_desktop_link "$SHARE_MOUNT"
    else
        mount_mode="sync"
        update_desktop_link "$SHARE_SYNC"
    fi
}

sleep_active="false"
drive_mount_failures=""
previous_desired_drives=""
previous_proxy_url="__unset__"

` + folderMountHelpers + proxyShellHelpers + dndShellHelpers + `

mount_authenticated_webdav() (
    token_length=$(LC_ALL=C printf '%s' "$REIMS_TOKEN" | wc -c | tr -d '[:space:]')
    if [ "$token_length" -eq 0 ] || [ "$token_length" -gt 255 ]; then
        printf 'Invalid WebDAV credential length\n' >&2
        return 1
    fi
    # Use the credential descriptor accepted by Apple's WebDAV NetFS helper.
    # Each field has a 32-bit big-endian length: user, password, proxy
    # user, proxy password, then TLS properties. The descriptor must be seekable;
    # opening fd 3 read-only and writing via fd 4 keeps fd 3 positioned at offset 0.
    auth_file=$(mktemp "$TMP_DIR/webdav-auth.XXXXXX") || return 1
    trap 'rm -f "$auth_file"' EXIT
    {
        rm -f "$auth_file" || return 1
        printf '\000\000\000\005reims' >&4 || return 1
        printf '\000\000\000%b%s' "\\0$(printf '%03o' "$token_length")" "$REIMS_TOKEN" >&4 || return 1
        printf '\000\000\000\000\000\000\000\000\000\000\000\000' >&4 || return 1
        exec 4>&-
        exec mount_webdav -a 3 -S "$@"
    } 3<"$auth_file" 4>"$auth_file"
)

mount_drive_readonly() (
    drive="$1"
    target="$2"
    if [ -z "$REIMS_VM" ]; then
        printf 'Missing VM name for WebDAV drive mount\n' >&2
        return 1
    fi
    if [ -L "$DRIVE_MOUNT_ROOT" ]; then
        printf 'Drive mount root is a symbolic link: %s\n' "$DRIVE_MOUNT_ROOT" >&2
        return 1
    fi
    if [ -L "$target" ]; then
        printf 'Mount point is a symbolic link: %s\n' "$target" >&2
        return 1
    fi
    mkdir -p "$target" || return 1
    dav_url="${REIMS_HOST_URL%/}/dav/$(urlencode "$REIMS_VM")/drives/$drive/"
    mount_authenticated_webdav -o rdonly -v "Windows $drive" "$dav_url" "$target"
)

mount_drive() {
    letter="$1"
    mount_point="$DRIVE_MOUNT_ROOT/$letter"
    case "$(drive_mount_type "$mount_point")" in
        webdav)
            is_reims_dav_mounted "$mount_point" "/dav/$(urlencode "$REIMS_VM")/drives/$letter/" || return 0
            ;;
        "")
            if [ -d "$mount_point" ] && [ ! -L "$mount_point" ]; then
                drive_contents=$(ls -A "$mount_point") || return 0
                [ -z "$drive_contents" ] || return 0
            fi
            mount_output=$(mount_drive_readonly "$letter" "$mount_point" 2>&1) || {
                mount_status=$?
                case "$drive_mount_failures" in
                    *"$letter"*) ;;
                    *)
                        printf 'Windows drive %s: mount failed (exit %s)\n' "$letter" "$mount_status" >&2
                        [ -z "$mount_output" ] || printf '%s\n' "$mount_output" >&2
                        drive_mount_failures="$drive_mount_failures$letter"
                        ;;
                esac
                return 0
            }
            ;;
        *) return 0 ;;
    esac
    case "$drive_mount_failures" in
        *"$letter"*) drive_mount_failures=$(printf '%s' "$drive_mount_failures" | tr -d "$letter") ;;
    esac
    link="$HOME/Desktop/Windows $letter"
    if [ ! -L "$link" ] && [ ! -e "$link" ]; then
        ln -s "$mount_point" "$link" 2>/dev/null || true
    fi
}

sync_drive_mounts() {
    cfg_json="$1"
    desired=$(printf '%s\n' "$cfg_json" | \
        sed -n 's/.*"shared_drives"[[:space:]]*:[[:space:]]*\[\([^]]*\)\].*/\1/p' | \
        tr ',' '\n' | sed -n 's/^[[:space:]]*"\([A-Z]\)"[[:space:]]*$/\1/p' | tr '\n' ' ')
    if [ "$desired" != "$previous_desired_drives" ]; then
        previous_desired_drives="$desired"
        drive_mount_failures=""
    fi
    unmount_unused_drives "$desired"
    for letter in $desired; do
        mount_drive "$letter"
    done
}

mount_shared_folder() {
    folder_point="$FOLDER_MOUNT_ROOT/$1"
    folder_state="$FOLDER_MODE_DIR/$1"
    [ ! -L "$FOLDER_MOUNT_ROOT" ] && [ ! -L "$folder_point" ] || return 0
    folder_mode=$(cat "$folder_state" 2>/dev/null || true)
    folder_keep=""
    case "$folder_mode" in *'|keep') folder_keep='|keep' ;; esac
    folder_route="/dav-folders/$(urlencode "$REIMS_VM")/$1/"
    if is_drive_mounted "$folder_point"; then
        is_reims_dav_mounted "$folder_point" "$folder_route" || return 0
        [ "$folder_mode" = "$2|$3$folder_keep" ] && return 0
        unmount_shared_folder "$folder_point" || return 0
    elif [ -d "$folder_point" ] && [ ! -f "$folder_state" ]; then
        folder_keep='|keep'
    fi
    if [ -d "$folder_point" ]; then
        folder_contents=$(ls -A "$folder_point") || return 0
        [ -z "$folder_contents" ] || return 0
    fi
    command -v mount_webdav >/dev/null 2>&1 || return 0
    folder_url="${REIMS_HOST_URL%/}$folder_route"
    mkdir -p "$FOLDER_MODE_DIR" || return 0
    if [ ! -d "$FOLDER_MOUNT_ROOT" ]; then
        mkdir "$FOLDER_MOUNT_ROOT" || return 0
        : > "$FOLDER_MODE_DIR/.mount_root" || return 0
    fi
    folder_created=0
    if [ ! -d "$folder_point" ]; then
        mkdir "$folder_point" || return 0
        folder_created=1
    fi
    if {
        if [ "$2" = ro ]; then
            mount_authenticated_webdav -o rdonly -v "$4" "$folder_url" "$folder_point"
        else
            mount_authenticated_webdav -v "$4" "$folder_url" "$folder_point"
        fi
    } >/dev/null 2>&1; then
        printf '%s|%s%s\n' "$2" "$3" "$folder_keep" > "$folder_state"
    elif [ "$folder_created" = 1 ]; then
        rmdir "$folder_point" 2>/dev/null || true
    fi
}

sync_folder_mounts() {
    [ ! -L "$FOLDER_MOUNT_ROOT" ] || return 0
    if [ "$1" = 0 ] && ! has_folder_mounts && ! owns_folder_link; then
        for folder_state in "$FOLDER_MODE_DIR"/*; do
            [ ! -f "$folder_state" ] || break
        done
        [ -f "$folder_state" ] || return 0
    fi
    folders_response=$(curl -sS --max-time 8 -H "Authorization: Bearer $REIMS_TOKEN" \
        -w '\n%{http_code}' "$REIMS_HOST_URL/v1/folders") || return 0
    folders_newline='
'
    [ "${folders_response##*"$folders_newline"}" = 200 ] || return 0
    folders_desired=""
    while IFS='|' read -r id mode gen name; do
        case "$id" in
            ""|[!a-z0-9]*|*[!a-z0-9_-]*) continue ;;
        esac
        case "$mode" in
            ro|rw) ;;
            *) continue ;;
        esac
        folders_desired="$folders_desired $id"
        mount_shared_folder "$id" "$mode" "$gen" "$name"
    done <<EOF
${folders_response%"$folders_newline"*}
EOF
    for folder_point in "$FOLDER_MOUNT_ROOT"/*; do
        [ -d "$folder_point" ] && [ ! -L "$folder_point" ] || continue
        folder_id=${folder_point##*/}
        case " $folders_desired " in
            *" $folder_id "*) ;;
            *)
                if owns_folder_mount_point "$folder_point" && unmount_folder_point "$folder_point"; then
                    rm -f "$FOLDER_MODE_DIR/$folder_id"
                fi
                ;;
        esac
    done
    for folder_state in "$FOLDER_MODE_DIR"/*; do
        [ -f "$folder_state" ] || continue
        folder_id=${folder_state##*/}
        case " $folders_desired " in
            *" $folder_id "*) ;;
            *)
                if ! is_drive_mounted "$FOLDER_MOUNT_ROOT/$folder_id"; then
                    rm -f "$folder_state"
                fi
                ;;
        esac
    done
    if has_folder_mounts; then
        if [ ! -e "$FOLDER_DESKTOP_LINK" ] && [ ! -L "$FOLDER_DESKTOP_LINK" ]; then
            ln -s "$FOLDER_MOUNT_ROOT" "$FOLDER_DESKTOP_LINK" 2>/dev/null || true
        fi
    elif owns_folder_link; then
        rm -f "$FOLDER_DESKTOP_LINK"
    fi
}

apply_host_config() {
    [ -n "$REIMS_HOST_URL" ] && [ -n "$REIMS_TOKEN" ] || return 0
    cfg_json=$(curl -fsS -m 3 -H "Authorization: Bearer $REIMS_TOKEN" "$REIMS_HOST_URL/v1/config" 2>/dev/null || true)
    [ -n "$cfg_json" ] || return 0
    sync_drive_mounts "$cfg_json"
    folders_count=$(printf '%s\n' "$cfg_json" | sed -n 's/.*"shared_folders_count"[[:space:]]*:[[:space:]]*\([0-9][0-9]*\).*/\1/p')
    sync_folder_mounts "${folders_count:-0}"
    sync_proxy_config "$cfg_json"
    sync_timezone "$cfg_json"
    if printf '%s' "$cfg_json" | grep -q '"clipboard_enabled"[[:space:]]*:[[:space:]]*false'; then
        clip_enabled="0"
    else
        clip_enabled="1"
    fi
    if printf '%s' "$cfg_json" | grep -q '"prevent_sleep"[[:space:]]*:[[:space:]]*true'; then
        if [ -z "$CAFFEINATE_PID" ] || ! kill -0 "$CAFFEINATE_PID" 2>/dev/null; then
            if command -v caffeinate >/dev/null 2>&1; then
                caffeinate -dims >/dev/null 2>&1 &
                CAFFEINATE_PID=$!
            fi
        fi
        if [ -n "$CAFFEINATE_PID" ] && kill -0 "$CAFFEINATE_PID" 2>/dev/null; then
            sleep_active="true"
        else
            sleep_active="false"
        fi
    else
        if [ -n "$CAFFEINATE_PID" ]; then
            kill "$CAFFEINATE_PID" 2>/dev/null || true
            CAFFEINATE_PID=""
        fi
        sleep_active="false"
    fi
}

report_status() {
    [ -n "$REIMS_HOST_URL" ] && [ -n "$REIMS_TOKEN" ] || return 0
    host_dns_active=false
    host_dns_config_stale=false
    dns_plist=/Library/LaunchDaemons/com.lemonunr.dns-proxy.plist
    if [ -f "$dns_plist" ]; then
        if launchctl print system/com.lemonunr.dns-proxy 2>/dev/null | grep -q 'state = running'; then
            host_dns_active=true
        fi
        dns_port=$(/usr/libexec/PlistBuddy -c 'Print :EnvironmentVariables:REIMS_HOST_PORT' "$dns_plist" 2>/dev/null || true)
        dns_token_sha=$(/usr/libexec/PlistBuddy -c 'Print :EnvironmentVariables:REIMS_TOKEN_SHA256' "$dns_plist" 2>/dev/null || true)
        cur_token_sha=$(printf '%s' "$REIMS_TOKEN" | /usr/bin/shasum -a 256 2>/dev/null | awk '{print $1}' || true)
        if [ "$host_dns_active" != true ] || [ "$dns_port" != "$REIMS_HOST_PORT" ] || [ "$dns_token_sha" != "$cur_token_sha" ]; then
            host_dns_config_stale=true
        fi
    fi
    timezone_applied=$(current_timezone)
    curl -fsS -m "${1:-3}" -X POST \
        -H "Authorization: Bearer $REIMS_TOKEN" \
        -H "Content-Type: application/json" \
        -d "{\"mount_mode\":\"$mount_mode\",\"sleep_active\":$sleep_active,\"agent_version\":` + strconv.Itoa(CurrentAgentVersion) + `,\"timezone_applied\":\"$timezone_applied\",\"timezone_helper_ready\":$timezone_helper_ready,\"timezone_error\":\"$timezone_error\",\"host_dns_active\":$host_dns_active,\"host_dns_config_stale\":$host_dns_config_stale}" \
        "$REIMS_HOST_URL/v1/status" >/dev/null 2>&1 || true
}

read_local_clipboard() {
    out_file="$1"
    cinfo=$(osascript -e 'clipboard info' 2>/dev/null || true)
    case "$cinfo" in
        *utf8*|*"Unicode text"*|*string*)
            if pbpaste >"$out_file" 2>/dev/null && [ -s "$out_file" ]; then
                echo "text"
                return 0
            fi
            ;;
    esac
    case "$cinfo" in
        *PNGf*)
            rm -f "$out_file"
            if osascript -e "set fp to open for access POSIX file \"$out_file\" with write permission" \
                         -e "set eof fp to 0" \
                         -e "write (the clipboard as «class PNGf») to fp" \
                         -e "close access fp" >/dev/null 2>&1 && [ -s "$out_file" ]; then
                echo "png"
                return 0
            fi
            ;;
    esac
    case "$cinfo" in
        *TIFF*)
            tiff_tmp="$TMP_DIR/clip_in.tiff"
            rm -f "$tiff_tmp" "$out_file"
            if osascript -e "set fp to open for access POSIX file \"$tiff_tmp\" with write permission" \
                         -e "set eof fp to 0" \
                         -e "write (the clipboard as TIFF picture) to fp" \
                         -e "close access fp" >/dev/null 2>&1 && [ -s "$tiff_tmp" ] &&
               sips -s format png "$tiff_tmp" --out "$out_file" >/dev/null 2>&1 && [ -s "$out_file" ]; then
                rm -f "$tiff_tmp"
                echo "png"
                return 0
            fi
            rm -f "$tiff_tmp"
            ;;
    esac
    case "$cinfo" in
        *PNGf*|*TIFF*)
            echo "empty"
            ;;
        *)
            pbpaste >"$out_file" 2>/dev/null || : >"$out_file"
            echo "text"
            ;;
    esac
}

write_local_png() {
    osascript -e "set the clipboard to (read (POSIX file \"$1\") as «class PNGf»)" >/dev/null 2>&1
}

local_clip_hash() {
    case "$1" in
        png) hash_png_file "$2" ;;
        text) hash_file "$2" ;;
        empty) echo "empty" ;;
    esac
}

clip_header() {
    awk -v name="$1:" 'tolower($1)==name {gsub(/\r/,"",$2); print $2; exit}' "$hdr_out"
}

last_local_hash=""
last_server_hash=""
last_server_seq=""
clip_enabled="1"
tick=0
TAB=$(printf '\t')

sync_clipboard() {
    [ -n "$REIMS_HOST_URL" ] && [ -n "$REIMS_TOKEN" ] || return 0
    if [ -f "$INJECT_LOCK" ]; then
        sleep 1
        return 0
    fi
    clip_in="$TMP_DIR/clip_in"
    clip_out="$TMP_DIR/clip_out"
    hdr_out="$TMP_DIR/clip_hdr"

    local_kind=$(read_local_clipboard "$clip_in")
    cur_hash=$(local_clip_hash "$local_kind" "$clip_in")
    post_conflict=0

    if [ "$local_kind" != "empty" ] && [ -n "$last_local_hash" ] && [ "$cur_hash" != "$last_local_hash" ]; then
        ct="text/plain; charset=utf-8"
        [ "$local_kind" = "png" ] && ct="image/png"
        set --
        if [ -n "$last_server_seq" ]; then
            set -- -H "X-Clip-Base-Seq: $last_server_seq"
        fi
        code=$(curl -sS -m 5 -X POST -D "$hdr_out" -o /dev/null -w '%{http_code}' \
            -H "Authorization: Bearer $REIMS_TOKEN" \
            -H "Content-Type: $ct" ${1+"$@"} \
            --data-binary "@$clip_in" \
            "$REIMS_HOST_URL/v1/clipboard" 2>/dev/null) || code=000
        case "$code" in
            200)
                last_local_hash="$cur_hash"
                last_server_hash=$(clip_header x-clip-hash)
                last_server_seq=$(clip_header x-clip-seq)
                return 0
                ;;
            204|413)
                last_local_hash="$cur_hash"
                ;;
            409)
                post_conflict=1
                ;;
        esac
    fi

    # Long-poll up to 2s: host changes return immediately (~150ms), idle stays quiet.
    code=$(curl -sS -m 5 -D "$hdr_out" -o "$clip_out" -w '%{http_code}' \
        -H "Authorization: Bearer $REIMS_TOKEN" \
        "$REIMS_HOST_URL/v1/clipboard?since=$last_server_hash&wait=2&accept=image" 2>/dev/null) || code=000
    case "$code" in
        200)
            new_hash=$(clip_header x-clip-hash)
            [ -n "$new_hash" ] || return 0
            new_kind=$(clip_header x-clip-kind)
            new_seq=$(clip_header x-clip-seq)
            post_get_kind=$(read_local_clipboard "$clip_in")
            post_get_hash=$(local_clip_hash "$post_get_kind" "$clip_in")
            if [ "$post_get_hash" != "$cur_hash" ]; then
                last_server_seq="$new_seq"
                return 0
            fi
            if [ "$new_hash" != "$cur_hash" ]; then
                if [ "$new_kind" = "png" ]; then
                    write_local_png "$clip_out" || return 0
                else
                    pbcopy <"$clip_out" 2>/dev/null || return 0
                fi
                post_get_kind=$(read_local_clipboard "$clip_in")
                post_get_hash=$(local_clip_hash "$post_get_kind" "$clip_in")
            fi
            last_local_hash="$post_get_hash"
            last_server_hash="$new_hash"
            last_server_seq="$new_seq"
            ;;
        204|304)
            if [ -z "$last_local_hash" ]; then
                last_local_hash="$cur_hash"
            fi
            if [ "$code" = 204 ]; then
                last_server_seq=""
            else
                new_seq=$(clip_header x-clip-seq)
                if [ -n "$new_seq" ]; then
                    last_server_seq="$new_seq"
                fi
                new_hash=$(clip_header x-clip-hash)
                if [ "$post_conflict" = 1 ] && [ -z "$new_hash" ]; then
                    last_local_hash="$cur_hash"
                fi
            fi
            ;;
        503)
            # Feature disabled on host: back off instead of busy-looping osascript + curl (M11).
            sleep 5
            ;;
        000)
            sleep 2
            ;;
    esac
}

` + guestFileSync + `

text_input_loop() {
    hdr="$TMP_DIR/txt_hdr"
    body="$TMP_DIR/txt_body"
    bak="$TMP_DIR/txt_clip_bak"
    cur_chk="$TMP_DIR/txt_clip_chk"
    while :; do
        load_conf
        if [ -z "$REIMS_HOST_URL" ] || [ -z "$REIMS_TOKEN" ]; then
            sleep 2
            continue
        fi
        code=$(curl -sS -m 30 -D "$hdr" -o "$body" -w '%{http_code}' \
            -H "Authorization: Bearer $REIMS_TOKEN" \
            "$REIMS_HOST_URL/v1/text-input?wait=25" 2>/dev/null || echo "000")
        if [ "$code" = "200" ]; then
            input_id=$(awk 'tolower($1)=="x-input-id:" {gsub(/\r/,"",$2); print $2; exit}' "$hdr")
            : > "$INJECT_LOCK"
            pbpaste >"$bak" 2>/dev/null || : >"$bak"
            pbcopy <"$body" 2>/dev/null || true
            inj_hash=$(hash_file "$body")
            if [ -n "$input_id" ]; then
                curl -fsS -m 8 -X POST \
                    -H "Authorization: Bearer $REIMS_TOKEN" \
                    "$REIMS_HOST_URL/v1/text-input/ack?id=$input_id" >/dev/null 2>&1 || true
            fi
            # Restore prior text clipboard unless user copied something else during paste.
            pbpaste >"$cur_chk" 2>/dev/null || : >"$cur_chk"
            cur_after=$(hash_file "$cur_chk")
            if [ "$cur_after" = "$inj_hash" ] && [ -s "$bak" ]; then
                pbcopy <"$bak" 2>/dev/null || true
            fi
            rm -f "$INJECT_LOCK" 2>/dev/null || true
        elif [ "$code" != "204" ]; then
            sleep 1
        fi
    done
}

text_input_loop &
TEXT_INPUT_PID=$!
dnd_inbox_loop &
DND_INBOX_PID=$!
dnd_out_loop &
DND_OUT_PID=$!

while :; do
    if [ $((tick % 5)) -eq 0 ]; then
        load_conf
        ensure_webdav_mount
        apply_host_config
        report_status
    fi
    if [ "$clip_enabled" = "1" ]; then
        sync_clipboard
    else
        sleep 3
    fi
    if [ "$mount_mode" != "webdav" ] && [ $((tick % 2)) -eq 0 ]; then
        sync_files
    fi
    tick=$((tick + 1))
done
`)
}

// GuestInstallScript returns the double-clickable / one-command installer script
// placed on /Volumes/REIMSTOOLS.
func GuestInstallScript() []byte {
	return []byte(`#!/bin/sh
set -e

SRC="/Volumes/REIMSTOOLS"
APP_DIR="$HOME/Library/Application Support/ReimsGuestTools"
PLIST="$HOME/Library/LaunchAgents/com.lemonunr.guest-tools.plist"
LEGACY_PLIST="$HOME/Library/LaunchAgents/com.reimsgo.guest-tools.plist"
SHARE_SYNC="$HOME/ReimsShare"
SHARE_MOUNT="$HOME/ReimsShareMount"
DRIVE_MOUNT_ROOT="$HOME/ReimsWindowsDrives"
FOLDER_MOUNT_ROOT="$HOME/ReimsSharedFolders"
FOLDER_MODE_DIR="$APP_DIR/folder_modes"
FOLDER_DESKTOP_LINK="$HOME/Desktop/ReimsSharedFolders"
DESKTOP_LINK="$HOME/Desktop/ReimsShare"
` + guestIdentityHelpers + guestURLencode + folderMountHelpers + shareUnmountScript + `

if [ ! -f "$SRC/config" ] || [ ! -f "$SRC/guest-tools.sh" ]; then
    echo "REIMSTOOLS volume not found at $SRC" >&2
    exit 1
fi

uid=$(id -u)
if [ -f "$APP_DIR/config" ] && ! same_guest_identity "$APP_DIR/config" "$SRC/config"; then
    . "$APP_DIR/config"
    launchctl bootout "gui/$uid" "$PLIST" 2>/dev/null || launchctl unload "$PLIST" 2>/dev/null || true
    if ! unmount_reims_shares; then
        echo "Reims Guest Tools shares are busy. Close Finder windows or apps using the shares and retry installing." >&2
        exit 1
    fi
    if owns_folder_link; then
        rm -f "$FOLDER_DESKTOP_LINK"
    fi
    if [ -L "$DESKTOP_LINK" ] && [ "$(readlink "$DESKTOP_LINK")" = "$SHARE_MOUNT" ]; then
        rm -f "$DESKTOP_LINK"
    fi
    rm -f "$FOLDER_MODE_DIR"/* "$FOLDER_MODE_DIR/.mount_root"
fi

mkdir -p "$APP_DIR" "$HOME/Library/LaunchAgents" "$SHARE_SYNC" "$SHARE_MOUNT"
cp "$SRC/config" "$APP_DIR/config"
cp "$SRC/guest-tools.sh" "$APP_DIR/guest-tools.sh"
chmod 600 "$APP_DIR/config"
chmod 755 "$APP_DIR/guest-tools.sh"
[ -e "$HOME/Desktop/ReimsShare" ] || ln -s "$SHARE_SYNC" "$HOME/Desktop/ReimsShare" 2>/dev/null || true

cf_enc="0x$(printf '%X' "$uid"):0x08000100:0x08000100"

cat >"$PLIST" <<EOF
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key>
  <string>com.lemonunr.guest-tools</string>
  <key>EnvironmentVariables</key>
  <dict>
    <key>LANG</key>
    <string>en_US.UTF-8</string>
    <key>LC_ALL</key>
    <string>en_US.UTF-8</string>
    <key>__CF_USER_TEXT_ENCODING</key>
    <string>$cf_enc</string>
  </dict>
  <key>ProgramArguments</key>
  <array>
    <string>/bin/sh</string>
    <string>$APP_DIR/guest-tools.sh</string>
  </array>
  <key>RunAtLoad</key>
  <true/>
  <key>KeepAlive</key>
  <true/>
  <key>StandardOutPath</key>
  <string>$APP_DIR/agent.log</string>
  <key>StandardErrorPath</key>
  <string>$APP_DIR/agent.log</string>
</dict>
</plist>
EOF

launchctl bootout "gui/$uid" "$LEGACY_PLIST" 2>/dev/null || launchctl unload "$LEGACY_PLIST" 2>/dev/null || true
rm -f "$LEGACY_PLIST"
launchctl bootout "gui/$uid" "$PLIST" 2>/dev/null || launchctl unload "$PLIST" 2>/dev/null || true
launchctl bootstrap "gui/$uid" "$PLIST" 2>/dev/null || launchctl load -w "$PLIST"

# Verify host bridge connectivity immediately.
. "$APP_DIR/config"
if curl -fsS -m 5 -H "Authorization: Bearer $REIMS_TOKEN" "$REIMS_HOST_URL/v1/ping" >/dev/null 2>&1; then
    echo "Reims Guest Tools ` + strconv.Itoa(CurrentAgentVersion) + ` installed and connected!"
    echo "Clipboard: UTF-8 text + PNG screenshots (two-way)"
    echo "Shared folder: ~/Desktop/ReimsShare (WebDAV live mount, auto-fallback to sync)"
    echo "Drag & drop: files and folders between Windows and macOS Desktop"
    echo "Prevent-sleep: controlled live from Lemon-UNR host UI"
else
    echo "Reims Guest Tools ` + strconv.Itoa(CurrentAgentVersion) + ` installed (waiting for Windows host bridge at $REIMS_HOST_URL)..."
fi
` + guestTimezoneSelection + `
if [ -t 0 ]; then
    if tz=$(requested_timezone) && [ -n "$tz" ]; then
        printf 'Apply timezone %s and enable future sync with sudo? [y/N] ' "$tz"
        if read -r answer; then
            case "$answer" in
                y|Y|yes|YES)
                    if ! /bin/sh "$SRC/Apply-Timezone.command" "$tz"; then
                        echo "Timezone setup failed. You can retry with $SRC/Apply-Timezone.command." >&2
                    fi
                    ;;
            esac
        fi
    fi
fi
`)
}

// GuestUninstallScript removes Guest Tools and restores DNS while preserving user files.
func GuestUninstallScript() []byte {
	return []byte(`#!/bin/sh
set -e
case "$#:$*" in
    0:|1:--user-only) ;;
    *) echo "Usage: Uninstall-Reims-Tools.command [--user-only]" >&2; exit 1 ;;
esac
APP_DIR="$HOME/Library/Application Support/ReimsGuestTools"
CONF="$APP_DIR/config"
PLIST="$HOME/Library/LaunchAgents/com.lemonunr.guest-tools.plist"
LEGACY_PLIST="$HOME/Library/LaunchAgents/com.reimsgo.guest-tools.plist"
SHARE_MOUNT="$HOME/ReimsShareMount"
DRIVE_MOUNT_ROOT="$HOME/ReimsWindowsDrives"
FOLDER_MOUNT_ROOT="$HOME/ReimsSharedFolders"
FOLDER_MODE_DIR="$APP_DIR/folder_modes"
FOLDER_DESKTOP_LINK="$HOME/Desktop/ReimsSharedFolders"
DNS_PLIST=/Library/LaunchDaemons/com.lemonunr.dns-proxy.plist
DNS_DIR=/private/etc/reims-host-dns
if [ -f "$DNS_PLIST" ] || [ -f "$DNS_DIR/dns-proxy.previous-dns" ]; then
    DNS_DISABLE="$DNS_DIR/Disable-Host-DNS.command"
    if [ ! -x "$DNS_DISABLE" ]; then
        DNS_DISABLE=/Volumes/REIMSTOOLS/Disable-Host-DNS.command
    fi
    if [ ! -x "$DNS_DISABLE" ] || ! "$DNS_DISABLE"; then
        echo "Could not disable Host DNS. If needed, attach REIMSTOOLS, then retry uninstalling and approve the administrator prompt." >&2
        exit 1
    fi
fi
[ ! -f "$CONF" ] || . "$CONF"
` + guestURLencode + folderMountHelpers + proxyShellHelpers + shareUnmountScript + `
uid=$(id -u)
launchctl bootout "gui/$uid" "$LEGACY_PLIST" 2>/dev/null || launchctl unload "$LEGACY_PLIST" 2>/dev/null || true
launchctl bootout "gui/$uid" "$PLIST" 2>/dev/null || launchctl unload "$PLIST" 2>/dev/null || true
if ! unmount_reims_shares; then
    echo "Reims Guest Tools shares are busy. Close files using the shares and retry uninstalling." >&2
    exit 1
fi
remove_proxy_shell_blocks
if owns_folder_link; then
    rm -f "$FOLDER_DESKTOP_LINK"
fi
rm -f "$PLIST" "$LEGACY_PLIST"
rm -rf "$APP_DIR"
` + guestTimezoneUninstall + `
echo "Reims Guest Tools uninstalled. Your ~/ReimsShare files were kept."
`)
}

const guestIdentityHelpers = `
same_guest_identity() (
    unset REIMS_VM REIMS_TOKEN
    . "$1"
    old_vm=${REIMS_VM:-}
    old_token=${REIMS_TOKEN:-}
    unset REIMS_VM REIMS_TOKEN
    . "$2"
    [ "$old_vm" = "${REIMS_VM:-}" ] && [ "$old_token" = "${REIMS_TOKEN:-}" ]
)
`

const shareUnmountScript = `
unmount_reims_shares() (
    unmount_failed=0
    vm_route="/dav/$(urlencode "${REIMS_VM:-}")"
    if is_reims_dav_mounted "$SHARE_MOUNT" "$vm_route/"; then
        unmount_shared_folder "$SHARE_MOUNT" || unmount_failed=1
    fi
    for mount_point in "$DRIVE_MOUNT_ROOT"/*; do
        [ -d "$mount_point" ] && [ ! -L "$mount_point" ] || continue
        letter=${mount_point##*/}
        if is_reims_dav_mounted "$mount_point" "$vm_route/drives/$letter/"; then
            if ! unmount_shared_folder "$mount_point"; then
                unmount_failed=1
                continue
            fi
        fi
        link="$HOME/Desktop/Windows $letter"
        if [ -L "$link" ] && [ "$(readlink "$link")" = "$mount_point" ]; then
            rm -f "$link"
        fi
        if ! is_drive_mounted "$mount_point"; then
            rmdir "$mount_point" 2>/dev/null || true
        fi
    done
    if [ ! -L "$FOLDER_MOUNT_ROOT" ]; then
        for folder_point in "$FOLDER_MOUNT_ROOT"/*; do
            [ -d "$folder_point" ] && [ ! -L "$folder_point" ] || continue
            owns_folder_mount_point "$folder_point" || continue
            unmount_folder_point "$folder_point" || unmount_failed=1
        done
        if [ -f "$FOLDER_MODE_DIR/.mount_root" ]; then
            rmdir "$FOLDER_MOUNT_ROOT" 2>/dev/null || true
        fi
    fi
    [ "$unmount_failed" = 0 ]
)
`

const guestURLencode = `
urlencode() {
    LC_ALL=C awk 'BEGIN {
        for (i = 0; i < 256; i++) ord[sprintf("%c", i)] = i
        s = ARGV[1]
        out = ""
        for (i = 1; i <= length(s); i++) {
            c = substr(s, i, 1)
            if (c ~ /[A-Za-z0-9._~\/-]/) out = out c
            else out = out sprintf("%%%02X", ord[c])
        }
        printf "%s", out
    }' "$1"
}
`

const folderMountHelpers = `
is_drive_mounted() {
    mount 2>/dev/null | grep -F "on $1 (" >/dev/null 2>&1
}

drive_mount_type() {
    [ ! -L "$1" ] || return 0
    mount 2>/dev/null | REIMS_MOUNT_TARGET=" on $1 (" awk '
        BEGIN { target = ENVIRON["REIMS_MOUNT_TARGET"] }
        pos = index($0, target) {
            split(substr($0, pos + length(target)), options, /[,)]/)
            print options[1]
            exit
        }
    '
}

unmount_unused_drives() {
    for drive_path in "$DRIVE_MOUNT_ROOT"/*; do
        [ -d "$drive_path" ] && [ ! -L "$drive_path" ] || continue
        drive_letter=${drive_path##*/}
        case "$drive_letter" in [A-Z]) ;; *) continue ;; esac
        case " $1 " in *" $drive_letter "*) continue ;; esac
        case "$(drive_mount_type "$drive_path")" in
            webdav)
                is_reims_dav_mounted "$drive_path" "/dav/$(urlencode "$REIMS_VM")/drives/$drive_letter/" || continue
                unmount_shared_folder "$drive_path" || continue
                ;;
            "") ;;
            *) continue ;;
        esac
        drive_link="$HOME/Desktop/Windows $drive_letter"
        if [ -L "$drive_link" ] && [ "$(readlink "$drive_link")" = "$drive_path" ]; then
            rm -f "$drive_link" 2>/dev/null || true
        fi
        rmdir "$drive_path" 2>/dev/null || true
    done
}

is_reims_dav_mounted() {
    [ -n "${REIMS_VM:-}" ] && [ -n "${REIMS_HOST_URL:-}" ] || return 1
    mount_host=${REIMS_HOST_URL#http://}
    mount_host=${mount_host#https://}
    mount 2>/dev/null | awk -v target=" on $1 (" -v expected="${mount_host%/}${2%/}" '
        match($0, /^https?:\/\//) && (pos = index($0, target)) {
            split(substr($0, pos + length(target)), options, /[,)]/)
            if (options[1] != "webdav") next
            source = substr($0, RLENGTH + 1, pos - RLENGTH - 1)
            slash = index(source, "/")
            if (!slash) next
            host = substr(source, 1, slash - 1)
            sub(/^.*@/, "", host)
            route = substr(source, slash)
            sub(/\/$/, "", route)
            if (host route == expected) found = 1
        }
        END { exit !found }
    '
}

owns_folder_mount_point() {
    if is_drive_mounted "$1"; then
        is_reims_dav_mounted "$1" "/dav-folders/$(urlencode "${REIMS_VM:-}")/${1##*/}/"
    else
        [ -f "$FOLDER_MODE_DIR/${1##*/}" ]
    fi
}

unmount_shared_folder() {
    if is_drive_mounted "$1"; then
        umount "$1" >/dev/null 2>&1 || true
    fi
    ! is_drive_mounted "$1"
}

unmount_folder_point() {
    unmount_shared_folder "$1" || return 1
    case "$(cat "$FOLDER_MODE_DIR/${1##*/}" 2>/dev/null || true)" in
        *'|keep') ;;
        *) rmdir "$1" 2>/dev/null || true ;;
    esac
}

has_folder_mounts() {
    for mounted_folder in "$FOLDER_MOUNT_ROOT"/*; do
        [ -d "$mounted_folder" ] && [ ! -L "$mounted_folder" ] || continue
        is_reims_dav_mounted "$mounted_folder" "/dav-folders/$(urlencode "${REIMS_VM:-}")/${mounted_folder##*/}/" && return 0
    done
    return 1
}

owns_folder_link() {
    [ -L "$FOLDER_DESKTOP_LINK" ] && [ "$(readlink "$FOLDER_DESKTOP_LINK")" = "$FOLDER_MOUNT_ROOT" ]
}
`

const proxyShellHelpers = `
PROXY_START_MARK="# >>> lemon-unr proxy >>>"
PROXY_END_MARK="# <<< lemon-unr proxy <<<"

strip_proxy_block_from_file() {
    rc_file="$1"
    [ -f "$rc_file" ] && [ ! -L "$rc_file" ] || return 0
    grep -F "$PROXY_START_MARK" "$rc_file" >/dev/null 2>&1 || return 0
    tmp_rc=$(mktemp "$rc_file.reims.XXXXXX" 2>/dev/null) || return 0
    awk -v s="$PROXY_START_MARK" -v e="$PROXY_END_MARK" '
        $0 == s { skip = 1; next }
        $0 == e { skip = 0; next }
        !skip { print }
    ' "$rc_file" >"$tmp_rc" 2>/dev/null && mv "$tmp_rc" "$rc_file" 2>/dev/null || rm -f "$tmp_rc" 2>/dev/null || true
}

ensure_proxy_block_in_file() {
    rc_file="$1"
    [ ! -L "$rc_file" ] || return 0
    strip_proxy_block_from_file "$rc_file"
    {
        printf '\n%s\n' "$PROXY_START_MARK"
        printf '[ -f "$HOME/Library/Application Support/ReimsGuestTools/proxy.sh" ] && . "$HOME/Library/Application Support/ReimsGuestTools/proxy.sh"\n'
        printf '%s\n' "$PROXY_END_MARK"
    } >>"$rc_file" 2>/dev/null || true
}

remove_proxy_shell_blocks() {
    rm -f "$APP_DIR/proxy.sh" 2>/dev/null || true
    strip_proxy_block_from_file "$HOME/.zprofile"
    strip_proxy_block_from_file "$HOME/.zshrc"
    strip_proxy_block_from_file "$HOME/.bash_profile"
}

sync_proxy_config() {
    cfg_json="$1"
    proxy_url=$(printf '%s\n' "$cfg_json" | sed -n 's/.*"proxy_url"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p')
    case "$proxy_url" in
        "") ;;
        http://10.0.2.2:[0-9]*)
            proxy_port=${proxy_url#http://10.0.2.2:}
            case "$proxy_port" in
                ""|*[!0-9]*) proxy_url="" ;;
            esac
            ;;
        *) proxy_url="" ;;
    esac
    if [ "$proxy_url" = "$previous_proxy_url" ]; then
        return 0
    fi
    previous_proxy_url="$proxy_url"
    if [ -z "$proxy_url" ]; then
        remove_proxy_shell_blocks
        return 0
    fi
    mkdir -p "$APP_DIR" 2>/dev/null || return 0
    cat >"$APP_DIR/proxy.sh" <<EOF
export http_proxy="$proxy_url"
export https_proxy="$proxy_url"
export HTTP_PROXY="$proxy_url"
export HTTPS_PROXY="$proxy_url"
export no_proxy="localhost,127.0.0.1,10.0.2.2,.local"
export NO_PROXY="localhost,127.0.0.1,10.0.2.2,.local"
EOF
    chmod 600 "$APP_DIR/proxy.sh" 2>/dev/null || true
    ensure_proxy_block_in_file "$HOME/.zshrc"
    if [ -f "$HOME/.zprofile" ]; then
        ensure_proxy_block_in_file "$HOME/.zprofile"
    fi
    if [ -f "$HOME/.bash_profile" ]; then
        ensure_proxy_block_in_file "$HOME/.bash_profile"
    fi
}
`

const dndShellHelpers = `
unique_desktop_dest() {
    base="$1"
    is_dir="$2"
    dest="$HOME/Desktop/$base"
    if [ ! -e "$dest" ] && [ ! -L "$dest" ]; then
        printf '%s' "$dest"
        return 0
    fi
    ext=""
    stem="$base"
    if [ "$is_dir" != "1" ]; then
        case "$base" in
            ?*.*)
                ext=".${base##*.}"
                stem="${base%.*}"
                ;;
        esac
    fi
    n=2
    while [ "$n" -lt 10000 ]; do
        cand="$HOME/Desktop/$stem ($n)$ext"
        if [ ! -e "$cand" ] && [ ! -L "$cand" ]; then
            printf '%s' "$cand"
            return 0
        fi
        n=$((n + 1))
    done
    printf '%s' "$HOME/Desktop/$stem-$$$ext"
}

dnd_inbox_loop() {
    hdr="$TMP_DIR/dnd_in_hdr"
    while :; do
        load_conf
        if [ -z "$REIMS_HOST_URL" ] || [ -z "$REIMS_TOKEN" ]; then
            sleep 2
            continue
        fi
        code=$(curl -sS -m 30 -D "$hdr" -o /dev/null -w '%{http_code}' \
            -H "Authorization: Bearer $REIMS_TOKEN" \
            "$REIMS_HOST_URL/v1/dnd/inbox?wait=25" 2>/dev/null || echo "000")
        if [ "$code" = "200" ]; then
            drop_id=$(awk 'tolower($1)=="x-drop-id:" {gsub(/\r/,"",$2); print $2; exit}' "$hdr")
            if [ -n "$drop_id" ]; then
                stage="$TMP_DIR/drop_$drop_id"
                rm -rf "$stage" 2>/dev/null || true
                mkdir -p "$stage" "$HOME/Desktop" 2>/dev/null || true
                status="ok"
                if curl -fsS -m 300 -H "Authorization: Bearer $REIMS_TOKEN" \
                    "$REIMS_HOST_URL/v1/dnd/inbox/archive?id=$drop_id" 2>/dev/null | tar -xf - -C "$stage" 2>/dev/null; then
                    moved=0
                    for entry in "$stage"/* "$stage"/.[!.]* "$stage"/..?*; do
                        [ -e "$entry" ] || [ -L "$entry" ] || continue
                        base=${entry##*/}
                        is_dir=0
                        [ -d "$entry" ] && [ ! -L "$entry" ] && is_dir=1
                        dest=$(unique_desktop_dest "$base" "$is_dir")
                        if mv "$entry" "$dest" 2>/dev/null; then
                            moved=$((moved + 1))
                        else
                            status="move_failed"
                        fi
                    done
                    if [ "$moved" -eq 0 ] && [ "$status" = "ok" ]; then
                        status="empty"
                    fi
                else
                    status="extract_failed"
                fi
                rm -rf "$stage" 2>/dev/null || true
                curl -fsS -m 8 -X POST \
                    -H "Authorization: Bearer $REIMS_TOKEN" \
                    "$REIMS_HOST_URL/v1/dnd/inbox/ack?id=$drop_id&status=$status" >/dev/null 2>&1 || true
            fi
        elif [ "$code" != "204" ]; then
            sleep 1
        fi
    done
}

read_mac_drag_pasteboard() {
    command -v osascript >/dev/null 2>&1 || return 0
    osascript -l JavaScript <<'JXA' 2>/dev/null || true
ObjC.import('AppKit');
function isNilObj(v) {
    return !v || (typeof v.isNil === "function" && v.isNil());
}
var pb = $.NSPasteboard.pasteboardWithName($("Apple CFPasteboard drag"));
var cc = !isNilObj(pb) ? Number(pb.changeCount) : -1;
var out = [String(cc)];
var seen = {};
function addPath(p) {
    if (typeof p !== "string" || !p || seen[p]) return;
    seen[p] = true;
    out.push(p);
}
if (!isNilObj(pb)) {
    try {
        var items = pb.pasteboardItems;
        if (!isNilObj(items) && items.count > 0) {
            for (var i = 0; i < items.count; i++) {
                try {
                    var it = items.objectAtIndex(i);
                    if (isNilObj(it)) continue;
                    var rawObj = it.stringForType($("public.file-url"));
                    if (isNilObj(rawObj)) continue;
                    var rawStr = ObjC.unwrap(rawObj);
                    if (typeof rawStr !== "string" || !rawStr) continue;
                    var url = $.NSURL.URLWithString($(rawStr));
                    if (isNilObj(url) || !url.isFileURL) continue;
                    var resolved = url.filePathURL;
                    if (isNilObj(resolved)) resolved = url;
                    var pathObj = resolved.path;
                    if (!isNilObj(pathObj)) {
                        addPath(ObjC.unwrap(pathObj));
                    }
                } catch (e) {}
            }
        }
    } catch (e) {}
    if (out.length === 1) {
        try {
            var legacy = pb.propertyListForType($("NSFilenamesPboardType"));
            if (!isNilObj(legacy)) {
                var arr = ObjC.deepUnwrap(legacy);
                if (Array.isArray(arr)) {
                    for (var j = 0; j < arr.length; j++) {
                        addPath(arr[j]);
                    }
                }
            }
        } catch (e) {}
    }
}
out.join("\n");
JXA
}

dnd_out_loop() {
    hdr="$TMP_DIR/dnd_out_hdr"
    pb_out="$TMP_DIR/dnd_out_pb"
    last_drag_cc=$(read_mac_drag_pasteboard | head -n 1)
    while :; do
        load_conf
        if [ -z "$REIMS_HOST_URL" ] || [ -z "$REIMS_TOKEN" ]; then
            sleep 2
            continue
        fi
        code=$(curl -sS -m 30 -D "$hdr" -o /dev/null -w '%{http_code}' \
            -H "Authorization: Bearer $REIMS_TOKEN" \
            "$REIMS_HOST_URL/v1/dnd/drag-out?wait=25" 2>/dev/null || echo "000")
        if [ "$code" = "200" ]; then
            drag_id=$(awk 'tolower($1)=="x-drag-id:" {gsub(/\r/,"",$2); print $2; exit}' "$hdr")
            drag_mode=$(awk 'tolower($1)=="x-drag-mode:" {gsub(/\r/,"",$2); print $2; exit}' "$hdr")
            if [ -n "$drag_id" ]; then
                read_mac_drag_pasteboard >"$pb_out" 2>/dev/null || : >"$pb_out"
                cur_cc=$(head -n 1 "$pb_out" 2>/dev/null || true)
                if [ "$drag_mode" = "baseline" ]; then
                    [ -n "$cur_cc" ] && last_drag_cc="$cur_cc"
                    curl -fsS -m 5 -X POST \
                        -H "Authorization: Bearer $REIMS_TOKEN" \
                        "$REIMS_HOST_URL/v1/dnd/drag-out/result?id=$drag_id&status=baseline" >/dev/null 2>&1 || true
                elif [ -z "$cur_cc" ] || [ "$cur_cc" = "$last_drag_cc" ]; then
                    curl -fsS -m 5 -X POST \
                        -H "Authorization: Bearer $REIMS_TOKEN" \
                        "$REIMS_HOST_URL/v1/dnd/drag-out/result?id=$drag_id&status=empty" >/dev/null 2>&1 || true
                else
                    set --
                    line_no=0
                    while IFS= read -r p || [ -n "$p" ]; do
                        line_no=$((line_no + 1))
                        [ "$line_no" -le 1 ] && continue
                        [ -n "$p" ] && [ "$p" != "/" ] && [ -e "$p" ] || continue
                        dir=$(dirname "$p")
                        base=$(basename "$p")
                        [ -n "$base" ] && [ "$base" != "." ] && [ "$base" != ".." ] && [ "$base" != "/" ] || continue
                        set -- "$@" -C "$dir" "./$base"
                    done <"$pb_out"
                    if [ "$#" -eq 0 ]; then
                        last_drag_cc="$cur_cc"
                        curl -fsS -m 5 -X POST \
                            -H "Authorization: Bearer $REIMS_TOKEN" \
                            "$REIMS_HOST_URL/v1/dnd/drag-out/result?id=$drag_id&status=empty" >/dev/null 2>&1 || true
                    else
                        if COPYFILE_DISABLE=1 tar -cf - "$@" 2>/dev/null | curl -fsS -m 300 -X POST \
                            -H "Authorization: Bearer $REIMS_TOKEN" \
                            -H "Content-Type: application/x-tar" \
                            --data-binary @- \
                            "$REIMS_HOST_URL/v1/dnd/drag-out/upload?id=$drag_id" >/dev/null 2>&1; then
                            last_drag_cc="$cur_cc"
                        else
                            curl -fsS -m 5 -X POST \
                                -H "Authorization: Bearer $REIMS_TOKEN" \
                                "$REIMS_HOST_URL/v1/dnd/drag-out/result?id=$drag_id&status=error" >/dev/null 2>&1 || true
                        fi
                    fi
                fi
            fi
        elif [ "$code" != "204" ]; then
            sleep 1
        fi
    done
}
`

// GuestPmsetScript offers an optional system-wide pmset configuration command
// for users who want persistent no-sleep settings even before login.
func GuestPmsetScript() []byte {
	return []byte(`#!/bin/sh
set -e
echo "Applying recommended macOS VM power settings (disables idle/display/disk sleep and Power Nap)..."
sudo pmset -a sleep 0 displaysleep 0 disksleep 0 powernap 0
echo "Done! Current pmset settings:"
pmset -g custom
`)
}
