# SyncUp

SyncUp helps group chats schedule meetings across time zones. Each chat is a
Group with at most one Open Session and any number of Confirmed Sessions.
Current Group members have equal permissions without joining individual
Sessions. Members submit availability, and any current member can confirm a
common time or permanently delete a Session.

## Implementation Status

The Domain, Application, and SQLite Repository layers are implemented and tested.
They support Session creation and queries, availability submission and replacement,
submission time zone changes, voluntary withdrawal, trusted member departure
handling, irreversible confirmation, and permanent deletion. SQLite enforces one
Open Session per Group and persists aggregate changes atomically.

Messaging integration is pending: **Telegram first, followed by KakaoTalk**.
The adapter packages are scaffolds, and `cmd/bot` currently prints a startup
message rather than connecting to either platform. Adapters will authenticate
users, verify current Group membership, interpret local-time input, present
results, and validate membership-event freshness before calling the core.
Platform-specific commands, calendars, conversation flows, and other UI/UX
choices remain part of adapter design.

## Documentation

- [Function specification](docs/function-specification-doc.md): authoritative user-visible business policies.
- [Domain rules](docs/domain-rules.md): implemented domain model, invariants, and validation boundaries.
- [Application and repository specification](docs/service-layer-rules.md): implemented use cases, DTOs, persistence contracts, and adapter responsibilities.
- [Time zone search data and attribution](internal/timezone/README.md): local GeoNames search and data sources.

The function specification defines behavior. The Domain and Service documents
explain how the core implements it; they do not introduce separate policies.

## Development

Install the Go version specified in `go.mod`. From the project root:

```sh
make run    # Run the entry-point scaffold
make build  # Build bin/sync-up
make test   # Run all Go tests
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

## Refreshing Time Zone Search Data

Download `cities15000.zip`, `alternateNamesV2.zip`, `countryInfo.txt`, and
`admin1CodesASCII.txt` from the [GeoNames data exports](https://download.geonames.org/export/dump/).
From the project root, run the development utility with the downloaded paths:

```sh
go run ./tools/geonames \
  -cities /path/to/cities15000.zip \
  -alternates /path/to/alternateNamesV2.zip \
  -countries /path/to/countryInfo.txt \
  -regions /path/to/admin1CodesASCII.txt \
  -output internal/timezone/data/geonames.json.gz
```

The utility uses the Go installation's time-zone database. Record the source
hashes, download date, and Go version in the [data documentation](internal/timezone/README.md)
when updating the bundle; it also contains the required GeoNames attribution.

## SQLite Persistence

Open the repository with `sqlite.Open(path)` and close it when finished. Opening
initializes the schema automatically; `:memory:` creates a private in-memory
database. The SQLite driver requires a C compiler and CGO enabled.

The schema stores Sessions, availability submissions, and their time ranges.
There is no membership roster or submission-status column. A partial unique
index enforces the Open Session limit across concurrent writers. Updates and
deletion operate on a specific Session ID; updates never recreate missing
Sessions. Callers must supply globally unique IDs and never reuse deleted IDs.

Timestamps are stored in UTC using SQLite's native date-time format. Persisted
timestamps must have a UTC year from 0000 through 9999. The application has not
been deployed, and the schema uses one initial migration for fresh databases.
Older development schemas are unsupported; use a new database file.
