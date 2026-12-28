#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
bash -n install.sh uninstall.sh tests/check-scripts.sh
bash install.sh --help | grep -q 'Usage:'
bash uninstall.sh --help | grep -q 'Usage:'
if bash install.sh --not-a-valid-option 2>/dev/null; then exit 1; fi
if bash uninstall.sh --not-a-valid-option 2>/dev/null; then exit 1; fi
python3 -m json.tool assets/config.json >/dev/null
echo 'Shell syntax, argument handling and sample JSON passed'
