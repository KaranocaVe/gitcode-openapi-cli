#!/usr/bin/env bash
set -euo pipefail

version=${1:?usage: scripts/build-release.sh VERSION}
if [[ ! "$version" =~ ^[a-zA-Z0-9._-]+$ ]]; then
    echo "Invalid version: $version" >&2
    exit 1
fi

for os in linux darwin; do
    for arch in amd64 arm64; do
        binary="dist/bin/$os/$arch/gitcode-openapi-cli"
        CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" go build \
            -trimpath -buildvcs=false -mod=readonly \
            -ldflags="-s -w -buildid= -X main.version=$version" \
            -o "$binary" ./cmd/gitcode-openapi-cli
    done
done

python3 - <<'PY'
import gzip
import hashlib
import pathlib
import tarfile

dist = pathlib.Path("dist")
checksums = []
for os in ("darwin", "linux"):
    for arch in ("amd64", "arm64"):
        binary = dist / "bin" / os / arch / "gitcode-openapi-cli"
        path = dist / f"gitcode-openapi-cli-{os}-{arch}.tar.gz"
        with path.open("wb") as output, gzip.GzipFile(
            fileobj=output, filename="", mode="wb", mtime=0,
        ) as compressed, tarfile.open(
            fileobj=compressed, mode="w", format=tarfile.USTAR_FORMAT,
        ) as archive, binary.open("rb") as source:
            info = tarfile.TarInfo("gitcode-openapi-cli")
            info.size = binary.stat().st_size
            info.mode = 0o755
            archive.addfile(info, source)
        with path.open("rb") as artifact:
            digest = hashlib.file_digest(artifact, "sha256").hexdigest()
        checksums.append(f"{digest}  {path.name}\n")
(dist / "SHA256SUMS").write_text("".join(checksums), encoding="utf-8")
PY
