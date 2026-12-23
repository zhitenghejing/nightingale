#!/bin/bash
set -euo pipefail
cd "$(dirname "$0")/../.."
out=${1:?provide absolute staging directory}
mkdir -p "$out/app"
make frontend-build
bash scripts/download_categraf.sh
python3 -B - "$out" <<'PY'
from scripts.frontend import pack_assets, Path
import sys, json
out = Path(sys.argv[1]).resolve()
pack_assets(Path('frontend/pub'), out/'assets.zip')
(out/'overlay.json').write_text(json.dumps({'Replace':{str(Path('front/statik/assets.zip').resolve()):str(out/'assets.zip')}}))
PY
rev=$(git rev-parse HEAD)
CGO_ENABLED=0 go build -overlay="$out/overlay.json" -trimpath -ldflags "-s -w -X github.com/ccfos/nightingale/v6/pkg/version.Version=$rev" -o "$out/app/n9e" ./cmd/center
bash docker/offline/draw/build.sh "$out"
cp -r agents etc integrations LICENSE "$out/app/"
cp frontend/.build-manifest.json "$out/app/frontend-build.json"
CGO_ENABLED=0 go build -trimpath -ldflags '-s -w' -o "$out/app/initialize" ./docker/offline/init.go
