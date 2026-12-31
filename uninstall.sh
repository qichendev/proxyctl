#!/usr/bin/env bash
# Independent recovery path: no working proxyctl or sing-box binary required.
# Supports Linux (systemd, requires sudo) and macOS (user mode, no sudo).
set -Eeuo pipefail
umask 077
quiet=false
phase='argument parsing'
step=0
note(){ if ! $quiet; then printf '%s\n' "$*" >&2; fi; }
stage(){
    phase=$*
    step=$((step+1))
    note "[$step/4] $phase"
}
die(){ printf 'proxyctl: %s: %s\n' "$phase" "$*" >&2; exit 1; }
trap 'rc=$?; printf "proxyctl: %s failed (exit %d)\n" "$phase" "$rc" >&2; exit "$rc"' ERR
purge=false
while (($#)); do
    case "$1" in
        --purge) purge=true ;;
        --quiet) quiet=true ;;
        --help|-h) echo 'Usage: uninstall.sh [--purge] [--quiet]'; exit 0 ;;
        *) die "unknown argument: $1" ;;
    esac
    shift
done

if [[ $(uname -s) == Darwin ]]; then
    stage 'Checking macOS user installation'
    [[ $EUID != 0 ]] || die 'macOS uninstalls in user space; run without sudo'
    BASE="${PROXYCTL_HOME:-$HOME/Library/Application Support/proxyctl}"
    LINK="$HOME/.local/bin/proxyctl"
    PLIST="$HOME/Library/LaunchAgents/dev.qichen.proxyctl.plist"

    stage 'Stopping service and disabling login autostart'
    if [[ -x "$BASE/current/proxyctl" ]]; then
        "$BASE/current/proxyctl" stop >/dev/null 2>&1 || true
        "$BASE/current/proxyctl" disable >/dev/null 2>&1 || true
    fi
    if [[ -f "$PLIST" ]]; then
        /bin/launchctl bootout "gui/$(id -u)/dev.qichen.proxyctl" >/dev/null 2>&1 || true
        rm -f -- "$PLIST"
    fi
    note '  Service stopped and LaunchAgent removed'

    stage 'Removing proxyctl executable and managed core versions'
    if [[ -L "$LINK" ]]; then rm -f -- "$LINK"; fi
    rm -f -- "$BASE/current" "$BASE/previous" "$BASE/.managed" "$BASE/.control.json" "$BASE/.serve.pid" "$BASE/.operation.lock"
    rm -rf -- "$BASE/versions"
    note '  Program files removed or already absent'

    stage 'Handling saved configuration'
    if $purge; then
        rm -rf -- "$BASE"
        note '  Managed configuration removed or already absent'
    else
        note "  Managed configuration retained, if present: $BASE"
    fi
    note 'Uninstall complete.'
    exit 0
fi

export PATH=/usr/sbin:/usr/bin:/sbin:/bin
readonly BASE=/opt/proxyctl ETC=/etc/proxyctl UNIT=/etc/systemd/system/proxyctl.service LINK=/usr/local/bin/proxyctl

stage 'Checking privileges and installation ownership'
[[ $EUID == 0 ]] || die 'run with sudo'
[[ -d /run/systemd/system ]] || die 'running systemd required'
install -d -m 0700 /run/proxyctl
exec 9>/run/proxyctl/operation.lock
flock -n 9 || die 'another proxyctl operation is running'
if [[ -e $BASE || -L $BASE ]]; then
    [[ -d $BASE && ! -L $BASE && -f $BASE/.managed ]] || die "unmanaged $BASE"
fi
if [[ -e $ETC || -L $ETC ]]; then
    [[ -d $ETC && ! -L $ETC && -f $ETC/.managed ]] || die "unmanaged $ETC"
fi
if [[ -e $UNIT || -L $UNIT ]]; then
    [[ ! -L $UNIT && $(head -n1 "$UNIT") == '# Managed by proxyctl' ]] || die "unmanaged $UNIT"
fi
if [[ -e $LINK || -L $LINK ]]; then
    [[ -L $LINK && $(readlink "$LINK") == "$BASE/current/proxyctl" ]] || die "unmanaged $LINK"
fi
stage 'Stopping and disabling the managed systemd service'
# Do not operate on a similarly named unit installed somewhere else.
if [[ -f $UNIT ]]; then
    systemctl --quiet stop proxyctl.service
    systemctl --quiet disable proxyctl.service
    rm -f -- "$UNIT"
    systemctl --quiet daemon-reload
    note '  Service stopped and unit removed'
else
    note '  No managed service found'
fi
stage 'Removing proxyctl executable and managed core versions'
if [[ -L $LINK ]]; then rm -- "$LINK"; fi
if [[ -f $BASE/.managed ]]; then rm -rf -- "$BASE"; fi
note '  Program files removed or already absent'
stage 'Handling saved configuration'
if $purge; then
    if [[ -f $ETC/.managed ]]; then rm -rf -- "$ETC"; fi
    note '  Managed configuration removed or already absent'
else
    note "  Managed configuration retained, if present: $ETC"
fi
note 'Uninstall complete.'
