#!/usr/bin/env bash
# Self-contained installer for Linux (Ubuntu 22.04/24.04 systemd) and macOS (user-level, no sudo).
set -Eeuo pipefail
umask 077
readonly REPO=qichendev/proxyctl
quiet=false
phase='argument parsing'
step=0
total=8
note(){ if ! $quiet; then printf '%s\n' "$*" >&2; fi; }
stage(){
    phase=$*
    step=$((step+1))
    note "[$step/$total] $phase"
}
die(){ printf 'proxyctl: %s: %s\n' "$phase" "$*" >&2; exit 1; }
trap 'rc=$?; printf "proxyctl: %s failed (exit %d)\n" "$phase" "$rc" >&2; exit "$rc"' ERR
usage(){ echo 'Usage: install.sh [--version vX.Y.Z] [--update | --rollback] [--quiet]'; }

action=install
version=
while (($#)); do
    case "$1" in
        --version) (($# >= 2)) || die 'missing version'; version=$2; shift ;;
        --update) [[ $action == install ]] || die 'conflicting actions'; action=update ;;
        --rollback) [[ $action == install ]] || die 'conflicting actions'; action=rollback ;;
        --quiet) quiet=true ;;
        --help|-h) usage; exit 0 ;;
        *) die "unknown argument: $1" ;;
    esac
    shift
done
[[ $action != rollback ]] || total=3
[[ -z $version || $version =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || die 'expected stable version vX.Y.Z'
[[ $action != rollback || -z $version ]] || die '--rollback does not accept a version'

OS_NAME=$(uname -s)

# ==============================================================================
# macOS (Darwin): User-level installation (no sudo required)
# ==============================================================================
if [[ $OS_NAME == Darwin ]]; then
    stage 'Checking macOS environment and dependencies'
    [[ $EUID != 0 ]] || die 'macOS installs in user space; run without sudo'
    case "$(uname -m)" in
        x86_64) arch=amd64 ;;
        arm64)  arch=arm64 ;;
        *) die 'unsupported CPU architecture' ;;
    esac
    for cmd in curl tar shasum awk cmp ln mv mktemp; do
        command -v "$cmd" >/dev/null || die "missing prerequisite: $cmd"
    done
    BASE="${PROXYCTL_HOME:-$HOME/Library/Application Support/proxyctl}"
    ETC="$BASE"
    LINK="$HOME/.local/bin/proxyctl"
    note "  OS: macOS ($(sw_vers -productVersion 2>/dev/null || echo Darwin)) · Architecture: $arch · User mode (no sudo)"

    mkdir -p "$BASE"
    chmod 700 "$BASE"
    LOCKDIR="$BASE/.install.lock"
    mkdir "$LOCKDIR" 2>/dev/null || die 'another proxyctl operation is running'
    tmp=''
    cleanup_darwin(){
        if [[ -n ${tmp:-} && -d $tmp ]]; then rm -rf -- "$tmp"; fi
        rmdir "$LOCKDIR" 2>/dev/null || true
    }
    trap cleanup_darwin EXIT

    old=$(readlink "$BASE/current" 2>/dev/null || true)
    [[ -z $old || $old =~ ^versions/v[0-9]+\.[0-9]+\.[0-9]+$ ]] || die 'invalid current version link'
    [[ -z $old || -x "$BASE/$old/proxyctl" ]] || die 'current version is incomplete'
    if [[ $action != install && -z $old ]]; then die 'proxyctl is not installed'; fi

    was_active=false
    if [[ -n $old ]] && "$BASE/$old/proxyctl" status --json 2>/dev/null | grep -q '"service":"active"'; then
        was_active=true
    fi
    if [[ -n $old ]]; then
        note "  Current version: ${old#versions/}; service active: $was_active"
    else
        note '  No existing installation found'
    fi

    switch_link_darwin(){
        local name=$1 target=$2
        ln -sfh "$target" "$BASE/$name"
    }

    activate_darwin(){
        local target=$1
        note "  Validating candidate ${target#versions/}"
        "$BASE/$target/sing-box" check -c "$ETC/config.json" >/dev/null 2>&1 || die 'candidate core rejected configuration'
        note '  Switching active version'
        switch_link_darwin current "$target"
        if $was_active; then
            note '  Restarting proxyctl service'
            if ! "$BASE/current/proxyctl" restart >/dev/null; then
                echo 'Candidate failed, restoring previous version...' >&2
                switch_link_darwin current "$old"
                "$BASE/current/proxyctl" restart >/dev/null || die 'rollback failed; inspect proxyctl logs'
                die 'update failed; previous version restored'
            fi
            note '  Health check passed'
        else
            note '  Service was stopped; leaving it stopped'
        fi
        if [[ -n $old && $target != "$old" ]]; then switch_link_darwin previous "$old"; fi
    }

    if [[ $action == rollback ]]; then
        stage 'Locating previous installed version'
        target=$(readlink "$BASE/previous" 2>/dev/null || true)
        [[ $target =~ ^versions/v[0-9]+\.[0-9]+\.[0-9]+$ && -x "$BASE/$target/sing-box" && -x "$BASE/$target/proxyctl" ]] || die 'no previous version'
        stage 'Activating previous version'
        activate_darwin "$target"
        note "Rollback complete: ${target#versions/}"
        exit 0
    fi

    tmp=$(mktemp -d)
    download_darwin(){
        local url=$1 destination=$2 mode=${3:-}
        if ! $quiet && [[ -t 2 && $mode == large && ${TERM:-} != dumb ]]; then
            curl --disable --fail --show-error --location --proto '=https' --proto-redir '=https' --connect-timeout 15 --max-time 180 --retry 2 "$url" -o "$destination"
        else
            curl --disable --fail --silent --show-error --location --proto '=https' --proto-redir '=https' --connect-timeout 15 --max-time 180 --retry 2 "$url" -o "$destination"
        fi
        if [[ $mode == large ]]; then note "  Download complete: $(stat -f %z "$destination") bytes"; fi
    }

    stage 'Resolving target version'
    if [[ -z $version ]]; then
        note '  Checking the latest stable GitHub release'
        latest=$(curl --disable --fail --silent --show-error --location --proto '=https' --proto-redir '=https' --connect-timeout 15 --max-time 60 --retry 2 --output /dev/null --write-out '%{url_effective}' "https://github.com/$REPO/releases/latest")
        version=${latest##*/}
        [[ $latest == "https://github.com/$REPO/releases/tag/$version" && $version =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || die 'no stable release found'
    fi
    target="versions/$version"
    note "  Target version: $version"
    if [[ $old == "$target" ]]; then note "Already installed: $version (nothing to do)"; exit 0; fi

    stage 'Downloading proxyctl package and checksums'
    package="proxyctl_darwin_${arch}.tar.gz"
    url="https://github.com/$REPO/releases/download/$version"
    note "  Downloading $package"
    download_darwin "$url/$package" "$tmp/$package" large
    download_darwin "$url/checksums.txt" "$tmp/checksums.txt"

    stage 'Verifying SHA-256 and extracting proxyctl package'
    expected=$(awk -v file="$package" '$2==file {print $1}' "$tmp/checksums.txt")
    [[ $expected =~ ^[0-9a-fA-F]{64}$ ]] || die 'missing or malformed release checksum'
    actual=$(shasum -a 256 "$tmp/$package" | awk '{print $1}')
    [[ $actual == "$expected" ]] || die 'proxyctl package SHA-256 mismatch'
    note '  Package SHA-256 verified'

    mkdir "$tmp/stage"
    for f in proxyctl install.sh uninstall.sh core-version core-checksums.txt config.json; do
        tar -xOzf "$tmp/$package" "$f" > "$tmp/stage/$f"
        [[ -s "$tmp/stage/$f" ]] || die "missing package member: $f"
    done
    if tar -tzf "$tmp/$package" LICENSE >/dev/null 2>&1; then
        tar -xOzf "$tmp/$package" LICENSE > "$tmp/stage/LICENSE"
    fi
    chmod 0755 "$tmp/stage/proxyctl" "$tmp/stage/install.sh" "$tmp/stage/uninstall.sh"

    core=$(cat "$tmp/stage/core-version")
    [[ $core =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || die 'invalid pinned core version'
    corefile="sing-box-$core-darwin-$arch.tar.gz"
    stage "Downloading and verifying sing-box $core"
    note "  Downloading $corefile"
    digest=$(awk -v file="$corefile" '$2==file {print $1}' "$tmp/stage/core-checksums.txt")
    [[ $digest =~ ^[0-9a-fA-F]{64}$ ]] || die 'missing or malformed pinned upstream checksum'
    download_darwin "https://github.com/SagerNet/sing-box/releases/download/v$core/$corefile" "$tmp/$corefile" large
    actual_core=$(shasum -a 256 "$tmp/$corefile" | awk '{print $1}')
    [[ $actual_core == "$digest" ]] || die 'sing-box SHA-256 mismatch'
    note '  sing-box SHA-256 verified'
    tar -xOzf "$tmp/$corefile" "sing-box-$core-darwin-$arch/sing-box" > "$tmp/stage/sing-box"
    chmod 0755 "$tmp/stage/sing-box"

    stage 'Validating sing-box configuration and compatibility'
    cfg="$tmp/stage/config.json"
    if [[ -f "$ETC/config.json" ]]; then
        cfg="$ETC/config.json"
        note '  Existing configuration detected; preserving it'
    else
        note '  Validating default configuration'
    fi
    "$tmp/stage/sing-box" check -c "$cfg" >/dev/null 2>&1 || die 'candidate core rejected configuration'
    note '  Configuration checks passed'

    stage 'Installing versioned program files'
    mkdir -p "$BASE/versions" "$HOME/.local/bin"
    touch "$BASE/.managed"
    if [[ -e "$BASE/$target" ]]; then
        rm -rf -- "$BASE/$target"
    fi
    install_stage=$(mktemp -d "$BASE/versions/.stage.XXXXXX")
    chmod 0755 "$install_stage"
    cp "$tmp/stage/proxyctl" "$tmp/stage/sing-box" "$tmp/stage/install.sh" "$tmp/stage/uninstall.sh" "$tmp/stage/core-version" "$tmp/stage/core-checksums.txt" "$install_stage/"
    if [[ -f "$tmp/stage/LICENSE" ]]; then cp "$tmp/stage/LICENSE" "$install_stage/"; fi
    chmod 0755 "$install_stage/proxyctl" "$install_stage/sing-box" "$install_stage/install.sh" "$install_stage/uninstall.sh"
    chmod 0644 "$install_stage/core-version" "$install_stage/core-checksums.txt"
    mv "$install_stage" "$BASE/$target"

    if [[ -z $old ]]; then
        stage 'Initializing user configuration and command link'
        if [[ ! -e "$ETC/config.json" ]]; then
            cp "$tmp/stage/config.json" "$ETC/config.json"
            chmod 0600 "$ETC/config.json"
        fi
        switch_link_darwin current "$target"
        ln -sfn "$BASE/current/proxyctl" "$LINK"
        note '  Installed in user mode (no sudo required)'
    else
        stage 'Activating version and checking service'
        activate_darwin "$target"
        ln -sfn "$BASE/current/proxyctl" "$LINK"
    fi

    note ''
    if [[ -n $old ]]; then
        note "Update complete: proxyctl $version (sing-box $core)"
    else
        note "Installation complete: proxyctl $version (sing-box $core)"
    fi
    note "  Executable: $LINK"
    note "  Config:     $ETC/config.json"
    note '  Listener:   127.0.0.1:7890 (HTTP/SOCKS5)'
    note '  Privileges: user mode by default (sudo requested only for TUN)'
    if [[ ":$PATH:" != *":$HOME/.local/bin:"* ]]; then
        note ''
        note "  Add ~/.local/bin to your PATH:"
        note '    export PATH="$HOME/.local/bin:$PATH"'
    fi
    if $was_active; then
        note '  Service:    running'
    else
        note '  Service:    stopped'
        note '  Next: proxyctl sub add <url> && proxyctl start'
    fi
    note '  Help:       proxyctl --help'
    exit 0
fi

# ==============================================================================
# Linux (Ubuntu 22.04 / 24.04 systemd): Host installation
# ==============================================================================
export PATH=/usr/sbin:/usr/bin:/sbin:/bin
readonly BASE=/opt/proxyctl ETC=/etc/proxyctl UNIT=/etc/systemd/system/proxyctl.service LINK=/usr/local/bin/proxyctl

stage 'Checking system, dependencies and installation ownership'
[[ $EUID == 0 ]] || die 'run with sudo'
[[ $OS_NAME == Linux && -r /etc/os-release ]] || die 'Linux or macOS required'
# shellcheck disable=SC1091
. /etc/os-release
[[ ${ID:-} == ubuntu && ( ${VERSION_ID:-} == 22.04 || ${VERSION_ID:-} == 24.04 ) ]] || die 'Ubuntu 22.04 or 24.04 required'
[[ -d /run/systemd/system ]] || die 'running systemd required'
case "$(uname -m)" in x86_64) arch=amd64 ;; aarch64) arch=arm64 ;; *) die 'unsupported CPU architecture' ;; esac
for cmd in curl tar sha256sum flock systemctl install readlink; do
    command -v "$cmd" >/dev/null || die "missing prerequisite: $cmd"
done
note "  OS: Ubuntu $VERSION_ID · Architecture: $arch · Dependencies OK"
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
if [[ -n $old ]]; then
    note "  Current version: ${old#versions/}; service active: $was_active"
else
    note '  No existing installation found'
fi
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
    note "  Validating candidate ${target#versions/}"
    "$BASE/$target/sing-box" check -c "$ETC/config.json" >/dev/null 2>&1 || die 'candidate core rejected configuration'
    note '  Switching active version'
    switch_link current "$target"
    if $was_active; then
        note '  Restarting sing-box and checking listener health'
        if ! systemctl --quiet restart proxyctl.service || ! healthy; then
            echo 'Candidate failed, restoring previous version...' >&2
            switch_link current "$old"
            systemctl reset-failed proxyctl.service >/dev/null 2>&1 || true
            systemctl --quiet restart proxyctl.service && healthy || die 'rollback failed; inspect journalctl -u proxyctl.service'
            die 'update failed; previous version restored'
        fi
        note '  Health check passed'
    else
        note '  Service was stopped; leaving it stopped'
    fi
    if [[ -n $old && $target != "$old" ]]; then switch_link previous "$old"; fi
}
if [[ $action == rollback ]]; then
    stage 'Locating previous installed version'
    target=$(readlink "$BASE/previous" 2>/dev/null || true)
    [[ $target =~ ^versions/v[0-9]+\.[0-9]+\.[0-9]+$ && -x $BASE/$target/sing-box && -x $BASE/$target/proxyctl ]] || die 'no previous version'
    stage 'Activating previous version'
    activate "$target"
    note "Rollback complete: ${target#versions/}"
    exit 0
fi
tmp=$(mktemp -d)
trap 'rm -rf -- "$tmp"' EXIT
download(){
    local url=$1 destination=$2 mode=${3:-}
    local meter=(--silent)
    # Use curl's real byte/speed/ETA meter only on a terminal. Redirected logs
    # retain readable stage lines (no carriage-return animation).
    if ! $quiet && [[ -t 2 && $mode == large && ${TERM:-} != dumb ]]; then
        meter=()
    fi
    curl --disable --fail "${meter[@]}" --show-error --location --proto '=https' --proto-redir '=https' --connect-timeout 15 --max-time 180 --retry 2 "$url" -o "$destination"
    if [[ $mode == large ]]; then note "  Download complete: $(stat -c %s "$destination") bytes"; fi
}
stage 'Resolving target version'
if [[ -z $version ]]; then
    note '  Checking the latest stable GitHub release'
    latest=$(curl --disable --fail --silent --show-error --location --proto '=https' --proto-redir '=https' --connect-timeout 15 --max-time 60 --retry 2 --output /dev/null --write-out '%{url_effective}' "https://github.com/$REPO/releases/latest")
    version=${latest##*/}
    [[ $latest == "https://github.com/$REPO/releases/tag/$version" && $version =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || die 'no stable release found'
fi
target="versions/$version"
note "  Target version: $version"
if [[ $old == "$target" ]]; then note "Already installed: $version (nothing to do)"; exit 0; fi
stage 'Downloading proxyctl package and checksums'
package="proxyctl_linux_${arch}.tar.gz"
url="https://github.com/$REPO/releases/download/$version"
note "  Downloading $package"
download "$url/$package" "$tmp/$package" large
download "$url/checksums.txt" "$tmp/checksums.txt"
stage 'Verifying SHA-256 and extracting proxyctl package'
expected=$(awk -v file="$package" '$2==file {print $1}' "$tmp/checksums.txt")
[[ $expected =~ ^[0-9a-fA-F]{64}$ ]] || die 'missing or malformed release checksum'
printf '%s  %s\n' "$expected" "$tmp/$package" | sha256sum -c --status - || die 'proxyctl package SHA-256 mismatch'
note '  Package SHA-256 verified'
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
stage "Downloading and verifying sing-box $core"
note "  Downloading $corefile"
# Pin the upstream asset SHA-256 in the verified proxyctl release package.
# The installer does not need an unauthenticated GitHub REST API request.
digest=$(awk -v file="$corefile" '$2==file {print $1}' "$tmp/stage/core-checksums.txt")
[[ $digest =~ ^[0-9a-fA-F]{64}$ ]] || die 'missing or malformed pinned upstream checksum'
download "https://github.com/SagerNet/sing-box/releases/download/v$core/$corefile" "$tmp/$corefile" large
printf '%s  %s\n' "$digest" "$tmp/$corefile" | sha256sum -c --status - || die 'sing-box SHA-256 mismatch'
note '  sing-box SHA-256 verified'
tar -xOzf "$tmp/$corefile" "sing-box-$core-linux-$arch/sing-box" > "$tmp/stage/sing-box"
chmod 0755 "$tmp/stage/sing-box"
# Verify before changing the machine; reused config after ordinary uninstall is preserved.
stage 'Validating sing-box configuration and compatibility'
cfg="$tmp/stage/config.json"
if [[ -f $ETC/config.json ]]; then
    cfg="$ETC/config.json"
    note '  Existing configuration detected; preserving it'
else
    note '  Validating default configuration'
fi
"$tmp/stage/sing-box" check -c "$cfg" >/dev/null 2>&1 || die 'candidate core rejected configuration'
# Refuse unsupported unit changes before mutating installation paths.
if [[ -n $old ]]; then
    cmp -s "$tmp/stage/proxyctl.service" "$UNIT" || die 'service unit changed; manual migration required'
fi
note '  Configuration and compatibility checks passed'
# Each version is immutable, including retained previous versions.
stage 'Installing versioned program files'
install -d -m 0755 "$BASE" "$BASE/versions"
touch "$BASE/.managed"
if [[ -e $BASE/$target ]]; then
    note '  Verifying previously installed version files'
    [[ -d $BASE/$target && ! -L $BASE/$target && -x $BASE/$target/proxyctl && -x $BASE/$target/sing-box ]] || die 'version directory conflict'
    for f in proxyctl sing-box install.sh uninstall.sh core-version core-checksums.txt; do
        [[ ! -L $BASE/$target/$f ]] && cmp -s "$tmp/stage/$f" "$BASE/$target/$f" || die "retained version differs from verified release: $f"
    done
else
    install_stage=$(mktemp -d "$BASE/versions/.stage.XXXXXX")
    chmod 0755 "$install_stage"
    install -m 0755 "$tmp/stage/proxyctl" "$tmp/stage/sing-box" "$install_stage/"
    install -m 0644 "$tmp/stage/install.sh" "$tmp/stage/uninstall.sh" "$tmp/stage/core-version" "$tmp/stage/core-checksums.txt" "$install_stage/"
    if [[ -f $tmp/stage/LICENSE ]]; then install -m 0644 "$tmp/stage/LICENSE" "$install_stage/"; fi
    mv -T "$install_stage" "$BASE/$target"
fi
if [[ -z $old ]]; then
    stage 'Initializing configuration and registering systemd service'
    # Fresh installation, intentionally stopped and not enabled.
    install -d -m 0700 "$ETC"
    touch "$ETC/.managed"
    if [[ ! -e $ETC/config.json ]]; then install -m 0600 "$tmp/stage/config.json" "$ETC/config.json"; fi
    install -m 0644 "$tmp/stage/proxyctl.service" "$UNIT"
    switch_link current "$target"
    ln -sfn "$BASE/current/proxyctl" "$LINK"
    systemctl --quiet daemon-reload
    note '  systemd service registered (stopped, disabled)'
else
    stage 'Activating version and checking service'
    activate "$target"
fi
note ''
if [[ -n $old ]]; then
    note "Update complete: proxyctl $version (sing-box $core)"
else
    note "Installation complete: proxyctl $version (sing-box $core)"
fi
note "  Executable: $LINK"
note "  Config:     $ETC/config.json"
note '  Listener:   127.0.0.1:7890 (HTTP/SOCKS5)'
if $was_active; then
    note '  Service:    running'
else
    note '  Service:    stopped'
    note '  Next: import/select a node, then sudo proxyctl start'
fi
note '  Help:       proxyctl --help'
