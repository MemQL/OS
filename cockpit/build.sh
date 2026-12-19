set -euo pipefail
app="bin/MemQL Cockpit.app"
root="$app/Contents"
mkdir -p "$root/MacOS" "$root/Resources"
cp cockpit/mark.svg "$root/Resources/"
cp cockpit/Info.plist "$root/"
swiftc -O -target arm64-apple-macos13.0 -import-objc-header bin/CockpitCore.h cockpit/Mark.swift cockpit/main.swift bin/CockpitCore.a -framework IOKit -framework Security -framework SystemConfiguration -framework CoreFoundation -framework AppKit -o "$root/MacOS/MemQLCockpit"
codesign -f -s - --identifier io.memql.cockpit "$app"
codesign --verify --strict "$app"
