# Sync Up

## Development

Install the Go version specified in `go.mod`. From the project root:

```sh
make run    # Run the bot
make build  # Build bin/sync-up
make test   # Run tests
```

For automatic rebuilds and restarts, install [Air](https://github.com/air-verse/air)
and make sure `$(go env GOPATH)/bin` is on your `PATH`:

```sh
go install github.com/air-verse/air@latest
make dev
```

Store local tokens and other secrets in environment variables or an ignored
`.env` file. The application does not automatically load `.env` files.
Use `make clean` to remove generated build artifacts.

The SQLite repository is opened with `sqlite.Open(path)` and initializes its
tables automatically. Close it when it is no longer needed. Use `:memory:` for
an in-memory database. The SQLite driver uses CGO, so building requires a C
compiler and CGO enabled.

SQLite stores timestamps in UTC using its native date-time format. Persisted
timestamps must have a UTC year from 0000 through 9999. Existing versioned
databases are upgraded automatically when their timestamps are in this range.
Existing unversioned databases are rejected without changes; create a new
database file or migrate their data explicitly.
