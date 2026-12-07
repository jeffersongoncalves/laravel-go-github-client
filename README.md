![Laravel Go GitHub Client](banners/laravel-go-github-client.png)

# Laravel Go GitHub Client

[![Release](https://img.shields.io/github/v/release/jeffersongoncalves/laravel-go-github-client?style=flat-square)](https://github.com/jeffersongoncalves/laravel-go-github-client/releases)
[![Tests](https://img.shields.io/github/actions/workflow/status/jeffersongoncalves/laravel-go-github-client/tests.yml?branch=main&label=tests&style=flat-square)](https://github.com/jeffersongoncalves/laravel-go-github-client/actions/workflows/tests.yml)
[![License](https://img.shields.io/github/license/jeffersongoncalves/laravel-go-github-client?style=flat-square)](LICENSE.md)

A small GitHub client for [Laravel for Go](https://go.laravel.com):

- tri-state repo existence (`Exists` / `Gone` / `Unknown`): only a definitive 404 reads as gone;
- repo metadata and default branch;
- branches (paginated) and `N.x` version branches (one GraphQL call);
- raw file existence and JSON manifests (`composer.json`, `package.json`...).

Network failures read as "unknown" (nil / false). A rate limit comes back as `*RateLimitError`.

Go port of [jeffersongoncalves/laravel-github-client](https://github.com/jeffersongoncalves/laravel-github-client).

> Laravel for Go is in beta (0.x). This module follows it and may break with it until 1.0.

## Installation

```bash
go get github.com/jeffersongoncalves/laravel-go-github-client
```

```go
import githubclient "github.com/jeffersongoncalves/laravel-go-github-client"

laravel.Options{
	Packages: []laravel.Package{githubclient.New()},
}
```

## Configuration

| Env | Default | Meaning |
|---|---|---|
| `GITHUB_TOKEN` | — | Sent as `Authorization: Bearer` |
| `GITHUB_USER_AGENT` | `laravel-github-client` | `User-Agent` header |

## Usage

```go
gh := githubclient.From(r)

status, err := gh.RepoStatus(r, "acme/app")              // Exists, Gone or Unknown
repo, err := gh.FetchRepo(r, "acme/app")                 // map[string]any or nil
branch, err := gh.FetchDefaultBranch(r, "acme/app")      // "main" or ""
branches, err := gh.FetchBranches(r, "acme/app", 10)     // up to 10 pages of 100
versions, err := gh.FetchVersionBranches(r, "acme/app")  // ["1.x", "2.x"]
manifest, err := gh.FetchManifest(r, "acme/app", "main", "composer.json")
exists, err := gh.FileExists(r, "acme/app", "main", "LICENSE.md")
readme, err := gh.SubdirectoryHasReadme(r, "acme/app", "packages/core")
```

Errors:

- `*InvalidSlugError`: the slug isn't `owner/repo`;
- `*RateLimitError{RetryAfter}`: a 403/429 with `Retry-After` or `X-RateLimit-Remaining: 0`, or a GraphQL `RATE_LIMITED` error; at least one minute.

## Testing

```bash
go test ./...
```

## License

The MIT License (MIT). See [LICENSE](LICENSE.md).
