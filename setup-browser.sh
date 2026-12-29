#!/bin/sh
set -eu
cd "$(dirname "$0")"
mkdir -p browser
archive=$(mktemp)
trap 'rm -f "$archive"' EXIT
curl -fLSs 'https://storage.googleapis.com/chrome-for-testing-public/159.0.8154.112/linux64/chrome-linux64.zip' -o "$archive"
echo "6b10f4a9d82f26bff4c2ad4884f3ff955245de7cd8c9ec0745eee485fdd2f4eb  $archive" | sha256sum -c -
unzip -qo "$archive" -d browser
browser/chrome-linux64/chrome --version
