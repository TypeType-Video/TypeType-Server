<div align="center">
  <img src="https://raw.githubusercontent.com/TypeType-Video/TypeType/main/assets/banner.svg" alt="TypeType" width="100%">
  <h1>TypeType Server</h1>
  <p>The TypeType server: extraction, API, and private user data.</p>
</div>

You want to know the current position of TypeType about AI ? Go check [this](https://github.com/TypeType-Video/TypeType/blob/dev/AI_TRANSPARENCY.md).

> [!NOTE]
> This is the server every TypeType instance should run. It replaces the Kotlin one, now archived in
> [TypeType-Server-Kotlin](https://github.com/TypeType-Video/TypeType-Server-Kotlin). Coming from it? Follow
> [Migrate to the Go server](https://typetype-video.github.io/Docs-TypeType/self-hosting/migrate-to-go).

TypeType-Server is a Go port of the Kotlin/Ktor server it replaces. It serves the same HTTP API, routes, and
JSON, reads the same environment variables, and uses the same PostgreSQL schema and Dragonfly keys, so the web, Android
and TV clients talk to it unchanged. It ships as one static binary with no C, in a distroless image.

## Responsibilities

| Area | Examples |
| --- | --- |
| Extraction | YouTube, Bilibili and NicoNico streams, search, trending, comments, and channels |
| Playback sessions | YouTube SABR sessions, formats, segments, seeks, and recovery state |
| User data | Accounts, history, subscriptions, playlists, favorites, progress, and settings |
| Imports | YouTube Takeout and PipePipe, NewPipe, Invidious, Piped, and LibreTube backups |
| Integrations | TypeType-Token, TypeType-Downloader, media proxying, OIDC, and notifications |
| Administration | Instance settings, users, sessions, allow lists, and bug reports |

YouTube token and decoder work stays in [TypeType-Token](https://github.com/TypeType-Video/TypeType-Token), and
download execution in [TypeType-Downloader](https://github.com/TypeType-Video/TypeType-Downloader).

## Stack

| Role | Technology |
| --- | --- |
| Language and runtime | Go 1.27, standard library HTTP server |
| Persistence | PostgreSQL through pgx |
| Cache | Dragonfly through the Redis protocol |
| Image | Static binary on distroless, non-root |
| Tests | `go test`, race detector, fuzzing against encoding/json |

## API contract

The server answers the contract of [TypeType-Server-Kotlin](https://github.com/TypeType-Video/TypeType-Server-Kotlin);
its OpenAPI files are vendored under [`api/`](api/) and every route of the Kotlin server is in the router.

## Development

Requirements:

- Go 1.27
- PostgreSQL and Dragonfly, for example from the [central stack](https://github.com/TypeType-Video/TypeType)

```sh
go build -o bin/typetype-server ./cmd/typetype-server
DATABASE_URL=jdbc:postgresql://127.0.0.1:5432/typetype DRAGONFLY_URL=redis://127.0.0.1:6379 \
  JWT_SECRET=change-me ALLOWED_ORIGINS=http://localhost:5173 bin/typetype-server
```

The server listens on `http://localhost:8080` by default. The container image builds with `docker build .`.

## YouTube session checks

Set `YOUTUBE_HEALTH_CHECK_ENABLED=false` on the server to skip YouTube playback checks at startup and
in the background. The default is `true`. With checks off, the server no longer renews sessions proactively
or checks periodically whether a block has lifted. A playback request can still trigger recovery.
This setting does not disable YouTube, subscription updates, or the server's `/health` endpoint.

## Checks

```sh
go vet ./...
go test -race ./...
CGO_ENABLED=0 go build ./cmd/typetype-server
```

Bug reports and feature requests belong in the [central issue tracker](https://github.com/TypeType-Video/TypeType/issues).

## License

TypeType-Server is licensed under [AGPL-3.0](LICENSE).
