# GitCode OpenAPI CLI

A Go CLI generated from the [GitCode OpenAPI document](https://gitcode.com/.well-known/openapi.json) with [Restish](https://rest.sh/). The current catalog covers 312 v5 and v8 operations, including repositories, issues, pull requests and Actions.

## Install

Download the archive for your platform from [GitHub Releases](https://github.com/karanocave/gitcode-openapi-cli/releases) and verify it against `SHA256SUMS`. The archive contains a single executable.

| Operating system | Architecture | Archive |
| --- | --- | --- |
| Linux | x86-64 | `gitcode-openapi-cli-linux-amd64.tar.gz` |
| Linux | ARM64 | `gitcode-openapi-cli-linux-arm64.tar.gz` |
| macOS | Intel | `gitcode-openapi-cli-darwin-amd64.tar.gz` |
| macOS | Apple silicon | `gitcode-openapi-cli-darwin-arm64.tar.gz` |

```sh
go install github.com/karanocave/gitcode-openapi-cli/cmd/gitcode-openapi-cli@main
```

The container supports Linux amd64 and arm64. It also contains all four platform archives and their checksums in `/dist`.

```sh
docker run --rm ghcr.io/karanocave/gitcode-openapi-cli:latest --help
docker run --rm -e GITCODE_TOKEN ghcr.io/karanocave/gitcode-openapi-cli:latest v5 get-user

# Extract the native archives from the package
container=$(docker create ghcr.io/karanocave/gitcode-openapi-cli:latest)
mkdir -p gitcode-cli-dist
docker cp "$container:/dist/." gitcode-cli-dist/
docker rm "$container"
```

## Commands

```sh
gitcode-openapi-cli spec
gitcode-openapi-cli v5 --help
gitcode-openapi-cli v8 get-repos-actions-runs --help

# Anonymous repository search
gitcode-openapi-cli v5 get-search --type repo --q ops-nn --pp 1

# Read recent workflow runs
gitcode-openapi-cli v8 get-repos-actions-runs cann ops-nn --per-page 5 --json

# Call a path directly
gitcode-openapi-cli api GET '/api/v5/search?type=repo&q=ops-nn&pp=1'
```

Commands sit under the API version. Names come from the HTTP method and path. The common repository prefix `repos/{owner}/{repo}` becomes `repos` in the command name. Other path variables appear as `by-<name>`. Supply path arguments in URL order, and use flags for query parameters. Add `--help` to see the endpoint, parameters, and request and response schemas.

Responses with a JSON content type are pretty-printed. Use `--json` to require parseable JSON, `--raw` to stream the body, or `--include` to show HTTP status and headers. HTTP error statuses produce a nonzero exit code. For download endpoints, `--raw` preserves body bytes and `--no-follow` shows the redirect response.

For requests with a body, pass JSON directly, use Restish shorthand, or read from a file with `--input FILE` and from stdin with `--input -`. Use `--form NAME=VALUE` for form fields and `--file NAME=PATH` for multipart uploads.

```sh
gitcode-openapi-cli v5 post-repos-pulls OWNER REPO --input pull-request.json
```

## Authentication

Export a GitCode personal access token as `GITCODE_TOKEN`, or use `GC_TOKEN` as a fallback. Requests carry it in the `Authorization: Bearer` header. A named account reads `GITCODE_TOKEN_<ACCOUNT>` or `GC_TOKEN_<ACCOUNT>`. Names are uppercased and hyphens become underscores. Set `GITCODE_ACCOUNT` to select an account by default.

```sh
# With GITCODE_TOKEN set
gitcode-openapi-cli v5 get-user

# With GITCODE_TOKEN_WORK set
gitcode-openapi-cli --account work v5 get-user
```

GitCode currently serves a document branded AtomGit. Generation pins requests to `https://api.gitcode.com` and removes documented `access_token` query parameters in favor of Bearer authentication. Downloads may redirect to another origin, where the CLI drops credentials and custom headers.

## Development and releases

Go 1.24 or newer builds the project. Use the Go version pinned in `.go-version` to reproduce release artifacts. The generator also needs a C compiler because the Restish OpenAPI loader imports Restish's PKCS#11 support. The released CLI binaries are built with CGo disabled.

```sh
go test ./...
go run ./cmd/cataloggen
go run ./cmd/cataloggen -check
go build ./cmd/gitcode-openapi-cli
scripts/smoke.sh ./gitcode-openapi-cli
scripts/build-release.sh dev
```

Use `go run ./cmd/cataloggen -input /path/to/openapi.json` to build a catalog from a saved snapshot. Generation validates that every documented operation maps to exactly one CLI command and replaces incomplete response descriptions so that Restish can process them. `gitcode-openapi-cli spec` prints the count and SHA-256 of the normalized input. The command tree uses the embedded catalog, so help works offline.

The [release workflow](https://github.com/karanocave/gitcode-openapi-cli/actions/workflows/release.yml) checks the official document every few days and also runs on demand. It publishes the four native archives and a multi-platform GHCR image for each new combination of source revision and generated catalog. Releases include `catalog.json` so the embedded data can be restored from a specific build even after the upstream document changes. The image is available by release tag and as `latest`.
