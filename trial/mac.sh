#!/bin/bash
# Trial for ROOT-5: can a program that launchd starts, and what that program starts, read
# protected folders on this Mac? It only tells whether each folder can be opened. It makes
# a folder and a background job, and removes both at the end.
set -eu
cd "$(dirname "$0")/.."
dir="$HOME/rootcellar-trial"
label=dk.rootcellar.trial
plist="$dir/$label.plist"
stop() { launchctl bootout "gui/$(id -u)/$label" 2>/dev/null || true; }
trap 'stop; rm -rf "$dir"' EXIT
mkdir "$dir"
cat > "$dir/look.sh" <<'S'
for f in Safari Mail Messages "Application Support/com.apple.TCC"; do
  if [ ! -e "$HOME/Library/$f" ]; then echo "  not there: $f"
  elif ls "$HOME/Library/$f" >/dev/null 2>&1; then echo "  can be read: $f"
  else echo "  REFUSED: $f"; fi
done
echo finished
S
cat > "$plist" <<P
<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict>
<key>Label</key><string>$label</string>
<key>ProgramArguments</key><array><string>$dir/rootcellar-trial</string><string>/bin/bash</string><string>$dir/look.sh</string></array>
<key>RunAtLoad</key><true/>
<key>StandardOutPath</key><string>$dir/log</string>
<key>StandardErrorPath</key><string>$dir/log</string>
</dict></plist>
P
look() {
  echo; echo "$1"
  rm -f "$dir/log"; stop; sleep 1
  launchctl bootstrap "gui/$(id -u)" "$plist"
  for _ in $(seq 30); do grep -qs finished "$dir/log" && break; sleep 1; done
  grep -v finished "$dir/log" || echo "  no answer"
}
go build -o "$dir/rootcellar-trial" ./trial
echo "macOS $(sw_vers -productVersion), $(csrutil status)"
look "1. Without Full Disk Access:"
echo
echo "Now give it access: System Settings, Privacy & Security, Full Disk Access, the + button."
echo "Press Cmd-Shift-G and choose $dir/rootcellar-trial"
open "x-apple.systempreferences:com.apple.preference.security?Privacy_AllFiles" || true
read -r -p "Press Enter when it is on the list and turned on. "
look "2. With Full Disk Access:"
go build -ldflags "-X main.version=2" -o "$dir/new" ./trial && mv "$dir/new" "$dir/rootcellar-trial"
look "3. After the program was replaced with a new version:"
echo; echo "Done. You can remove rootcellar-trial from the list in System Settings again."
