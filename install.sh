#!/usr/bin/env bash
# Self-contained installer for Linux (Ubuntu 22.04/24.04 systemd) and macOS (user-level, no sudo).
# Supports automatic multi-mirror fallback for GitHub downloads with strict SHA-256 verification.
set -Eeuo pipefail
umask 077
readonly REPO=qichendev/proxyctl
readonly DEFAULT_MIRRORS='https://gh-proxy.com https://ghfast.top https://ghproxy.net'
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
usage(){ echo 'Usage: install.sh [--version vX.Y.Z] [--mirror auto|direct|https://...] [--update | --rollback] [--quiet]'; }

action=install
version=
mirror=${PROXYCTL_GH_MIRROR:-auto}
while (($#)); do
    case "$1" in
        --version) (($# >= 2)) || die 'missing version'; version=$2; shift ;;
        --mirror) (($# >= 2)) || die 'missing mirror'; mirror=$2; shift ;;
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

case "$mirror" in
    auto)
        MIRROR_CANDIDATES="DIRECT $DEFAULT_MIRRORS"
        ;;
    direct|none|off)
        MIRROR_CANDIDATES="DIRECT"
        ;;
    https://*)
        MIRROR_CANDIDATES="${mirror%/}"
        ;;
    *)
        die 'invalid --mirror value (expected auto, direct, or https://...)'
        ;;
esac
PREFERRED_SOURCE=''

OS_NAME=$(uname -s)

file_sha256(){
    if [[ $OS_NAME == Darwin ]]; then
        shasum -a 256 "$1" | awk '{print $1}' | tr '[:upper:]' '[:lower:]'
    else
        sha256sum "$1" | awk '{print $1}' | tr '[:upper:]' '[:lower:]'
    fi
}

file_size(){
    if [[ $OS_NAME == Darwin ]]; then
        stat -f %z "$1"
    else
        stat -c %s "$1"
    fi
}

source_label(){
    if [[ $1 == DIRECT ]]; then
        printf 'GitHub'
    else
        printf '%s' "$1"
    fi
}

apply_source(){
    local src=$1 url=$2
    if [[ $src == DIRECT ]]; then
        printf '%s' "$url"
    else
        printf '%s/%s' "${src%/}" "$url"
    fi
}

ordered_sources(){
    local out='' src
    if [[ -n $PREFERRED_SOURCE ]]; then
        out="$PREFERRED_SOURCE"
    fi
    for src in $MIRROR_CANDIDATES; do
        if [[ $src != "$PREFERRED_SOURCE" ]]; then
            out="${out:+$out }$src"
        fi
    done
    printf '%s' "$out"
}

curl_fetch(){
    local full_url=$1 destination=$2 mode=${3:-} ctimeout=${4:-10} mtime=${5:-180}
    if ! $quiet && [[ -t 2 && $mode == large && ${TERM:-} != dumb ]]; then
        curl --disable --fail --show-error --location --proto '=https' --proto-redir '=https' \
            --connect-timeout "$ctimeout" --max-time "$mtime" --retry 1 "$full_url" -o "$destination"
    else
        curl --disable --fail --silent --show-error --location --proto '=https' --proto-redir '=https' \
            --connect-timeout "$ctimeout" --max-time "$mtime" --retry 1 "$full_url" -o "$destination"
    fi
}

resolve_latest_version(){
    local src full latest cand v ctimeout
    for src in $(ordered_sources); do
        ctimeout=10
        if [[ $src == DIRECT && $mirror == auto ]]; then ctimeout=6; fi

        full=$(apply_source "$src" "https://github.com/$REPO/releases/latest")
        latest=$(curl --disable --fail --silent --location --proto '=https' --proto-redir '=https' \
            --connect-timeout "$ctimeout" --max-time 20 --output /dev/null --write-out '%{url_effective}' "$full" 2>/dev/null || true)
        if [[ $latest =~ /releases/tag/(v[0-9]+\.[0-9]+\.[0-9]+)$ ]]; then
            version="${BASH_REMATCH[1]}"
            PREFERRED_SOURCE="$src"
            if [[ $src != DIRECT ]]; then
                note "  Resolved via mirror: $(source_label "$src")"
            fi
            return 0
        fi

        # Fallback for mirrors that do not preserve /releases/latest redirects.
        if [[ $src != DIRECT ]]; then
            full=$(apply_source "$src" "https://raw.githubusercontent.com/$REPO/main/VERSION")
            cand=$(curl --disable --fail --silent --location --proto '=https' --proto-redir '=https' \
                --connect-timeout "$ctimeout" --max-time 20 "$full" 2>/dev/null | tr -d '[:space:]' || true)
            if [[ $cand =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
                version="$cand"
                PREFERRED_SOURCE="$src"
                note "  Resolved via mirror: $(source_label "$src")"
                return 0
            fi
        fi
        note "  Could not resolve latest release via $(source_label "$src"), trying next source..."
    done
    die 'no stable release found (all download sources failed)'
}

download_checksums(){
    local url=$1 destination=$2
    local src full ctimeout first_file='' first_src='' second_file=''
    local try_list
    # Prefer direct GitHub for tiny checksums.txt when available for highest trust.
    if [[ " $MIRROR_CANDIDATES " == *" DIRECT "* ]]; then
        try_list="DIRECT"
        for src in $(ordered_sources); do
            if [[ $src != DIRECT ]]; then try_list="$try_list $src"; fi
        done
    else
        try_list=$(ordered_sources)
    fi

    for src in $try_list; do
        ctimeout=10
        if [[ $src == DIRECT && $mirror == auto ]]; then ctimeout=6; fi
        full=$(apply_source "$src" "$url")
        if [[ $src == DIRECT ]]; then
            if curl_fetch "$full" "$destination" small "$ctimeout" 25 2>/dev/null; then
                return 0
            fi
            note '  Direct GitHub checksum fetch timed out; falling back to mirrors with cross-check'
            continue
        fi
        if [[ -z $first_file ]]; then
            first_file="${destination}.m1"
            if curl_fetch "$full" "$first_file" small "$ctimeout" 25 2>/dev/null && [[ -s $first_file ]]; then
                first_src="$src"
                if [[ $mirror != auto ]]; then
                    mv "$first_file" "$destination"
                    PREFERRED_SOURCE="$src"
                    return 0
                fi
            else
                rm -f "$first_file"
                first_file=''
            fi
        else
            second_file="${destination}.m2"
            if curl_fetch "$full" "$second_file" small "$ctimeout" 25 2>/dev/null && [[ -s $second_file ]]; then
                if cmp -s "$first_file" "$second_file"; then
                    mv "$first_file" "$destination"
                    rm -f "$second_file"
                    note "  Checksums cross-verified across $first_src and $src"
                    if [[ -z $PREFERRED_SOURCE || $PREFERRED_SOURCE == DIRECT ]]; then
                        PREFERRED_SOURCE="$first_src"
                    fi
                    return 0
                else
                    note "  Warning: checksum mismatch between $first_src and $src; skipping"
                    rm -f "$second_file"
                fi
            else
                rm -f "$second_file"
            fi
        fi
    done

    if [[ -n $first_file && -s $first_file ]]; then
        mv "$first_file" "$destination"
        note "  Checksums fetched via $first_src"
        if [[ -z $PREFERRED_SOURCE || $PREFERRED_SOURCE == DIRECT ]]; then
            PREFERRED_SOURCE="$first_src"
        fi
        return 0
    fi
    die 'failed to download checksums.txt from all sources'
}

download_verified(){
    local url=$1 destination=$2 expected_raw=$3 label=$4
    local expected src full ctimeout actual part="${destination}.part"
    expected=$(printf '%s' "$expected_raw" | tr '[:upper:]' '[:lower:]')
    [[ $expected =~ ^[0-9a-f]{64}$ ]] || die "missing or malformed SHA-256 checksum for $label"

    for src in $(ordered_sources); do
        ctimeout=12
        if [[ $src == DIRECT && $mirror == auto ]]; then ctimeout=6; fi
        full=$(apply_source "$src" "$url")
        note "  Downloading $label via $(source_label "$src")"
        rm -f "$part"
        if curl_fetch "$full" "$part" large "$ctimeout" 300; then
            actual=$(file_sha256 "$part")
            if [[ $actual == "$expected" ]]; then
                mv "$part" "$destination"
                PREFERRED_SOURCE="$src"
                note "  Download complete: $(file_size "$destination") bytes"
                note "  $label SHA-256 verified"
                return 0
            fi
            note "  $label SHA-256 mismatch from $(source_label "$src"), discarding and trying next source..."
        else
            note "  Download failed via $(source_label "$src"), trying next source..."
        fi
        rm -f "$part"
    done
    die "failed to download verified $label from all sources"
}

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
    for cmd in curl tar shasum awk cmp ln mv mktemp tr; do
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
        if $was_active && [[ -n $old && -x "$BASE/$old/proxyctl" ]]; then
            note '  Stopping previous proxyctl service'
            "$BASE/$old/proxyctl" stop >/dev/null || true
        fi
        note '  Switching active version'
        switch_link_darwin current "$target"
        if $was_active; then
            note '  Starting proxyctl service'
            if ! "$BASE/current/proxyctl" start >/dev/null; then
                echo 'Candidate failed, restoring previous version...' >&2
                switch_link_darwin current "$old"
                "$BASE/current/proxyctl" start >/dev/null || die 'rollback failed; inspect proxyctl logs'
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

    stage 'Resolving target version'
    if [[ -z $version ]]; then
        note '  Checking the latest stable GitHub release'
        resolve_latest_version
    fi
    target="versions/$version"
    note "  Target version: $version"
    if [[ $old == "$target" ]]; then note "Already installed: $version (nothing to do)"; exit 0; fi

    stage 'Downloading checksums and proxyctl package'
    package="proxyctl_darwin_${arch}.tar.gz"
    url="https://github.com/$REPO/releases/download/$version"
    download_checksums "$url/checksums.txt" "$tmp/checksums.txt"
    expected=$(awk -v file="$package" '$2==file {print $1}' "$tmp/checksums.txt")
    download_verified "$url/$package" "$tmp/$package" "$expected" "$package"

    stage 'Extracting proxyctl package'
    mkdir "$tmp/stage"
    for f in proxyctl install.sh uninstall.sh core-version core-checksums.txt config.json; do
        tar -xOzf "$tmp/$package" "$f" > "$tmp/stage/$f"
        [[ -s "$tmp/stage/$f" ]] || die "missing package member: $f"
    done
    for opt in LICENSE SING-BOX-LICENSE THIRD_PARTY_NOTICES.txt geosite-cn.srs geoip-cn.srs; do
        if tar -tzf "$tmp/$package" "$opt" >/dev/null 2>&1; then
            tar -xOzf "$tmp/$package" "$opt" > "$tmp/stage/$opt"
        fi
    done
    chmod 0755 "$tmp/stage/proxyctl" "$tmp/stage/install.sh" "$tmp/stage/uninstall.sh"

    core=$(cat "$tmp/stage/core-version")
    [[ $core =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || die 'invalid pinned core version'
    stage "Preparing sing-box $core"
    if tar -tzf "$tmp/$package" sing-box >/dev/null 2>&1; then
        tar -xOzf "$tmp/$package" sing-box > "$tmp/stage/sing-box"
        [[ -s "$tmp/stage/sing-box" ]] || die 'bundled sing-box binary is empty'
        chmod 0755 "$tmp/stage/sing-box"
        note "  Extracted bundled sing-box $core (verified with package SHA-256)"
    else
        corefile="sing-box-$core-darwin-$arch.tar.gz"
        digest=$(awk -v file="$corefile" '$2==file {print $1}' "$tmp/stage/core-checksums.txt")
        download_verified "https://github.com/SagerNet/sing-box/releases/download/v$core/$corefile" "$tmp/$corefile" "$digest" "$corefile"
        tar -xOzf "$tmp/$corefile" "sing-box-$core-darwin-$arch/sing-box" > "$tmp/stage/sing-box"
        chmod 0755 "$tmp/stage/sing-box"
    fi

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
    for opt in LICENSE SING-BOX-LICENSE THIRD_PARTY_NOTICES.txt; do
        if [[ -f "$tmp/stage/$opt" ]]; then cp "$tmp/stage/$opt" "$install_stage/"; fi
    done
    chmod 0755 "$install_stage/proxyctl" "$install_stage/sing-box" "$install_stage/install.sh" "$install_stage/uninstall.sh"
    chmod 0644 "$install_stage/core-version" "$install_stage/core-checksums.txt"
    mv "$install_stage" "$BASE/$target"
    if [[ -f "$tmp/stage/geosite-cn.srs" && -f "$tmp/stage/geoip-cn.srs" ]]; then
        mkdir -p "$BASE/rules"
        chmod 700 "$BASE/rules"
        cp "$tmp/stage/geosite-cn.srs" "$BASE/rules/geosite-cn.srs"
        cp "$tmp/stage/geoip-cn.srs" "$BASE/rules/geoip-cn.srs"
        chmod 0600 "$BASE/rules/geosite-cn.srs" "$BASE/rules/geoip-cn.srs"
    fi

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
for cmd in curl tar sha256sum flock systemctl install readlink tr; do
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

stage 'Resolving target version'
if [[ -z $version ]]; then
    note '  Checking the latest stable GitHub release'
    resolve_latest_version
fi
target="versions/$version"
note "  Target version: $version"
if [[ $old == "$target" ]]; then note "Already installed: $version (nothing to do)"; exit 0; fi

stage 'Downloading checksums and proxyctl package'
package="proxyctl_linux_${arch}.tar.gz"
url="https://github.com/$REPO/releases/download/$version"
download_checksums "$url/checksums.txt" "$tmp/checksums.txt"
expected=$(awk -v file="$package" '$2==file {print $1}' "$tmp/checksums.txt")
download_verified "$url/$package" "$tmp/$package" "$expected" "$package"

stage 'Extracting proxyctl package'
mkdir "$tmp/stage"
# Extract only exact expected members as ordinary files (no archive paths or links).
for f in proxyctl install.sh uninstall.sh core-version core-checksums.txt config.json proxyctl.service; do
    tar -xOzf "$tmp/$package" "$f" > "$tmp/stage/$f"
    [[ -s $tmp/stage/$f ]] || die "missing package member: $f"
done
for opt in LICENSE SING-BOX-LICENSE THIRD_PARTY_NOTICES.txt geosite-cn.srs geoip-cn.srs; do
    if tar -tzf "$tmp/$package" "$opt" >/dev/null 2>&1; then
        tar -xOzf "$tmp/$package" "$opt" > "$tmp/stage/$opt"
    fi
done
chmod 0755 "$tmp/stage/proxyctl"
core=$(cat "$tmp/stage/core-version")
[[ $core =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || die 'invalid pinned core version'

stage "Preparing sing-box $core"
if tar -tzf "$tmp/$package" sing-box >/dev/null 2>&1; then
    tar -xOzf "$tmp/$package" sing-box > "$tmp/stage/sing-box"
    [[ -s $tmp/stage/sing-box ]] || die 'bundled sing-box binary is empty'
    chmod 0755 "$tmp/stage/sing-box"
    note "  Extracted bundled sing-box $core (verified with package SHA-256)"
else
    corefile="sing-box-$core-linux-$arch.tar.gz"
    digest=$(awk -v file="$corefile" '$2==file {print $1}' "$tmp/stage/core-checksums.txt")
    download_verified "https://github.com/SagerNet/sing-box/releases/download/v$core/$corefile" "$tmp/$corefile" "$digest" "$corefile"
    tar -xOzf "$tmp/$corefile" "sing-box-$core-linux-$arch/sing-box" > "$tmp/stage/sing-box"
    chmod 0755 "$tmp/stage/sing-box"
fi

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
    for opt in LICENSE SING-BOX-LICENSE THIRD_PARTY_NOTICES.txt; do
        if [[ -f $tmp/stage/$opt ]]; then install -m 0644 "$tmp/stage/$opt" "$install_stage/"; fi
    done
    mv -T "$install_stage" "$BASE/$target"
fi
if [[ -f $tmp/stage/geosite-cn.srs && -f $tmp/stage/geoip-cn.srs ]]; then
    install -d -m 0755 "$BASE/rules"
    install -m 0644 "$tmp/stage/geosite-cn.srs" "$BASE/rules/geosite-cn.srs"
    install -m 0644 "$tmp/stage/geoip-cn.srs" "$BASE/rules/geoip-cn.srs"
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
