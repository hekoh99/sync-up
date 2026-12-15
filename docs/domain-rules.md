# SyncUp Domain Rules

[Function specification](function-specification-doc.md) is authoritative for
business behavior. This document describes the implemented domain in
`internal/scheduling`. [Application and Repository](service-layer-rules.md)
describes orchestration, persistence, and platform boundaries.

## Model and Ownership

| Concept | Implemented representation | Responsibility |
|---|---|---|
| Group | Immutable `Session.groupID` identifying an external chat room. | Scheduling boundary; membership is established by adapters. |
| Session | Aggregate containing identity, title, status, submissions keyed by User ID, and a confirmed range when applicable. | Lifecycle and changes to scheduling data. |
| AvailabilitySubmission | User ID, IANA time zone, and nonempty Availability. | One user's complete submission in a Session. |
| Availability | Immutable normalized collection of TimeRanges; an empty value is valid. | Intersection, containment, normalization, and temporal clipping for calculations. |
| TimeRange | Valid half-open interval of UTC instants. | Interval bounds, duration, and intersection. |

There is no domain Group membership roster, Session participation record, or
submitted flag. A submission's existence means the user has submitted. Domain
operations do not authenticate users or infer membership from stored submissions.

## Session Identity and Lifecycle

`NewSession(id, groupID, title, creatorID)` requires nonblank identity fields and
a nonblank title. It creates an Open Session with no submissions and no confirmed
range. Creation requires no time zone and grants the creator no special role.
Session ID and Group ID have read accessors and no mutation operations.

| Status | Allowed domain changes |
|---|---|
| `SessionOpen` | Change title; submit or replace Availability; change an existing submission's time zone; remove a submission; confirm. |
| `SessionConfirmed` | No scheduling-data changes. Reads remain available. Permanent deletion is a repository/application operation. |

`Open → Confirmed` is the only status transition. There is no revocation,
reopening, cancellation state, or automatic lifecycle change when a meeting ends
or the last submission is removed.

The repository, rather than one Session aggregate, enforces the cross-Session
invariant of at most one Open Session per Group. Confirmation and deletion free
the Group's Open Session slot. Confirmed Sessions have no Group-level count limit.

## TimeRange and Availability

`NewTimeRange(start, end)` requires `start < end` and normalizes both instants to
UTC. Ranges are half-open, `[start, end)`; touching boundaries do not overlap.
The zero TimeRange is invalid. Whether an otherwise valid range is past or
future is not an interval-validity restriction.

`NewAvailability(ranges)` rejects invalid ranges, copies its input, sorts by
start, and merges duplicates, overlapping ranges, and adjacent ranges. Empty
input and the zero Availability value are valid for calculations. Public
accessors do not expose mutable range slices.

Availability supports:

- `Ranges()`: a copy of the complete normalized collection.
- `IsEmpty()`: whether the collection has no ranges.
- `Intersect(other)`: the common normalized ranges.
- `Contains(selected)`: whether a valid selected range lies entirely within an available range.
- `From(now)`: a calculated view excluding ended ranges and clipping an ongoing range's start to `now` in UTC, without changing stored ranges.

There is no scheduling window, fixed slot size, local-time parser, or display
format in the domain. Adapters convert local input into unambiguous instants,
including handling daylight-saving transitions.

## AvailabilitySubmission

`NewAvailabilitySubmission(userID, timeZone, availability)` creates a complete
value. Its fields have read accessors; changes are made through Session methods
that replace the stored value.

Creation and reconstitution share these submission validations:

- User ID is nonblank.
- Time zone is a valid IANA identifier; empty identifiers and `Local` are rejected.
- Availability is nonempty.

Range validity and normalization belong to `NewTimeRange` and `NewAvailability`.
Submission constructors accept an already valid Availability value and do not
repeat its range validation. Persistence rebuilds value objects through those
constructors before restoring submissions. Same-package code and tests must not
bypass value-object invariants by constructing invalid private fields.

A nonempty submission may be entirely past. First submissions and replacements
retain all normalized ranges without consulting a clock, rejecting dates, or
clipping past portions. Empty calculation results remain valid even though an
empty submission is invalid.

## Session Operations

| Operation | Behavior |
|---|---|
| `SetTitle(title)` | Requires Open status and a nonblank title. |
| `SubmitAvailability(userID, timeZone, availability)` | Requires Open status. Constructs a complete valid submission before assigning it to the user's map entry. First submission creates the entry; resubmission replaces its time zone and all ranges. Failed validation leaves the existing entry intact. |
| `SetTimeZone(userID, zone)` | Requires Open status and an existing submission. Replaces the value with a validated time zone while preserving all UTC ranges. Absence returns `NotFound`; it creates no time-zone-only record. |
| `RemoveAvailability(userID)` | Requires Open status. Deletes the entire submission, including its time zone. A missing entry is a no-op. Removing the last entry preserves the Open Session. |
| `CommonAvailability(now)` | Intersects all existing submissions and returns only current and future portions. No submissions produces empty Availability. |
| `Confirm(selected, now)` | Requires Open status and a valid range wholly within `CommonAvailability(now)`. Atomically stores the selection and sets Confirmed status. |

Read accessors expose identity, title, status, and optional confirmed time.
`FindSubmissionByUserID` returns a submission value and presence boolean.
`Submissions()` returns values in an independent slice without guaranteeing order.
`SubmissionCount()` reads the map size without allocating that slice.

Submission existence does not grant authorization. `SetTitle` and `Confirm`
have no actor or participant parameter. The Application layer checks Group
scope, and adapters establish current membership and identify the requesting user.

## Common Availability and Temporal Policy

Every existing submission participates in the intersection. A submission whose
ranges are entirely past remains a submission and leaves no current common
Availability; it is not skipped as if absent. Removed submissions no longer
participate. Disjoint submissions also produce empty Availability.

Temporal clipping affects calculations only. Individual queries and Session
details expose complete stored submissions, including past ranges. Display
filtering belongs to adapters.

Minimum-duration filtering and its one-hour default belong to the Application
query, not the aggregate. A filter of zero disables it; negative query durations
are rejected by the service. The domain imposes no separate minimum confirmation
duration. Confirmation uses a current instant supplied by the service inside the
authoritative repository update.

## Withdrawal and Group Departure

Voluntary withdrawal and trusted Group departure both use `RemoveAvailability`.
The domain does not distinguish event sources or maintain a membership roster.

The Application layer authorizes voluntary withdrawal as the requesting user's
operation. For departure, it selects the Group's Open Session once, binds to that
ID, and checks the latest state before removal. If that Session has become
Confirmed or has been deleted, departure handling makes no change. It never
moves to another Open Session.

Adapters authenticate member actions and validate membership events, including
rejecting stale departure events after rejoining. Rejoining does not restore a
removed submission. These platform mechanisms are pending adapter work.

## Reconstitution

`AvailabilitySubmissionState` contains User ID, time zone, and Availability.
`ReconstituteAvailabilitySubmission` enforces the same submission invariants as
creation, including nonempty Availability and valid IANA time zone.

`SessionState` contains ID, Group ID, creator ID, title, status, submissions, and
optional confirmed time. `ReconstituteSession` validates:

- Nonblank Session ID, Group ID, creator ID, and title.
- Status is Open or Confirmed.
- Open Sessions have no confirmed range; Confirmed Sessions have a valid one.
- Every submission satisfies submission validation.
- Submission User IDs are unique within the Session.

Reconstitution copies the aggregate structure, adds no creator submission, and
does not execute lifecycle transitions or rerun current-time confirmation
eligibility. Historical confirmed times and entirely past submissions are
preserved. Invalid stored intervals are rejected while rebuilding the value
objects, before aggregate restoration.

## Boundaries and Errors

Domain failures use the shared scheduling `Error` type. Invalid values produce
`InvalidInput`, changes prohibited by status produce `InvalidState`, and a time
zone change without an existing submission produces `NotFound`. Underlying time
zone lookup causes remain available through standard Go error inspection.

Group-wide uniqueness, atomic persistence, deletion, and concurrent write
ordering belong to the repository. Query ordering, duration defaults, DTOs, and
Group-scope checks belong to the Application layer. Platform authentication,
membership verification, event freshness, conversation state, and presentation
belong to adapters, planned for Telegram first and KakaoTalk afterward. The
Domain depends on neither messaging APIs nor persistence technology.
