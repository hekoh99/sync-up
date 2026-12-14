# SyncUp

SyncUp is a chatbot designed to simplify group scheduling across time zones. Members submit Availability in local time, and the bot finds overlapping time ranges from existing submissions.

[Function specification](function-specification-doc.md) defines the authoritative business rules. [Domain rules](domain-rules.md) and [Application Service Specification](service-layer-rules.md) describe the corresponding target design.

## Planned Features

- Treat each group chat as a Group with at most one Open scheduling Session and any number of Confirmed Sessions.
- Give all current Group members equal access without separate Session registration or a SyncUp membership roster.
- Submit or replace nonempty Availability using a valid IANA time zone per submission; calculate and store time ranges in UTC.
- Handle local-time input and daylight saving time in messaging adapters.
- Calculate common Availability from all existing submissions, excluding past portions from common Availability queries. Individual Availability queries return complete stored submissions, with display filtering handled by adapters. Default common Availability queries to a one-hour minimum duration, with zero disabling the filter.
- Let members withdraw their own Availability from an Open Session. Remove a departing member's Open Session submission when a trusted departure event is processed, while preserving Confirmed Sessions and protecting submissions made after rejoining from stale events.
- Let any current Group member change an Open Session's title or permanently confirm a current or future common time range, without requiring their own submission or unanimous approval.
- Create a new Open Session immediately after the previous one is confirmed or deleted.
- List all Sessions in a Group, including past Confirmed Sessions, and allow members to delete Open or Confirmed Sessions permanently.
- Present times in local time through adapters, while keeping Domain and Application code independent of messaging platforms and persistence technologies.

## Tech Stack

- Go
- IANA Time Zone Database
- SQLite persistence
- KakaoTalk chatbot integration (planned)

## Development Status

Currently in early development. The documentation describes the revised target behavior; existing scheduling code and persistence still require alignment with the function specification. Platform-specific membership event detection and recovery mechanisms are deferred until adapter implementation.
