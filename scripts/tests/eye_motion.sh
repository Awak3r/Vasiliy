#!/usr/bin/env bash
# Compare the firmware against the approved, independent browser prototype.
set -euo pipefail
cd "$(dirname "$0")/../.."
tmp=$(mktemp -d)
trap 'rm -f "$tmp/eyes"; rmdir "$tmp"' EXIT
c++ -std=c++17 -O2 -Wall -Wextra -Werror -I main/boards/quandong/esp32-s3-spi-2.8     scripts/tests/eye_motion.cc -o "$tmp/eyes"
node -e '
const text = require("fs").readFileSync("prototypes/vasiliy-emotions.html", "utf8");
const table = text.slice(text.indexOf("const faces="),text.indexOf("const scenes="));
const faces = require("vm").runInNewContext(table + "faces", {}, {timeout:1000});
for (const [name,params] of Object.entries(faces)) console.log(name,...params.slice(2));
' | "$tmp/eyes"