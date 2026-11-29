#!/usr/bin/env bash
#
# internal/input/vigem/ViGEmClient.dll dosyasını kaynaktan yeniden derler (MinGW-w64 g++).
# Kaynak: github.com/nefarius/ViGEmClient (MIT, arşivlenmiş; hazır DLL yayınlamıyor).
# DLL exe'ye gömülür (go:embed) ve yalnızca oyun kolu ilk kullanıldığında çıkarılır.
set -euo pipefail
cd "$(dirname "$0")/.."
REV="b66d02d57e32cc8595369c53418b843e958649b4"
TMP="$(mktemp -d)"
git clone -q https://github.com/nefarius/ViGEmClient.git "$TMP/src"
git -C "$TMP/src" checkout -q "$REV"
g++ -O2 -shared -DVIGEM_DYNAMIC -DVIGEM_EXPORTS -DUNICODE -D_UNICODE \
  -I"$TMP/src/include" -I"$TMP/src/src" "$TMP/src/src/ViGEmClient.cpp" \
  -o internal/input/vigem/ViGEmClient.dll \
  -static -static-libgcc -static-libstdc++ -lsetupapi -Wl,--kill-at -s
cp "$TMP/src/LICENSE" internal/input/vigem/LICENSE.txt
rm -rf "$TMP"
echo "tamam: internal/input/vigem/ViGEmClient.dll"
