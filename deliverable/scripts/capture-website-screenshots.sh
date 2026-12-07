#!/usr/bin/env bash
set -euo pipefail

if [[ $# -ne 4 ]]; then
  echo "Usage: $0 PRIVATE_ADB_PORT EMULATOR_SERIAL DEBUG_APK OUTPUT_DIR" >&2
  exit 2
fi

port="$1"
serial="$2"
apk="$3"
output="$4"
if [[ ! "$port" =~ ^[1-9][0-9]{3,4}$ || "$port" == 5037 || ! "$serial" =~ ^emulator-[0-9]{4,5}$ ]] ||
   (( port > 65535 )); then
  echo "A dedicated loopback ADB port and emulator serial are required." >&2
  exit 2
fi

sdk=${ANDROID_HOME:-${ANDROID_SDK_ROOT:-}}
adb=${sdk:+$sdk/platform-tools/adb}
if [[ -z "$adb" ]]; then adb=$(command -v adb); fi
device() { ADB_SERVER_SOCKET="tcp:127.0.0.1:$port" "$adb" -s "$serial" "$@"; }

avd_name=$(device emu avd name | tr -d '\r' | sed -n '1p')
if [[ "$avd_name" != mux-marketing-capture || $(device shell getprop ro.boot.qemu | tr -d '\r') != 1 ||
      $(device shell getprop sys.boot_completed | tr -d '\r') != 1 ]]; then
  echo "The disposable mux-marketing-capture emulator must be fully booted." >&2
  exit 2
fi
test -f "$apk"
command -v cwebp >/dev/null
command -v python3 >/dev/null

mkdir -p "$output"
capture=$(mktemp -d)
trap 'rm -rf "$capture"' EXIT
device install -r "$apk"
device shell cmd deviceidle whitelist +io.most.app
device shell wm size 1080x2400
device shell wm density 420
device shell cmd uimode night no
device shell settings put global sysui_demo_allowed 1
device shell am broadcast -a com.android.systemui.demo -e command enter >/dev/null
device shell am broadcast -a com.android.systemui.demo -e command clock -e hhmm 0941 >/dev/null
device shell am broadcast -a com.android.systemui.demo -e command battery -e level 100 -e plugged false >/dev/null
device shell am broadcast -a com.android.systemui.demo -e command notifications -e visible false >/dev/null
device shell am broadcast -a com.android.systemui.demo -e command status -e satellite hide >/dev/null

await_view() {
  local expected="$1"
  local attempt
  for attempt in 1 2 3 4 5 6 7 8; do
    if device shell uiautomator dump /data/local/tmp/mux-website-view.xml >/dev/null &&
       device exec-out cat /data/local/tmp/mux-website-view.xml > "$capture/view.xml" &&
       grep -Fq -- "$expected" "$capture/view.xml"; then
      return
    fi
    sleep 1
  done
  printf 'Expected to find "%s" in the app.\n' "$expected" >&2
  return 1
}

open_scene() {
  device shell am force-stop io.most.app
  device shell am start -W -n io.most.app/.WebsiteScreenshotActivity --es scene "$1"
  await_view "$2"
}

take_capture() {
  device exec-out screencap -p > "$capture/screen.png"
  cwebp -quiet -q 92 "$capture/screen.png" -o "$capture/screen.webp"
  mv "$capture/screen.webp" "$output/$1.webp"
  printf 'Captured %s\n' "$output/$1.webp"
}

open_scene inbox "I’ll bring coffee for the ferry."
take_capture inbox
open_scene timeline "Weekend plans"
grep -Fq 'text="Show deleted message"' "$capture/view.xml"
take_capture timeline
open_scene multi-send "1 of 3 seen"
read -r receipt_x receipt_y < <(python3 - "$capture/view.xml" <<'PY'
import re
import sys
import xml.etree.ElementTree as ET

for node in ET.parse(sys.argv[1]).iter("node"):
    if node.get("text") == "1 of 3 seen":
        left, top, right, bottom = map(int, re.findall(r"\d+", node.attrib["bounds"]))
        print((left + right) // 2, (top + bottom) // 2)
        break
else:
    sys.exit("Receipt could not be located.")
PY
)
device shell input tap "$receipt_x" "$receipt_y"
await_view 'text="Seen"'
grep -Fq 'text="Delivered"' "$capture/view.xml"
grep -Fq 'text="Sent"' "$capture/view.xml"
if grep -Fq 'text="1 of 3 seen"' "$capture/view.xml"; then
  echo "Expanded receipts still show the collapsed summary." >&2
  exit 1
fi
take_capture multi-send
open_scene calendar "Studio planning"
take_capture calendar
open_scene profile "maya@example.com"
take_capture profile
