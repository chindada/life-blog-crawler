# Crawler sitemap and development tooling

The first crawler initialization fails before the cache purge because the obsolete author sitemap returns HTTP 404 HTML. The sitemap index lists the other four endpoints, which returned valid XML with 68 post, 4 page, 16 category, and 6 post-tag entries. The development tools also need a shared v2 linter. A scratch-built v2.15.0 validates the current configuration. In the baseline reproduction v2.12.2 rejected `mapliteral` during analysis and `exhaustruct_v5` during config verification.

## Integration baseline

The integration requires the user's staged `go.mod` and `go.sum` (Go 1.27.4) and the existing unstaged `.golangci.yml` (v2 configuration) and `Dockerfile` (`golang:1.27.4` build base). These are recorded in `baseline.txt`, SHA-256 `a97698fb58687fac0e77b10cf347419249024cfc9fa9544334ca822210bc717f`, for base commit `2869ea903b3f53f1d60b0bc43128d11483c57a5c`. Preserve the dependency and lint files, their staging state, and the user's Dockerfile edits. The only Dockerfile change in scope is the CA package below.

Review and verify the implementation in a fresh, credential-free scratch integration tree composed of the manifest-verified baseline and the proposed changes. Copy only allowlisted inputs. Report the local results against that integrated tree and identify any missing prerequisite as an integration blocker.

## Approaches

| Decision | Selected approach | Alternative and tradeoff |
| --- | --- | --- |
| Sitemap inputs | Remove the confirmed obsolete URL and retain four required inputs. This preserves current coverage and request order. | Index discovery follows future additions automatically and introduces an extra required request and a policy for which URLs may be crawled. |
| Linter ownership | Makefile installs one version per checkout using versioned `go install`. CLI, Zed, and CI share that executable. | A global binary or action-managed installation is simpler for one caller and can drift across callers. A Go module tool dependency would change the staged Go module files. |

## Crawler and lint behavior

- Keep the fixed defaults `post-sitemap.xml`, `page-sitemap.xml`, `category-sitemap.xml`, and `post_tag-sitemap.xml` on `https://tocandraw.com/`, in that order, for both desktop and mobile. Keep the home seed and existing purge and crawl sequence.
- For a required sitemap, wrap network and XML errors with the requested sitemap URL and preserve the underlying error. Reject a final response other than HTTP 200 before XML decoding and include the requested URL and HTTP status. Accept valid `urlset` XML on HTTP 200. An unexpected response stops initialization, and a desktop initialization failure prevents the first purge and crawl.
- Clear the ten baseline diagnostics with targeted code changes. Use normal TLS certificate verification (G402), preserve the meaning of the four CLI outputs (forbidigo), name the existing concurrency threshold and 45-second purge wait (mnd), use `strings.SplitSeq` where the split is only iterated (modernize), and mark both unused Cobra parameter lists appropriately (revive). Preserve threshold and wait behavior and keep the current lint rules. Describe design, implementation, and an example in comments on new or changed structures and methods per the Herdr guide.
- Add `ca-certificates` alongside `tzdata` in the existing production-stage `apt install` command. The observed official `debian:latest` snapshot `sha256:3cda3ca472ce45507a5109c6a3907093e24d9ae67d55954c9a07a45665dafba2` had `tzdata` and lacked a system CA bundle. Local Go verified the public sitemap TLS certificate. The production image needs its own trusted roots for the same verification.

## Make, Zed, and README

Makefile owns v2.15.0. `make setup-lint` creates the absolute repo-local `GOBIN` directory `.bin/golangci-lint/` and installs `github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.15.0`. Make `lint` depend on phony `setup-lint` so `make lint` provisions the current pin before invoking `.bin/golangci-lint/golangci-lint run`. Project setup should leave the pinned binary installed in this checkout. [v2.15.0 installation](https://github.com/golangci/golangci-lint/blob/v2.15.0/docs/content/docs/welcome/install/local.md)

Add root-scoped `/.bin/` and `/.zed/` to `.gitignore`. Place this local settings file in the ignored `.zed/settings.json` and keep it out of Git. The installed language server v0.0.12 runs the configured command from the Go module root for source files in this checkout. Use a single project-relative executable with the v2 JSON arguments. [v0.0.12 handler](https://github.com/nametake/golangci-lint-langserver/blob/v0.0.12/handler.go#L39-L99) · [Zed extension configuration](https://github.com/zed-extensions/golangci-lint#configuration)

```json
{
  "lsp": {
    "golangci-lint": {
      "initialization_options": {
        "command": [
          "./.bin/golangci-lint/golangci-lint",
          "run",
          "--output.json.path",
          "stdout",
          "--show-stats=false",
          "--output.text.path="
        ]
      }
    }
  },
  "languages": {
    "Go": { "language_servers": ["gopls", "golangci-lint"] }
  }
}
```

Add a brief English note to `README.md` and preserve the existing text. Cover `make setup-lint`, `make lint`, the repo-local binary path, and the Makefile version pin. Include a minimal copyable settings example using the project-relative path and standard v2 arguments above.

## GitHub Actions

Update the action references in `.github/workflows/main.yml` to `actions/checkout@v7.0.1`, `actions/setup-go@v7.1.0`, `golangci/golangci-lint-action@v9.3.0`, `docker/login-action@v4.8.0`, and `docker/build-push-action@v7.4.0`. Use `go-version-file: go.mod` in Go jobs. In the lint job run `make setup-lint`, append the absolute `.bin/golangci-lint` directory to `$GITHUB_PATH` for subsequent steps, and use `install-mode: none` with the action's `version` input omitted. Preserve `workflow_dispatch`, pushes to `main`, concurrency settings, `Lint → Test → Build`, Docker Hub secret references, and the lowercased repository name with the existing seven-character SHA and `latest` tags. Fix the existing SC2027, SC2086 and SC2129 shell findings while preserving the environment values. [setup-go v7.1.0 inputs](https://github.com/actions/setup-go/blob/v7.1.0/action.yml) · [lint action v9.3.0 installer](https://github.com/golangci/golangci-lint-action/blob/v9.3.0/src/install.ts) · [GitHub PATH command](https://docs.github.com/en/actions/reference/workflows-and-actions/workflow-commands#adding-a-system-path)

## Acceptance and verification

- Use offline sitemap fixtures for 200 XML, 404 HTML, non-200 valid XML, 200 HTML, 200 malformed XML, and a transport failure. Assert the URL and status or wrapped cause, preserve the selected order and home seed, and confirm no first purge or crawl on desktop initialization failure. Use read-only GET evidence for the public index and child status and roots as a separate check.
- With Go 1.27.4 in the scratch integration tree, run `go test ./...` and `go build -o "$scratch/lbcrawler" ./cmd/app`. Start with an absent `.bin/` in fresh scratch, run `make lint` directly, require exit 0, and confirm the resulting local binary reports v2.15.0. Leave the real checkout's `.bin/` intact. Record warning-only exclusion messages separately from diagnostics and configuration errors. Verify both root ignores, require `actionlint .github/workflows/main.yml` to exit 0, and simulate the lint job's `PATH` to confirm `command -v golangci-lint` resolves to the pinned local binary.
- Verify Zed's exact command from the module root with its JSON flags and the appended package directory argument. Capture stdout and stderr separately and confirm stdout decodes as the linter JSON result. Run the shared `check-zed-lsp.py` with `python3 <script> <checkout> clean`. It reads the actual project settings, starts the installed v0.0.12 server outside the checkout, sends `initialize` and `textDocument/didOpen` for `internal/app/app.go`, and requires an empty `textDocument/publishDiagnostics` for that file.
- Build the production image locally with `docker build --target production-stage -t "$scratch_image" "$scratch_context"`. Use the explicit, credential-free scratch integration tree as the Docker context. Require `docker run --rm --network none --entrypoint /bin/sh "$scratch_image" -c 'test -s /etc/ssl/certs/ca-certificates.crt'` to exit 0. Use a local tag and keep the real checkout out of the build context.
- Keep `.env` ignored and private. Verification excludes production CLI execution, blog crawling, Cloudflare, credentials, reading or copying `.env`, publishing, and live workflow triggers.
