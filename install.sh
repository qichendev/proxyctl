#!/usr/bin/env bash
# Self-contained installer; also included in each version's release archive.
set -Eeuo pipefail
umask 077
export PATH=/usr/sbin:/usr/bin:/sbin:/bin
readonly REPO=qichendev/proxyctl
readonly BASE=/opt/proxyctl ETC=/etc/proxyctl UNIT=/etc/systemd/system/proxyctl.service LINK=/usr/local/bin/proxyctl
die(){ printf 'proxyctl: %s\n' "$*" >&2; exit 1; }
usage(){ echo 'Usage: install.sh [--version vX.Y.Z] [--update | --rollback]'; }
action=install
version=
while (($#)); do
    case "$1" in
        --version) (($# >= 2)) || die 'missing version'; version=$2; shift ;;
        --update) [[ $action == install ]] || die 'conflicting actions'; action=update ;;
        --rollback) [[ $action == install ]] || die 'conflicting actions'; action=rollback ;;
        --help|-h) usage; exit 0 ;;
        *) die "unknown argument: $1" ;;
    esac
    shift
done
[[ $EUID == 0 ]] || die 'run with sudo'
[[ -z $version || $version =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || die 'expected stable version vX.Y.Z'
[[ $action != rollback || -z $version ]] || die '--rollback does not accept a version'
[[ $(uname -s) == Linux && -r /etc/os-release ]] || die 'Linux required'
# shellcheck disable=SC1091
. /etc/os-release
[[ ${ID:-} == ubuntu && ( ${VERSION_ID:-} == 22.04 || ${VERSION_ID:-} == 24.04 ) ]] || die 'Ubuntu 22.04 or 24.04 required'
[[ -d /run/systemd/system ]] || die 'running systemd required'
case "$(uname -m)" in x86_64) arch=amd64 ;; aarch64) arch=arm64 ;; *) die 'unsupported CPU architecture' ;; esac
for cmd in curl tar sha256sum flock systemctl install readlink; do
    command -v "$cmd" >/dev/null || die "missing prerequisite: $cmd"
done
install -d -m 0700 /run/proxyctl
exec 9>/run/proxyctl/operation.lock
flock -n 9 || die 'another proxyctl operation is running'
if [[ -e $BASE || -L $BASE ]]; then
    [[ -d $BASE && ! -L $BASE && -f $BASE/.managed ]] || die "$BASE exists but is not managed by proxyctl"
fi
if [[ -e $ETC || -L $ETC ]]; then
    [[ -d $ETC && ! -L $ETC && -f $ETC/.managed ]] || die "$ETC exists but is not managed by proxyctl"
fi
if [[ -e $UNIT || -L $UNIT ]]; then
    [[ ! -L $UNIT && $(head -n1 "$UNIT") == '# Managed by proxyctl' ]] || die "unmanaged $UNIT"
fi
if [[ -e $LINK || -L $LINK ]]; then
    [[ -L $LINK && $(readlink "$LINK") == "$BASE/current/proxyctl" ]] || die "unmanaged $LINK"
fi
old=$(readlink "$BASE/current" 2>/dev/null || true)
[[ -z $old || $old =~ ^versions/v[0-9]+\.[0-9]+\.[0-9]+$ ]] || die 'invalid current version link'
[[ -z $old || -x $BASE/$old/proxyctl ]] || die 'current version is incomplete'
if [[ $action != install && -z $old ]]; then die 'proxyctl is not installed'; fi
if [[ -n $old && ( ! -f $ETC/config.json || ! -f $UNIT || ! -L $LINK ) ]]; then die 'existing installation is incomplete'; fi
was_active=false
if systemctl is-active --quiet proxyctl.service; then was_active=true; fi
# Use atomic symlink replacement inside the managed directory.
switch_link(){
    local name=$1 target=$2
    ln -s "$target" "$BASE/.$name.new.$$"
    mv -Tf "$BASE/.$name.new.$$" "$BASE/$name"
}
healthy(){
    local i
    for i in {1..20}; do
        if systemctl is-active --quiet proxyctl.service && timeout 1 bash -c 'exec 3<>/dev/tcp/127.0.0.1/7890' 2>/dev/null; then return 0; fi
        sleep 0.25
    done
    return 1
}
activate(){
    local target=$1
    "$BASE/$target/sing-box" check -c "$ETC/config.json" >/dev/null 2>&1 || die 'candidate core rejected configuration'
    switch_link current "$target"
    if $was_active; then
        if ! systemctl restart proxyctl.service || ! healthy; then
            echo 'Candidate failed, restoring previous version...' >&2
            switch_link current "$old"
            systemctl reset-failed proxyctl.service >/dev/null 2>&1 || true
            systemctl restart proxyctl.service && healthy || die 'rollback failed; inspect journalctl -u proxyctl.service'
            die 'update failed; previous version restored'
        fi
    fi
    if [[ -n $old && $target != "$old" ]]; then switch_link previous "$old"; fi
}
if [[ $action == rollback ]]; then
    target=$(readlink "$BASE/previous" 2>/dev/null || true)
    [[ $target =~ ^versions/v[0-9]+\.[0-9]+\.[0-9]+$ && -x $BASE/$target/sing-box && -x $BASE/$target/proxyctl ]] || die 'no previous version'
    activate "$target"
    echo "Rolled back to ${target#versions/}"
    exit 0
fi
tmp=$(mktemp -d)
trap 'rm -rf -- "$tmp"' EXIT
download(){
    curl --disable --fail --silent --show-error --location --proto '=https' --proto-redir '=https' --connect-timeout 15 --max-time 180 --retry 2 "$1" -o "$2"
}
if [[ -z $version ]]; then
    latest=$(curl --disable --fail --silent --show-error --location --proto '=https' --proto-redir '=https' --connect-timeout 15 --max-time 60 --retry 2 --output /dev/null --write-out '%{url_effective}' "https://github.com/$REPO/releases/latest")
    version=${latest##*/}
    [[ $latest == "https://github.com/$REPO/releases/tag/$version" && $version =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || die 'no stable release found'
fi
target="versions/$version"
if [[ $old == "$target" ]]; then echo "Already installed: $version"; exit 0; fi
package="proxyctl_linux_${arch}.tar.gz"
url="https://github.com/$REPO/releases/download/$version"
download "$url/$package" "$tmp/$package"
download "$url/checksums.txt" "$tmp/checksums.txt"
expected=$(awk -v file="$package" '$2==file {print $1}' "$tmp/checksums.txt")
[[ $expected =~ ^[0-9a-fA-F]{64}$ ]] || die 'missing or malformed release checksum'
printf '%s  %s\n' "$expected" "$tmp/$package" | sha256sum -c -
mkdir "$tmp/stage"
# Extract only exact expected members as ordinary files (no archive paths or links).
for f in proxyctl install.sh uninstall.sh core-version core-checksums.txt config.json proxyctl.service; do
    tar -xOzf "$tmp/$package" "$f" > "$tmp/stage/$f"
    [[ -s $tmp/stage/$f ]] || die "missing package member: $f"
done
if tar -tzf "$tmp/$package" LICENSE >/dev/null 2>&1; then
    tar -xOzf "$tmp/$package" LICENSE > "$tmp/stage/LICENSE"
fi
chmod 0755 "$tmp/stage/proxyctl"
core=$(cat "$tmp/stage/core-version")
[[ $core =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || die 'invalid pinned core version'
corefile="sing-box-$core-linux-$arch.tar.gz"
# Pin the upstream asset SHA-256 in the verified proxyctl release package.
# The installer does not need an unauthenticated GitHub REST API request.
digest=$(awk -v file="$corefile" '$2==file {print $1}' "$tmp/stage/core-checksums.txt")
[[ $digest =~ ^[0-9a-fA-F]{64}$ ]] || die 'missing or malformed pinned upstream checksum'
download "https://github.com/SagerNet/sing-box/releases/download/v$core/$corefile" "$tmp/$corefile"
printf '%s  %s\n' "$digest" "$tmp/$corefile" | sha256sum -c -
tar -xOzf "$tmp/$corefile" "sing-box-$core-linux-$arch/sing-box" > "$tmp/stage/sing-box"
chmod 0755 "$tmp/stage/sing-box"
# Verify before changing the machine; reused config after ordinary uninstall is preserved.
cfg="$tmp/stage/config.json"
if [[ -f $ETC/config.json ]]; then cfg="$ETC/config.json"; fi
"$tmp/stage/sing-box" check -c "$cfg" >/dev/null 2>&1 || die 'candidate core rejected configuration'
# Refuse unsupported unit changes before mutating installation paths.
if [[ -n $old ]]; then
    cmp -s "$tmp/stage/proxyctl.service" "$UNIT" || die 'service unit changed; manual migration required'
fi
# Each version is immutable, including retained previous versions.
install -d -m 0755 "$BASE" "$BASE/versions"
touch "$BASE/.managed"
if [[ -e $BASE/$target ]]; then
    [[ -d $BASE/$target && ! -L $BASE/$target && -x $BASE/$target/proxyctl && -x $BASE/$target/sing-box ]] || die 'version directory conflict'
    for f in proxyctl sing-box install.sh uninstall.sh core-version core-checksums.txt; do
        [[ ! -L $BASE/$target/$f ]] && cmp -s "$tmp/stage/$f" "$BASE/$target/$f" || die "retained version differs from verified release: $f"
    done
else
    stage=$(mktemp -d "$BASE/versions/.stage.XXXXXX")
    chmod 0755 "$stage"
    install -m 0755 "$tmp/stage/proxyctl" "$tmp/stage/sing-box" "$stage/"
    install -m 0644 "$tmp/stage/install.sh" "$tmp/stage/uninstall.sh" "$tmp/stage/core-version" "$tmp/stage/core-checksums.txt" "$stage/"
    if [[ -f $tmp/stage/LICENSE ]]; then install -m 0644 "$tmp/stage/LICENSE" "$stage/"; fi
    mv -T "$stage" "$BASE/$target"
fi
if [[ -z $old ]]; then
    # Fresh installation, intentionally stopped and not enabled.
    install -d -m 0700 "$ETC"
    touch "$ETC/.managed"
    if [[ ! -e $ETC/config.json ]]; then install -m 0600 "$tmp/stage/config.json" "$ETC/config.json"; fi
    install -m 0644 "$tmp/stage/proxyctl.service" "$UNIT"
    switch_link current "$target"
    ln -sfn "$BASE/current/proxyctl" "$LINK"
    systemctl daemon-reload
    echo "Installed $version (service stopped). Import/select a node before sudo proxyctl start."
else
    activate "$target"
    echo "Installed $version"
fi
