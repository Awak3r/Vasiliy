#!/usr/bin/env bash
# Run in an exported ESP-IDF environment. Offline build/check only.
set -euo pipefail
cd "$(dirname "$0")/.."
export PATH="$PATH:/usr/local/go/bin"
mode=${1:-help}
fail() { printf '%s\n' "$*" >&2; exit 1; }
case "$mode" in
  build|check) ;;
  publish) fail 'Legacy publish disabled; use python3 scripts/vasiliy-deploy.py plan or publish' ;;
  *) fail 'Usage: bash scripts/vasiliy-ota.sh build BASE_DIR VERSION | check BASE_DIR NEW_DIR' ;;
esac
[[ -n ${IDF_PATH:-} ]] || fail 'Source ESP-IDF export.sh first'
base=$(realpath -e "${2:?source build required}")
pub=build/ota-signed.lCd5QA/verification.pem
sha() { sha256sum "$1" | cut -d' ' -f1; }
[[ $(sha "$pub") == 626f5e33c3f7880af83dc95841eb5c4174a0df59fcfd4a51bac93e88e8c0fa7f ]] || fail 'Unexpected verification key'
check_build() {
  local dir=$1 flag
  for flag in BOARD_TYPE_QUANDONG_S3_DEV_2_8_LCD SECURE_SIGNED_ON_UPDATE SECURE_SIGNED_APPS_RSA_SCHEME BOOTLOADER_APP_ROLLBACK_ENABLE ESPTOOLPY_FLASHSIZE_16MB; do
    grep -qx "CONFIG_${flag}=y" "$dir/sdkconfig" || fail "Required flag missing: $flag"
  done
  [[ $(sha "$dir/partition_table/partition-table.bin") == 4811619cacae08ef2e0e71b7220c6033a346ca5da7ca179082408c963ef530b5 ]] || fail 'Partition layout changed'
  [[ $(sha "$dir/generated_assets.bin") == 2ceecf3091ca5e895aeb9af754ef462248e89c682065ec83d356dba0e4c683b1 ]] || fail 'Assets changed: app-only OTA refused'
  python -m espsecure verify-signature --version 2 --keyfile "$pub" "$dir/xiaozhi.bin"
}
check_build "$base"
if [[ $mode == build ]]; then
  [[ $3 =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || fail 'Expected X.Y.Z'
  target=$(mktemp -d "$PWD/build/ota-$3.XXXXXX")
  cp "$base/sdkconfig" "$target/"
  printf 'Building in %s\n' "$target"
  idf.py -B "$target" -D SDKCONFIG="$target/sdkconfig" -D PROJECT_VER="$3" build >"$target/build.log" 2>&1
else
  target=$(realpath -e "${3:?target build required}")
fi
check_build "$target"
export OTA_TEST_IMAGE="$target/xiaozhi.bin"
digest=$(sha "$OTA_TEST_IMAGE")
metadata=$(python - "$base/xiaozhi.bin" "$OTA_TEST_IMAGE" <<'PY'
import pathlib, re, sys
def desc(path):
    b = pathlib.Path(path).read_bytes()
    v = b[48:80].rstrip(b'\0').decode('ascii')
    if not re.fullmatch(r'[0-9]+\.[0-9]+\.[0-9]+',v) or not 8192 <= len(b) <= 0x3f0000 or b'quandong-s3-dev\0' not in b:
        raise SystemExit('Wrong build descriptor')
    return v, b[176:208].hex()
old, elf = desc(sys.argv[1]); new, _ = desc(sys.argv[2])
if tuple(map(int,new.split('.'))) <= tuple(map(int,old.split('.'))):
    raise SystemExit('Refusing non-increasing version')
print(old, elf, new)
PY
)
read -r OTA_TEST_FROM OTA_TEST_ELF version <<< "$metadata"
export OTA_TEST_FROM OTA_TEST_ELF
tmp=$(mktemp -d)
trap 'rm -f "$tmp/resume"; rmdir "$tmp"' EXIT
c++ -std=c++17 -Wall -Wextra -Werror -I main scripts/tests/ota_resume.cc -o "$tmp/resume"
"$tmp/resume"
python -m unittest discover -s scripts/tests -p 'test_ota*.py'
(cd server/voice; go vet ./...; OTA_TEST_TLS=1 go test -count=1 -timeout 5m -race -v -run 'Test(OTA|SignedOTA|ReleaseTLS)' ./...)
[[ $(sha "$OTA_TEST_IMAGE") == "$digest" ]] || fail 'Artifact changed during checks'
printf 'Verified %s -> %s, SHA256 %s\n' "$OTA_TEST_FROM" "$version" "$digest"
