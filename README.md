# Sync Up

SyncUp helps group chats find common meeting times across time zones. Each chat
is a Group with at most one Open Session and any number of Confirmed Sessions.
Current Group members have equal access without joining individual Sessions.
Members submit nonempty Availability; any member may permanently confirm a
current or future common time range or delete a Session.

## Documentation

- [Function specification](docs/function-specification-doc.md): authoritative business rules.
- [Project guide](docs/project-guide.md): feature overview and development status.
- [Domain rules](docs/domain-rules.md): target domain model and invariants.
- [Application service specification](docs/service-layer-rules.md): use cases, access control, persistence contracts, and testing requirements.

The design documents define the scheduling behavior and adapter boundaries.
The core domain, application use cases, and SQLite persistence are implemented;
messaging platform adapters remain under development.

Session identity and lifecycle now use Groups and irreversible confirmation.
Availability uses nonempty `AvailabilitySubmission` records; a record exists
only after submission and can be withdrawn while the Session is Open.
The repository enforces one Open Session per Group, retrieves the current Open
Session, and permanently deletes Sessions with their submissions. The application
provides Open Session retrieval, voluntary withdrawal, trusted member departure
handling, and Group-scoped deletion. Adapters authenticate members and validate
membership-event freshness before invoking these use cases.

SQLite stores availability submissions and their ranges in separate tables.
A submission row exists only for submitted availability; there is no membership
roster or submission-status column. Aggregate writes and deletion remain atomic.
A database unique index enforces the Open Session limit across concurrent writers.
A missing Session returns `NotFound` on update or deletion; updates never recreate
deleted Sessions. Session IDs must be globally unique and never reused.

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
timestamps must have a UTC year from 0000 through 9999. The schema is consolidated
into a single initial migration for fresh databases. Databases created with older
development schemas are unsupported; use a new database file.
