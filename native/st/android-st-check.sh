#!/data/data/com.termux/files/usr/bin/bash
# Run in the isolated Termux emulator profile with the companion started.
# Paste only the emulator's generated pairing key. The terminal does not echo.
set -euo pipefail
read -rsp 'Paste the local emulator pairing key: ' key
printf '\n'
printf '%s\n' "$key" |
    node /sdcard/Download/ais-android-st.mjs "$@" |
    tee /sdcard/Download/ais-android-st-result.json
