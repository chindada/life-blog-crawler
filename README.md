# LIFE BLOG CRAWLER

## Docker

- Build

```sh
docker build -t maochindada/life-blog-crawler .
docker system prune --volumes -f
```

- Run

```sh
auth="Bearer xxxxxxx"
zone="zzzzzzz"
docker run --rm \
    --name lbcrawler \
    -e CLOUDFLARE_AUTH=$auth \
    -e CLOUDFLARE_ZONE=$zone \
    maochindada/life-blog-crawler:latest
```

- Stop

```sh
docker stop lbcrawler
docker system prune --volumes -f
```

```sh
docker rmi -f $(docker images -a -q)
```

## Local linting

Run `make setup-lint` to install the Makefile's pinned golangci-lint v2.15.0 at
`.bin/golangci-lint/golangci-lint`. Run `make lint` to install the pin as needed
and check the project. With Zed's golangci-lint extension installed, save this
example as `.zed/settings.json` in your checkout.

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
