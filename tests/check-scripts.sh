#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
bash -n install.sh uninstall.sh tests/check-scripts.sh
bash install.sh --help | grep -q -- '--quiet'
bash uninstall.sh --help | grep -q -- '--quiet'
if bash install.sh --not-a-valid-option 2>/dev/null; then exit 1; fi
if bash uninstall.sh --not-a-valid-option 2>/dev/null; then exit 1; fi
python3 -m json.tool assets/config.json >/dev/null
# Argument errors must remain visible even in quiet mode, without touching the host.
if bash install.sh --quiet --invalid > /dev/null 2>&1; then exit 1; fi
if bash uninstall.sh --quiet --invalid > /dev/null 2>&1; then exit 1; fi
echo 'Shell syntax, argument handling and sample JSON passed' 
