#!/bin/bash
# A trial: whom does macOS see when launchd starts the second program in an app, and that
# program asks for an access? It only looks at what the log of TCC says.
set -uo pipefail
work=$(mktemp -d); cd "$work"
cat > probe.c <<'C'
#include <ApplicationServices/ApplicationServices.h>
#include <dirent.h>
#include <stdio.h>
#include <stdlib.h>
#include <unistd.h>
int main(void) {
	char path[1024];
	printf("trusted %d\n", AXIsProcessTrusted());
	snprintf(path, sizeof path, "%s/Library/Safari", getenv("HOME"));
	DIR *d = opendir(path);
	printf("safari %d\n", d != NULL);
	sleep(3);
}
C
for variant in main filename same plist; do
  id=dk.rootcellar.probe.$variant app=$work/$variant/Probe.app
  mkdir -p "$app/Contents/MacOS"
  cat > "$app/Contents/Info.plist" <<P
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict><key>CFBundleIdentifier</key><string>$id</string><key>CFBundleName</key><string>Probe</string>
<key>CFBundleExecutable</key><string>probe-app</string><key>CFBundlePackageType</key><string>APPL</string>
<key>CFBundleShortVersionString</key><string>1</string><key>CFBundleVersion</key><string>1</string></dict></plist>
P
  clang -framework ApplicationServices -o "$app/Contents/MacOS/probe-app" probe.c
  extra=(); [[ $variant != plist ]] || extra=(-sectcreate __TEXT __info_plist "$app/Contents/Info.plist")
  clang -framework ApplicationServices ${extra[@]+"${extra[@]}"} -o "$app/Contents/MacOS/probe" probe.c
  name=(); [[ $variant == filename ]] || name=(--identifier "$id")
  codesign --force --options runtime ${name[@]+"${name[@]}"} --sign - "$app/Contents/MacOS/probe"
  codesign --force --options runtime --sign - "$app"
  program=probe; [[ $variant != main ]] || program=probe-app
  cat > "$variant.plist" <<P
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict><key>Label</key><string>$id.job</string><key>RunAtLoad</key><true/>
<key>ProgramArguments</key><array><string>$app/Contents/MacOS/$program</string></array>
<key>AssociatedBundleIdentifiers</key><string>$id</string>
<key>StandardOutPath</key><string>$work/$variant.out</string></dict></plist>
P
  launchctl bootstrap "gui/$(id -u)" "$variant.plist"
done
sleep 8
for variant in main filename same plist; do
  echo "== $variant"; cat "$variant.out"
  launchctl bootout "gui/$(id -u)/dk.rootcellar.probe.$variant.job"
done
sw_vers
log show --last 2m --info --debug --predicate 'subsystem == "com.apple.TCC"' | grep -i 'probe' | grep -E 'SUBJECT|ATTRIBUTION|CTX|RESULT|Handling' | cut -c1-600 | head -60
