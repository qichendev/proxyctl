#!/usr/bin/env bash
# Independent recovery path: no working proxyctl or sing-box binary required.
set -Eeuo pipefail
umask 077
export PATH=/usr/sbin:/usr/bin:/sbin:/bin
readonly BASE=/opt/proxyctl ETC=/etc/proxyctl UNIT=/etc/systemd/system/proxyctl.service LINK=/usr/local/bin/proxyctl
die(){ printf 'proxyctl: %s\n' "$*" >&2; exit 1; }
purge=false
case "${1:-}" in
    --purge) purge=true; shift ;;
    --help|-h) echo 'Usage: uninstall.sh [--purge]'; exit 0 ;;
    '') ;;
    *) die 'unknown argument' ;;
esac
(($# == 0)) || die 'unknown argument'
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
# Do not operate on a similarly named unit installed somewhere else.
if [[ -f $UNIT ]]; then
    systemctl stop proxyctl.service
    systemctl disable proxyctl.service
    rm -f -- "$UNIT"
    systemctl daemon-reload
fi
if [[ -L $LINK ]]; then rm -- "$LINK"; fi
if [[ -f $BASE/.managed ]]; then rm -rf -- "$BASE"; fi
if $purge && [[ -f $ETC/.managed ]]; then rm -rf -- "$ETC"; fi
if $purge; then echo 'Uninstalled; managed configuration removed.'
else echo 'Uninstalled; managed configuration retained in /etc/proxyctl.'; fi
