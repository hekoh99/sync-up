# SyncUp Application and Repository Specification

[Function specification](function-specification-doc.md) is authoritative for
user-visible business policies. This document describes the implemented
Application and Repository layers. [Domain rules](domain-rules.md) describes
aggregate operations and value-object validation.

## 1. Implementation and Responsibilities

The core is implemented. Domain and Application code share `internal/scheduling`
while remaining separated by responsibility:

| Source | Responsibility |
|---|---|
| [service.go](../internal/scheduling/service.go) | Use-case coordination, Group-scope checks, query policies, and error propagation. |
| [dto.go](../internal/scheduling/dto.go) | Platform-independent response types and conversion from domain snapshots. |
| [repository.go](../internal/scheduling/repository.go) | Persistence contract required by the service. |
| [errors.go](../internal/scheduling/errors.go) | Shared domain/application errors. |
| Domain files | Session, AvailabilitySubmission, Availability, and TimeRange invariants. |
| [domain_layer_test.go](../internal/scheduling/domain_layer_test.go) | Domain tests, organized with comment sections. |
| [service_test.go](../internal/scheduling/service_test.go) | Application tests and test repositories, organized with comment sections. |

The SQLite implementation lives in `internal/persistence/sqlite`, with separate
repository and migration tests. Domain and Application code do not depend on
SQLite, GORM, messaging APIs, or transport-specific concepts. The service uses
exposed domain methods and accessors rather than modifying aggregate internals.

Messaging integration is pending: **Telegram first, followed by KakaoTalk**.
Both adapter packages and the bot entry point are scaffolds. Authentication,
current membership verification, platform event processing, and UI/UX are
adapter responsibilities, not implemented platform features of the core.

## 2. Service Dependencies and Validation Boundaries

`NewService(repository, now, generateID)` injects and checks the required
repository, `func() time.Time`, and `func() string` dependencies. Production wiring
provides the clock and globally unique ID generator; tests inject deterministic
functions. No Clock or IDGenerator interface is needed.

The service generates one ID per `CreateSession` request. Existing-ID collisions
return `Conflict`; the service does not automatically generate and retry another
ID. Callers must ensure IDs are globally unique and never reused after deletion.

The clock is used by `GetGroupSessions` for ordering, `GetCommonAvailability` for
temporal filtering, and `ConfirmSession` for eligibility. Confirmation obtains
its instant inside the repository update callback, refreshing it if the callback
is repeated. Related work in a single attempt uses one instant. Submission,
replacement, individual queries, Session details, time zone changes, withdrawal,
departure handling, and deletion do not consult the clock.

Application methods accept primitive IDs and domain value objects.
`NewTimeRange` validates bounds and normalizes instants to UTC;
`NewAvailability` rejects invalid ranges and normalizes their collection.
AvailabilitySubmission creation and reconstitution validate User ID, IANA time
zone, and nonempty Availability without rescanning already valid ranges.
Persistence reconstructs value objects through their constructors before
restoring submissions and Sessions.

Local-time parsing, including daylight-saving ambiguity and nonexistent local
times, belongs to adapters before they supply domain values.

## 3. Identity, Group Scope, and Trusted Events

Adapters authenticate requests, verify current Group membership, and supply
trusted Group IDs and requesting User IDs. An arbitrary supplied string is not
evidence of identity or membership. User-facing availability methods receive
the requester's User ID, not an arbitrary target user.

The Application layer checks that a retrieved Session belongs to the trusted
Group before exposing data or changing it. Update callbacks repeat this check
against authoritative state. Every current member has the permissions in the
function specification, including members without submissions; the creator has
no special authority. The core does not enumerate Group members or infer
membership from submissions.

`HandleMemberDeparture` is a separate trusted event entry point. A departed user
does not need current-member authorization for this system cleanup. Adapters
must establish event freshness and handle ordering, duplicates, rejoining, and
recovery before calling it. In particular, an old departure event must not
remove a post-rejoin submission. The core binds each invocation to one selected
Session ID; it does not track platform membership generations or verify event
freshness itself.

## 4. Implemented Use Cases

Every method takes `context.Context` first and returns an error. The table lists
remaining arguments in their implemented order. IDs, titles, and time zones are
strings; `availability` is an `Availability`, `selected` a `TimeRange`, and
`minimumDuration` an optional `*time.Duration`.

| Method | Arguments after context | Result in addition to error |
|---|---|---|
| `CreateSession` | `groupID, creatorID, title` | `SessionCreationDTO` |
| `GetSession` | `sessionID, groupID` | `SessionDetailsDTO` |
| `GetOpenSession` | `groupID` | `*SessionDetailsDTO`; nil if absent. |
| `GetOpenSessionRecoveryTargets` | None | Open Session Group IDs, Session IDs, and submitter IDs, for trusted recovery. |
| `GetGroupSessions` | `groupID` | `GroupSessionsDTO` |
| `UpdateTitle` | `sessionID, groupID, title` | None. |
| `UpdateTimeZone` | `sessionID, groupID, userID, timeZone` | None. |
| `GetMyAvailability` | `sessionID, groupID, userID` | `*AvailabilitySubmissionDTO`; nil if absent. |
| `SubmitAvailability` | `sessionID, groupID, userID, timeZone, availability` | Whether the successful write replaced an existing submission. |
| `WithdrawAvailability` | `sessionID, groupID, userID` | Whether the successful update removed a submission. |
| `HandleMemberDeparture` | `groupID, departedUserID` | Whether a submission was removed. |
| `HandleMemberDepartureFromSession` | `sessionID, groupID, departedUserID` | Whether a submission was removed from the specified Session. |
| `GetCommonAvailability` | `sessionID, groupID, minimumDuration` | `CommonAvailabilityDTO` |
| `ConfirmSession` | `sessionID, groupID, selected` | None. |
| `DeleteSession` | `sessionID, groupID` | None. |

### Creation and Queries

`CreateSession` constructs an Open aggregate and persists it through `Create`.
There is no creator time zone or automatic submission. The repository enforces
the Open Session limit atomically; a preflight lookup is not the uniqueness check.

`GetSession` retrieves one snapshot, verifies Group scope, and constructs details.
`GetOpenSession` uses `FindOpenByGroup` and constructs the same details DTO from
the returned snapshot. `(nil, nil)` is the valid absent-Open-Session result.
Neither method rereads data during DTO construction. Submissions in details
are ordered by User ID ascending and include their complete stored ranges.

`GetGroupSessions` retrieves all Group Sessions, validates their Group scope, and
returns an optional single Open summary and all Confirmed summaries. Its ordering
follows [the authoritative listing policy](function-specification-doc.md#group-sessions):
ongoing meetings first, upcoming meetings next by ascending start, then past
meetings by descending start. Ongoing meetings use ascending start; equal-start
ties within a category use Session ID ascending. One current instant classifies
the entire result. Multiple Open Sessions in repository results produce an
`Internal` consistency error with no partial result.

`GetMyAvailability` returns the requester's complete stored submission or
`(nil, nil)` when absent. Entirely past submissions are returned as present;
individual queries and Session details leave display filtering to adapters.

`GetOpenSessionRecoveryTargets` is a trusted internal query returning a snapshot
of every Open Session and its submitter IDs, including Sessions without submissions.
It does not enumerate members or establish their current membership.

### Title, Submission, and Time Zone Changes

`UpdateTitle`, `SubmitAvailability`, `UpdateTimeZone`, and
`WithdrawAvailability` run inside `SessionRepository.Update`. Each verifies the
Group and invokes the corresponding domain operation against current state.

Submission constructs and assigns a complete nonempty record, replacing the
user's previous time zone and ranges. Past and entirely past ranges remain
valid. Time zone updates require an existing submission and retain its UTC
instants. Withdrawal removes the entire submission and is a no-op when that
submission is absent from an Open Session. Removing the last submission leaves
the Session Open. All these mutations are rejected after confirmation.

`SubmitAvailability` returns whether the successful update replaced a
submission. Its result is meaningful only when no error is returned; callback
retries recompute it from the state used by the successful update.

`WithdrawAvailability` likewise reports whether the successful update removed
a submission. Its outcome is meaningful only when no error is returned and is
recomputed if the repository retries the update callback.

A missing target Session returns `NotFound`. None of these methods follows a
new Open Session if the requested Session was confirmed or deleted.

### Trusted Member Departure

`HandleMemberDeparture` performs one Open Session lookup, verifies its Group,
and binds an update to the returned ID. Inside the callback it checks Group
scope again, leaves a now-Confirmed Session unchanged, or invokes
`RemoveAvailability(departedUserID)` on the still-Open Session.

No Open Session or no applicable submission means no change. If the selected
Session was deleted before the update, its `NotFound` result is treated as a
no-op. The method never repeats lookup to target a replacement Open Session.
Other failures preserve their classifications and causes. This path is distinct
from voluntary withdrawal and does not grant users access to another person's
availability controls.

`HandleMemberDepartureFromSession` supports recovery against the exact inspected
Session ID. A missing or Confirmed target is a no-op, and a mismatched Group is
`Forbidden`. It returns whether removal occurred; `HandleMemberDeparture`
provides the same outcome after selecting the Group's Open Session. Results are
meaningful only on success and reflect the successful update attempt. Adapters
must still establish event freshness before either operation.

### Common Availability and Confirmation

`GetCommonAvailability` reads a consistent snapshot, checks Group scope, obtains
one instant, and calls the domain intersection. All existing submissions count,
including entirely past submissions. It then applies minimum-duration filtering:

- Nil minimum: one hour.
- Explicit zero: no duration filter.
- Negative: `InvalidInput`.
- Range duration equal to the minimum: included.

The result distinguishes absence of submissions, no current overlap, and overlap
excluded only by the duration filter. `HasCommonAvailability` describes current
or future overlap **before** duration filtering; it can be true with empty
`Ranges`. Temporal clipping never changes stored submissions.

`ConfirmSession` validates Group scope and calls `Session.Confirm` inside the
authoritative update, using a fresh instant for each execution attempt. It never
relies on a previously returned overlap query. The selection must fit current
or future common Availability, and the query's minimum duration does not apply.
Confirmation requires no requester submission, creator approval, or approval
from other members. Success persists Confirmed status and the selected range
atomically and frees the Group's Open Session slot.

### Permanent Deletion

`DeleteSession` gets the requested Session, checks its Group, and calls
`Delete` on that exact ID. Open and Confirmed Sessions are eligible regardless of
scheduled dates or requester submission status.

Group ID is immutable, and callers must never reuse Session IDs. Under that
contract, the Group check remains valid between lookup and deletion even if the
Session changes status. If another request deletes it first, deletion returns
`NotFound`; it does not switch to another Session. Repository deletion atomically
removes the aggregate and its child records. Repeated deletion also returns
`NotFound`.

## 5. DTO Contract

DTOs expose copied values rather than mutable aggregate internals. Instants are
UTC, with no platform formatting or display names.

| DTO | Fields and semantics |
|---|---|
| `TimeRangeDTO` | `Start`, `End`: UTC instants for a half-open range. |
| `SessionCreationDTO` | `SessionID`. |
| `AvailabilitySubmissionDTO` | `UserID`, `TimeZone`, `Ranges`: the complete stored submission. |
| `SessionDetailsDTO` | `SessionID`, `GroupID`, `CreatorID`, `Title`, `Status`, `Submissions`, optional `ConfirmedTime`. Used by both Session detail queries. |
| `OpenSessionSummaryDTO` | `SessionID`, `Title`. |
| `ConfirmedSessionSummaryDTO` | `SessionID`, `Title`, `ConfirmedTime`. |
| `GroupSessionsDTO` | Optional `Open` summary and ordered `Confirmed` collection. Nil Open means absence. |
| `CommonAvailabilityDTO` | `SubmissionCount`, `HasCommonAvailability` before duration filtering, and duration-filtered `Ranges`. |
| `OpenSessionRecoveryTarget` | `GroupID`, `SessionID`, and `SubmitterIDs` for one Open Session. |

`GetMyAvailability` returns an optional submission DTO rather than a submitted
flag or an empty-submission placeholder. The core exposes no Group roster,
member count, list of unsubmitted users, or per-user Session time zone when no
submission exists. Adapters decide how to present such absences.

## 6. Repository Contract

The implemented `SessionRepository` interface has these methods, each taking
`context.Context` first:

| Method | Behavior |
|---|---|
| `Create(session)` | Atomically inserts the aggregate without replacing an existing ID. Duplicate IDs and a second Open Session in the Group return `Conflict`. |
| `Get(id)` | Returns one isolated consistent snapshot; absence returns `NotFound`. |
| `FindByGroup(groupID)` | Returns all existing Group Sessions as isolated snapshots, including past Confirmed Sessions. Empty results are valid; repository ordering is unspecified. |
| `FindOpenByGroup(groupID)` | Returns the isolated Open Session snapshot, or `(nil, nil)` when absent. |
| `FindOpenSessionRecoveryTargets()` | Returns a consistent snapshot of Open Session IDs, Group IDs, and submitter IDs, including Sessions without submissions. |
| `Update(id, change)` | Loads current state, runs `change` on an isolated aggregate, and persists atomically. Missing IDs return `NotFound` without invoking the callback. Session ID and Group ID cannot change. |
| `Delete(id)` | Permanently deletes the Session, submissions, and ranges atomically. A missing ID returns `NotFound`. |

Callers supply globally unique IDs and never reuse deleted ones. The repository
rejects existing-ID collisions; ID generation and non-reuse are caller obligations.
No operation updates a Session through a moving Group-level Open Session pointer.

The contract requires:

- At most one Open Session per Group across creation and updates, with unlimited Confirmed Sessions.
- Concurrent changes to the same Session equivalent to valid sequential execution.
- No partial aggregate changes after callback, persistence, or deletion failures.
- No mutation of authoritative state through caller-owned or returned values.
- Updates never insert or recreate missing Sessions.
- An update committed before deletion is removed with the Session; an update executing after deletion returns `NotFound`.
- Different users' compatible writes preserve one another, while same-user submissions follow successful persistence order.

Repository callbacks may be re-executed under the interface contract. They must
not perform external side effects or retain mutable aggregate references.
Re-execution repeats Group and domain checks and refreshes time-dependent
validation. The SQLite implementation serializes writers and does not use an
application retry loop or optimistic version field.

## 7. SQLite Implementation

`sqlite.Open(path)` opens a database owner and applies the versioned migrations;
its `Close()` releases the connections. `:memory:` uses a private database and one connection.
File databases use WAL, an immediate-transaction writer connection, and a
read-only pool with deferred snapshot transactions. A busy timeout handles
ordinary lock contention.

The composition root constructs the Scheduling and Telegram repositories as
peers with `sqlite.NewSessionRepository(database)` and
`sqlite.NewChatRepository(database)`. They borrow the database's connections;
callers must stop using both repositories before closing the database. Telegram
identity and settings use a separate table and are not part of the Scheduling
repository interface. The Telegram package owns its repository interface.

The schema contains:

- `sessions`, indexed by Group ID, with a partial unique index on Group ID where status is Open.
- `availability_submissions`, keyed by `(session_id, user_id)`, storing the submission time zone and referencing its Session.
- `availability_ranges`, keyed by `(session_id, user_id, start)`, referencing that exact submission through a composite foreign key.

Foreign-key cascades remove ranges with a submission and remove all submissions
and ranges with a Session. There is no membership table, submitted column,
Cancelled state, or soft deletion.

Creation inserts the Session and all child records in one write transaction.
Update loads authoritative state inside an immediate transaction, invokes the
callback, updates the Session row, deletes its previous submission records, and
inserts the complete current submission/range collection. Deletion removes the
Session in one write transaction with cascades. Callback or storage failure
rolls back the whole operation. The unique index enforces the Open Session limit
even across separate repository connections.

Reads load aggregates in bounded batches from one transaction snapshot.
Persistence reconstructs TimeRanges, normalized Availability, submissions, and
then the Session through domain constructors and reconstitution functions.
Invalid stored data fails restoration rather than bypassing domain invariants.

Timestamps use native SQLite date-time columns in UTC. The repository restricts
persisted UTC years to 0000 through 9999; this is a storage restriction, not a
domain scheduling window. The initial Scheduling schema and subsequent versioned
migrations support fresh databases and upgrades from previously applied versions.
Unversioned legacy development schemas remain unsupported.

## 8. Errors and Observable Absence

Domain and Application failures share `Error`, containing `Kind`, `Op`,
`Message`, and optional `Cause`. It supports Go error unwrapping:
`errors.As` inspects classifications and `errors.Is` can inspect wrapped causes.
Classification never depends on matching message strings. Repository wrapping
preserves classified failures and their underlying causes; unclassified storage
failures become `Internal`.

| Kind | Meaning |
|---|---|
| `InvalidInput` | Invalid domain value or input, including an empty submission, invalid IANA zone, or negative query duration. |
| `NotFound` | Required Session or existing submission for a time zone change is absent. |
| `Forbidden` | A Session does not belong to the authorized Group. |
| `InvalidState` | A scheduling mutation is attempted after confirmation. |
| `Conflict` | Session ID collision, Group Open Session uniqueness violation, or an unresolved repository conflict. |
| `Internal` | Unexpected infrastructure failure or inconsistent repository query result. |

Absence of an Open Session or own submission is valid and returns nil without
error. Removal of a nonexistent submission from an Open Session is a no-op.
Withdrawal from a Confirmed Session is `InvalidState`, even when the submission
is absent. Missing required Sessions are `NotFound`; only trusted departure
handling suppresses a selected Session's concurrent deletion as a no-op.

Errors contain no transport codes. Adapters translate them into appropriate
messages without exposing internal causes or protected Session information.
Presentation must not let unauthorized callers distinguish inaccessible Sessions
from nonexistent ones. These message and transport policies remain adapter work.

## 9. Verification and Pending Adapter Design

Domain tests cover interval and submission validation, immutable values,
normalization, temporal calculations, replacement, removal, lifecycle, and
reconstitution. Service tests cover Group scope, DTO isolation, query policies,
absence, error causes, failed persistence, and requests racing with confirmation
or deletion. SQLite tests cover aggregate rollback, cascades, uniqueness,
concurrent writers, snapshot isolation, batching, timestamp precision, and schema
initialization. Run the complete suite with `make test`.

Core signatures, DTOs, error classifications, persistence schema, aggregate write
strategy, and SQLite concurrency control are implemented decisions. They are not
pending adapter design.

The integration plan is Telegram first, then KakaoTalk. Remaining adapter work
includes platform wiring, authenticated identity and Group verification,
membership-event detection and freshness/recovery, local-time interpretation,
commands and callbacks, calendar/input controls, conversation state, display
names, local formatting/filtering, messages, and notification delivery.

Concrete UI/UX choices, including input granularity, navigation, absent-submission
time zone presentation, confirmation/deletion interaction flows, and error text,
remain unresolved. They must preserve the function specification; they do not
introduce a Session membership roster, reversible confirmation, automatic
expiration, or approval requirements from other members.
