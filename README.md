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

Messaging integration is in progress: **Telegram first, followed by KakaoTalk**.
The Telegram development runtime receives updates through long polling and
checks user identity, membership, and group readiness for scheduling requests.
Members can browse Sessions, and group administrators can configure language and
notifications. The KakaoTalk adapter remains a scaffold.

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
make run    # Run the Telegram development bot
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
`.env` file. The bot reads `.env` from its current working directory at startup;
explicit environment variables take precedence over file values.
Use `make clean` to remove generated build artifacts.

To run the development bot, copy `.env.example` to `.env` and set
`TELEGRAM_BOT_TOKEN` in `.env`. Optionally set `SYNCUP_DATABASE_PATH` to the
SQLite database path; it defaults to `sync-up.sqlite3` in the current directory.
Then start the bot from the project root:

```sh
cp .env.example .env  # Run once, then edit .env to add the token.
make run
```

Stop the process with Ctrl-C or SIGTERM to drain accepted updates. This runtime
is for development only. In a group, `/start` and `/menu` display the menu
and allow members to browse existing Sessions; `/cancel` clears their active
input. Administrators can use `/language` and `/notifications` to change group
settings. Members can create Sessions, rename Open Sessions, delete Open
or Confirmed Sessions, and submit, edit, or withdraw availability. Availability
editing supports `/resume` and `/back`; unsubmitted edits remain in memory.
Session details also provide submitted and common availability views. Members
can confirm an Open Session from its common availability; confirmation is
irreversible. `/resume` and `/back` also work during confirmation.
It does reconcile existing Open Session submissions against current Telegram
membership at startup and after administrator access is restored. Observed
member departures can also remove Open Session submissions. Real Telegram
group verification of these behaviors remains pending.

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

Open the database with `sqlite.Open(path)` and construct the Scheduling and
Telegram repositories with `sqlite.NewSessionRepository(database)` and
`sqlite.NewChatRepository(database)`. The composition root closes the database
after both repositories stop using it. Opening initializes the schema
automatically; `:memory:` creates a private in-memory database shared by both
repositories. The SQLite driver requires a C compiler and CGO enabled.

The schema stores Sessions, availability submissions, their time ranges, and
Telegram chat identity and group settings in separate tables. An unexpected
Telegram migration mapping conflict stops the bot for investigation without
acknowledging the failed update.
There is no membership roster or submission-status column. A partial unique
index enforces the Open Session limit across concurrent writers. Updates and
deletion operate on a specific Session ID; updates never recreate missing
Sessions. Callers must supply globally unique IDs and never reuse deleted IDs.

Timestamps are stored in UTC using SQLite's native date-time format. Persisted
timestamps must have a UTC year from 0000 through 9999. Versioned migrations run
automatically, including upgrades from the initial Scheduling schema. Unversioned
development schemas are unsupported; use a new database file. The Telegram group
table stores the initial and current Chat IDs, language, and notification mode.
