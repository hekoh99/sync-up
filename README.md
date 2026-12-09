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
