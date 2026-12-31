#!/bin/sh
set -eu
cd "$(dirname "$0")"
npm exec -- vite build --config pilot.config.js
mv ../pilot-dist/pilot.html ../pilot-dist/index.html
cp pilot.webmanifest ../pilot-dist/
cp pilot-sw.js ../pilot-dist/sw.js
