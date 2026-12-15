# SyncUp — Application Service Specification

[Function specification](function-specification-doc.md) is the source of truth for business behavior. This document defines the corresponding target application and persistence contracts. Existing code may still expose interfaces from the earlier model and must be adapted to these requirements.

## 1. Purpose and Organization

The Application layer coordinates scheduling use cases by retrieving domain objects, enforcing Group-scoped access, invoking domain operations, persisting changes, and returning results. It remains independent of messaging platforms, transport protocols, databases, and presentation details.

Domain and Application code reside in `internal/scheduling`, separated by responsibility. The application service uses exposed domain operations and read-only accessors rather than accessing mutable internals, even though both layers share a Go package.

- `service.go`: use case orchestration.
- `repository.go`: persistence interfaces derived from application requirements.
- `dto.go`: application response DTOs.
- `errors.go`: shared error types and classifications.
- Domain files: Session, Availability submissions, time ranges, and their business rules.
- Tests: domain invariants and application behavior, with separate repository contract coverage.

`AvailabilitySubmission` represents a user's complete nonempty Availability and time zone. Record existence indicates submission; there is no domain submission-status flag or Session membership roster. Members without submissions remain authorized through their Group membership.

## 2. Responsibilities and Dependencies

The application service is responsible for:

- Coordinating complete use cases through repository and domain operations.
- Enforcing access within the authenticated Group context.
- Distinguishing a member's voluntary withdrawal from a trusted Group departure event.
- Generating unique Session identifiers and obtaining the current instant when needed.
- Applying query defaults and constructing DTOs from consistent snapshots.
- Handling persistence failures and concurrent modifications.

Business rules belong in the domain. Atomicity, consistency, and Group-level Open Session uniqueness must be enforced by persistence.

Dependencies must be supplied and validated through constructor injection. The service may retain this conceptual structure:

```go
type Service struct {
    repository SessionRepository
    now        func() time.Time
    generateID func() string
}
```

The time provider is injected as `func() time.Time`; a separate Clock interface is unnecessary. Obtain one instant for related time-dependent work within an execution attempt, and obtain a new instant when retrying against newer state.

The identifier generator is injected as `func() string`, without depending on a particular identifier library or format. Tests may inject deterministic functions. Identifier collisions must never overwrite an existing Session.

### Repository Contract

The persistence abstraction must support:

- Creating a Session without replacing an existing ID and without allowing a second Open Session in its Group.
- Retrieving a Session by unique ID as an isolated, consistent snapshot.
- Retrieving every existing Session belonging to a Group, including past Confirmed Sessions.
- Retrieving the Group's Open Session, with absence represented as a valid result.
- Atomically updating a Session against its latest authoritative state.
- Permanently deleting a specific Session and its associated submissions atomically.
- Preserving isolation so caller-owned values or failed mutations cannot alter persisted state.
- Coordinating Group-level creation, confirmation, and deletion under concurrency.

Finding Sessions by submission identity or former Session participation cannot replace Group-scoped retrieval. A member may access every Session in their Group without having submitted Availability.

`SessionRepository.FindOpenByGroup` returns an isolated Open Session snapshot or `(nil, nil)` when none exists. `Delete` permanently removes a specific Session and its submissions atomically; a missing ID returns `NotFound`. Concurrent deletion and modification behave as a valid sequential execution: updates committed first are deleted with the Session, while updates executing after deletion return `NotFound` without invoking their callback. Updates never insert or recreate missing Sessions. Callers must generate globally unique Session IDs and never reuse deleted IDs.

The SQLite implementation enforces one Open Session per Group with a partial unique index, including creation and updates from separate connections. Duplicate Session IDs and Open Session uniqueness violations return `Conflict`. Confirmed Sessions have no Group-level count limit.

Other exact interface signatures and concurrency mechanisms remain implementation decisions. The Application layer must not depend on database-specific transactions, schemas, queries, or locking primitives. Every persistence implementation, including an in-memory repository, must satisfy the same guarantees.

## 3. Identity and Access Control

### Authenticated Group Context

External adapters establish the requesting user's identity and current Group membership. SyncUp does not maintain its own Group membership roster.

User-facing use cases receive a trusted user and Group context. Operations on an existing Session also receive its unique ID. The Application layer verifies that the retrieved Session belongs to the authorized Group before returning information or applying a change.

An arbitrary caller-supplied Group ID or user ID is not evidence of membership or identity. Adapters must prevent impersonation and access using stale membership context.

### Equal Permissions

All current Group members may:

- Create a Session and view all existing Group Sessions.
- Retrieve Session details, individual Availability, and common Availability.
- Submit, replace, or withdraw their own Availability while Open.
- Change an Open Session's title or confirm it.
- Delete an Open or Confirmed Session.

Submission status does not affect these permissions. The creator has no special privileges. A newly joined Group member immediately receives access; a departed member loses access, including to Confirmed Sessions whose submissions remain stored.

There are no Session-level join or leave use cases, and no confirmation revocation or cancellation use cases.

### Trusted Departure Events

A trusted Group departure event has a separate application entry point from voluntary withdrawal. It can identify the departing user without requiring that departed user to remain authorized as a current Group member.

Only the trusted event path may remove another user's submission for this purpose. It must not allow user-facing callers to withdraw someone else's Availability.

Adapters interpret membership events and handle delivery, duplication, ordering, and rejoin concerns. A stale departure event must not remove a submission made after rejoining. The adapter/application contract must preserve this guarantee; specific platform detection and recovery mechanisms are deferred until adapter implementation.

## 4. Inputs and Outputs

Application methods may accept primitive values and domain value objects such as `TimeRange` and `Availability`. Stateful entities must not substitute for retrieving current authoritative state.

Constructors own value-object invariants: `NewTimeRange` validates interval bounds, and `NewAvailability` rejects invalid ranges and normalizes the collection. Submission creation and reconstitution validate user identity, IANA time zone, and nonempty Availability without repeating range validation. Persistence must rebuild value objects through their constructors before restoring submissions.

Submission input includes a valid IANA time zone. Session creation does not require a time zone. Local-time interpretation, including ambiguous or nonexistent times during daylight saving transitions, belongs to adapters before values enter application use cases.

Structured results use application DTOs rather than exposing domain aggregates. DTOs must be independent of transport and display formats and must not expose mutable references to stored state.

Conceptual DTOs include:

- Session creation result: unique Session ID and any required Group context.
- Session details: Session ID, Group ID, creator ID, title, status, submissions, and confirmed range when present.
- Group Session summaries: the Open Session, if any, and all Confirmed Sessions, including historical ones.
- Individual Availability: an optional submission DTO containing User ID, time zone, and complete stored ranges, including past ranges. `nil` represents no submission.
- Common Availability: submission count or equivalent presence information, whether unfiltered current common Availability exists, and duration-filtered ranges.

No DTO may require a complete Group roster, total membership count, or enumeration of all unsubmitted users. The service can identify existing submitters and determine whether the requester has submitted, but it does not maintain membership records for users without submissions.

A member without a submission has no stored Session time zone. Any presentation fallback is an adapter concern.

Exact DTO fields and method signatures remain design decisions. State-changing use cases may return only an error when no additional result is needed.

## 5. Use Cases

The names below describe target use cases, not a claim that their current Go interfaces already match the specification. Every user-facing use case requires the authenticated context described above.

### 5.1 CreateSession

**Input:** Group context, creator user ID, and title.

1. Generate a unique Session ID.
2. Construct a new Open Session bound to that Group and creator.
3. Persist it with atomic Group-level Open Session uniqueness enforcement.
4. Return a creation DTO.

No creator time zone or Availability is created. Reject creation if the Group already has an Open Session. A preflight query alone cannot enforce uniqueness under concurrency.

There is no limit on Confirmed Sessions. Confirmation or deletion of the existing Open Session allows immediate creation of another.

### 5.2 GetSession

**Input:** Group context, requester ID, and Session ID.

1. Retrieve a consistent Session snapshot by ID.
2. Verify Group-scoped access.
3. Return details, including submissions and the confirmed range when present.

All current Group members can view individual submissions through these details or an equivalent dedicated query. Read access applies to both Open and Confirmed Sessions, regardless of submission status or scheduled dates.

### 5.3 GetGroupSessions

**Input:** Group context and requester ID.

Return all existing Sessions belonging to the Group:

- Its current Open Session, if any.
- Upcoming Confirmed Sessions.
- Ongoing Confirmed Sessions.
- Past Confirmed Sessions, including meetings ending at or before the current instant.

Exclude deleted Sessions and other Groups' Sessions. Do not filter by requester submission, Session age, or confirmed end time. An empty result is valid.

`GroupSessionsDTO.Open` is an optional single object: `nil` when no Open Session exists. Confirmed Sessions remain a collection. Multiple Open Sessions in the same Group are an internal consistency error; the query must fail without returning a partial result. Query formatting must not omit historical Sessions or mutate stored status.

Order Confirmed Sessions using one current instant for the query: ongoing meetings first, upcoming meetings by ascending start time, then past meetings by descending start time. Ongoing meetings use ascending start time. A meeting starting exactly now is ongoing; a meeting ending exactly now is past. Break equal-start ties within each category by Session ID in ascending order.

This replaces the earlier participant-based active-session query policy.

### 5.4 GetOpenSession

**Input:** Group context and requester ID.

Use `FindOpenByGroup` and return an optional `SessionDetailsDTO` from that consistent snapshot. `(nil, nil)` means the Group has no Open Session. Verify that a returned Session belongs to the authorized Group before constructing the DTO. The requester does not need an Availability submission.

Looking up the current Open Session for display does not authorize later mutations to follow a moving Group-level pointer. Once a user operation targets a Session, it remains bound to that Session ID.

### 5.5 UpdateTitle

**Input:** Group context, requester ID, Session ID, and new title.

Retrieve the authoritative Session, verify its Group, invoke the domain title operation, and persist atomically. Any current Group member may update an Open Session's title; a Confirmed Session's title is immutable.

### 5.6 GetMyAvailability

**Input:** Group context, requester ID, and Session ID.

1. Retrieve a consistent Session snapshot and verify Group access.
2. Find the requester's submission, if any.
3. Return submission presence, its time zone when present, and the complete stored ranges, including past portions.

Distinguish no submission from an existing submission whose ranges are entirely past. The latter remains submitted and returns all stored ranges. This query and individual submissions in Session details require no current instant or time-based filtering. Display filtering belongs to adapters. Queries do not modify stored data and remain available for Confirmed Sessions.

### 5.7 SubmitAvailability

**Input:** Group context, requester ID, Session ID, valid IANA time zone, and nonempty Availability.

Retrieve authoritative state, verify Group access, invoke the domain submission operation, and persist atomically. The Session must be Open.

Accept past, ongoing, and future ranges in both initial and replacement submissions. Submission does not depend on the current instant, including during retries. Retain the complete normalized collection without time-based rejection or clipping.

The first submission creates the user's record. Later submissions replace the complete submission, including its supplied time zone and ranges. Normalize duplicate, overlapping, and adjacent ranges. Reject empty submissions; use withdrawal to remove the record.

Retain stored ranges without automatic time-based pruning. Past portions are excluded from common Availability calculations and confirmation eligibility rather than deleted from stored submissions. There is no predefined scheduling date range.

The operation may modify only the requester's submission. Concurrent submissions by that user follow last-successful-write-wins, without overwriting other users' submissions or unrelated Session changes.

### 5.8 UpdateTimeZone

If a separate time zone update use case is exposed, it operates on the requester's existing Availability submission in an Open Session.

**Input:** Group context, requester ID, Session ID, and valid IANA time zone.

Verify access and current Session state, update through the domain, and persist atomically. Retain the UTC instants of previously selected ranges. The operation must not create a time-zone-only submission for an unsubmitted user or change a Confirmed Session.

The time zone may instead be supplied through complete submission replacement; exact interfaces remain deferred.

### 5.9 WithdrawAvailability

**Input:** Group context, requester ID, and Session ID.

Verify access, invoke the domain removal operation for the requester's own submission, and persist atomically against the latest Session state.

- The Session must be Open.
- Remove the entire record, including its time zone and ranges.
- A nonexistent submission is a no-op.
- The requester becomes unsubmitted and retains Group-based permissions.
- Removing the last submission does not delete or close the Session.
- Reject withdrawal from a Confirmed Session. A missing Session returns `NotFound`; do not redirect the request to the Group's replacement Open Session.

### 5.10 HandleMemberDeparture

**Input:** Group ID and departed User ID supplied through a trusted adapter path. Adapters establish event freshness, handle duplication and ordering, and reject stale departure events after rejoining before invoking this use case. The departed user does not need current member authorization.

1. Accept only the trusted event path and apply adapter-provided event validity guarantees.
2. Locate the applicable Open Session in that Group, if any.
3. Bind the removal to that Session's unique ID and validate its authoritative state.
4. Invoke the same domain removal operation used for voluntary withdrawal and persist atomically.

Look up the Open Session once and bind the atomic update to that Session ID. If no applicable Open Session or submission exists, make no changes. If deletion wins the race, treat the update's `NotFound` as a no-op without another lookup. If confirmation wins, leave the now-Confirmed Session's submissions unchanged. Other errors preserve their classifications and causes.

Do not redirect an in-flight removal to a replacement Session if the original Session is deleted or confirmed. Do not remove a submission made after the user rejoined because an old departure event arrived late. Rejoining does not restore a submission already removed.

The domain does not depend on event source or messaging platform; authorization and event interpretation remain outside it.

### 5.11 GetCommonAvailability

**Input:** Group context, requester ID, Session ID, and optional minimum duration.

1. Retrieve a consistent Session snapshot and verify Group access.
2. Resolve and validate the minimum duration.
3. Obtain the current instant.
4. Invoke the domain intersection calculation using all existing submissions, excluding past portions.
5. Apply the duration filter and construct the result from the same snapshot.

Duration policy:

- Omitted: one hour.
- Explicit zero: disable filtering.
- Negative: invalid.
- Equal to a result range's duration: include the range.

Distinguish no submissions, no current common Availability, common Availability entirely removed by the duration filter, and matching ranges. No submission means no common Availability. Existing submissions with entirely past ranges remain part of the intersection.

Users without submissions and users whose submissions were removed are excluded. No Group roster or list of all unsubmitted members is required. The service must not implement a separate overlap algorithm.

The filter is query-only and imposes no minimum confirmation duration.

### 5.12 ConfirmSession

**Input:** Group context, requester ID, Session ID, and selected valid TimeRange.

1. Retrieve the latest authoritative Session state and verify Group access.
2. Obtain the current instant for the successful execution attempt.
3. Invoke domain confirmation, validating the selected range against current or future common Availability.
4. Persist the selected range and Confirmed status atomically.

Any current Group member may confirm without submitting Availability or obtaining approval from the creator or other members. Not every Group member needs to submit.

The Session must be Open, common Availability must exist, and the selected range must be entirely contained in it. Do not trust a previously returned query result or apply the query minimum duration as a confirmation restriction.

Success permanently freezes the title, Availability, and confirmed range, and permits a new Open Session in the Group immediately. There is no reopening operation.

### 5.13 DeleteSession

**Input:** Group context, requester ID, and Session ID.

Any current Group member may permanently delete an Open or Confirmed Session in their Group, regardless of scheduled dates or their submission status.

Retrieve the requested Session by ID and verify its Group, then delete that exact ID through the repository. Group identity is immutable and Session IDs are never reused, so this authorization remains valid if the Session is modified before deletion. A missing Session, including one deleted concurrently after lookup, returns `NotFound`. Failed deletion must not leave partial data removal. Deletion is irreversible and creates no Cancelled state.

Deleting an Open Session frees the Group to create a new one. A request targeting the deleted ID must never affect a subsequently created Session.

## 6. Error Handling

Domain and Application code share a custom error type in the scheduling package:

```go
type Error struct {
    Kind    ErrorKind
    Op      string
    Message string
    Cause   error
}
```

It must implement `error` and standard unwrapping. Callers inspect classifications using `errors.As()` and underlying causes using standard Go mechanisms, including `errors.Is()` where applicable. Do not classify errors by matching message strings.

| Kind | Description |
|---|---|
| `InvalidInput` | Invalid input or domain value, including empty submissions or invalid time zones. |
| `NotFound` | A required resource does not exist. |
| `Forbidden` | The caller lacks authorization, including Group-scoped access. |
| `InvalidState` | An operation is prohibited by the current Session state. |
| `Conflict` | A conflicting operation or concurrent modification cannot be safely resolved, including an existing Open Session preventing creation. |
| `Internal` | Unexpected internal or infrastructure failure. |

Introduce additional classifications only for distinct caller handling needs, not for every validation rule. Preserve meaningful domain classifications and underlying causes when wrapping errors.

Failed domain operations must not be persisted; failed persistence must not be reported as success or leave partial changes. An absent Open Session, absent own submission, and removal of a nonexistent submission from an Open Session are valid results rather than required-resource errors.

Errors remain independent of HTTP or chatbot codes. Adapters translate them into safe user-facing messages without exposing infrastructure details or protected Session information. Externally presented errors must not allow unauthorized callers to distinguish inaccessible Sessions from nonexistent ones.

## 7. Concurrency and Consistency

All persistence implementations must guarantee:

- At most one Open Session per Group, including concurrent creation requests.
- Atomic Session changes and deletion, with no partial changes after failure.
- Outcomes equivalent to valid sequential execution for concurrent changes to the same Session.
- Confirmation against the latest persisted Availability.
- No submission, replacement, removal, or title change after confirmation.
- No unintended lost changes or mutation through returned snapshots and DTOs.
- Operations remain bound to their original Session ID after Group-level Open Session changes.

Compatible operations, such as different users submitting Availability or one submitting while another updates the title, should succeed when valid in sequence. Internal storage contention should be resolved transparently when safe.

Examples requiring authoritative revalidation:

- Concurrent creation in one Group cannot produce two Open Sessions.
- Two confirmations cannot both transition the same Open Session.
- If confirmation occurs before a submission or withdrawal, the latter fails because the Session is no longer Open.
- If a submission or removal occurs first, confirmation validates against the resulting submissions.
- If deletion occurs first, a pending update must not recreate the Session or mutate a replacement Session.
- A departure removal racing with confirmation cannot alter the Confirmed result.
- A delayed departure event cannot remove a post-rejoin submission.

For concurrent submissions by the same user, the last successfully persisted submission wins. Persistence order determines the result, not request arrival or editing-screen age. Each successful write must satisfy the then-current domain rules and preserve unrelated state.

Retries, if used, must be bounded, revalidate authorization and domain rules against current state, and obtain a fresh instant for time-dependent validation. Retry callbacks must not create external side effects or retain mutable authoritative references. If safe resolution is impossible, return an appropriate error.

Serialized updates, database transactions, pessimistic locking, or optimistic locking with retries may implement these guarantees. Their selection must not change observable business behavior.

## 8. Required Domain and Persistence Alignment

Implementation work must replace superseded behavior rather than preserve incompatible interfaces:

- Add Group identity to Sessions and enforce one Open Session per Group in persistence.
- Replace Session membership operations with submission records and Group-scoped authorization.
- Remove automatic creator participation and creator time zone requirements.
- Require nonempty submissions with per-submission IANA time zones.
- Provide one domain operation for complete Availability removal through both authorized application paths.
- Replace reversible confirmation and cancellation with permanent confirmation and permanent deletion.
- Replace participant-based active-session retrieval with Group-wide and current Open Session queries.
- Remove roster-based requirements to enumerate unsubmitted users.
- Update persistence mappings and migrations as needed to represent the revised model and deletion semantics.

Expose read-only accessors for Group identity, submissions, and confirmed time as needed for DTO construction. Returned collections must not expose mutable internal state. Use `Session.Submissions()` and `FindSubmissionByUserID()` for existing submissions; neither enumerates Group membership. Domain creation and reconstitution enforce identical submission validation. `RemoveAvailability()` removes a complete submission while Open, with a nonexistent submission treated as a no-op.

Keep UTC normalization, half-open interval semantics, range normalization, shared error handling, domain encapsulation, and infrastructure independence. Update affected tests to reflect the revised rules rather than retaining old lifecycle or submitted-empty expectations.

## 9. Testing Requirements

Application tests must work without a real database, messaging platform, system clock, or nondeterministic ID generator. Verify observable behavior rather than a particular locking technique. Domain tests cover business invariants and algorithms; each repository implementation must also pass persistence and consistency coverage.

### Use Cases and Access

- Successful orchestration, correct DTOs, deterministic identifiers and time, and persistence of changes.
- Equal read and modification access for current Group members with or without submissions.
- No creator privileges; creator access ends on Group departure.
- Newly joined members can access existing Open and Confirmed Sessions immediately.
- Cross-Group access and impersonation are rejected for reads and writes.
- Users cannot submit, modify, or withdraw another user's Availability through user-facing operations.
- Trusted departure processing is separate from member-authorized withdrawal.

### Session Lifecycle and Queries

- Creation creates an Open Session with Group ID, creator ID, and no submission or required time zone.
- A second Open Session is rejected; Confirmed Sessions have no count limit.
- Confirmation is irreversible and freezes title, submissions, and selected time.
- Confirmation and deletion each allow a new Open Session immediately.
- Open and Confirmed Sessions can be permanently deleted with their submissions, regardless of dates.
- Queries include the Open Session and upcoming, ongoing, and past Confirmed Sessions, including meetings ending exactly now.
- Queries exclude deleted Sessions and other Groups, and never filter by requester submission status.
- No Open Session and no own submission are valid results.
- Group queries return one optional Open Session and reject multiple Open Sessions as inconsistent state.
- Sessions are not automatically expired, deleted, or reopened; queries do not change status.

### Availability and Time Zones

- Nonempty first submissions create records; replacements replace the entire submission.
- Empty submissions and invalid IANA time zones are rejected without changes.
- Duplicate, overlapping, and adjacent ranges normalize correctly.
- Per-submission time zones can differ across Sessions; time zone changes retain UTC instants.
- Withdrawal removes both time zone and ranges, preserves member permissions, and allows resubmission.
- Nonexistent removal in an Open Session is a no-op; removal of the last submission preserves the Session.
- Submission, replacement, withdrawal, and time zone changes are rejected after confirmation.
- Past ranges can be submitted, replaced, persisted, and returned in individual queries and Session details. Common Availability calculations and confirmation eligibility continue to exclude past portions.
- Submission, replacement, and individual Availability queries do not consult the clock, including on retried submissions. Display filtering belongs to adapters.
- Existing entirely past submissions remain distinct from absent submissions.

### Departure Events

- Departure removes only the user's submission in the applicable Open Session.
- Confirmed Session submissions remain unchanged, while departed users lose access.
- No applicable Open Session or no submission produces no changes.
- Duplicate event handling is safe, and stale events preserve post-rejoin submissions.
- Rejoining does not restore removed Availability.
- Processing bound to one Session cannot remove Availability from a replacement Session.

### Common Availability and Confirmation

- Intersection includes all existing submissions and excludes absent or removed ones.
- No submissions and no overlap both produce no common Availability.
- Minimum duration defaults to one hour; explicit zero disables it; negatives fail; equal durations are included.
- Result conditions distinguish no submissions, no current overlap, duration-filtered emptiness, and matching ranges.
- Any current member can confirm without their own submission or unanimous approval.
- Confirmation rejects ranges outside current or future common Availability and uses the latest persisted submissions.
- Query duration filtering does not impose a confirmation minimum.

### Persistence, Errors, and Concurrency

- Duplicate IDs never overwrite existing Sessions.
- Concurrent creation cannot violate Group-level Open Session uniqueness.
- Different users' concurrent submissions preserve both records; same-user writes follow last-successful-write-wins.
- Compatible operations preserve unrelated changes.
- Confirmation, submission, removal, departure, and deletion races follow valid sequential outcomes.
- Stale operations against deleted IDs cannot mutate or recreate other Sessions.
- Failed operations preserve authoritative state and error classifications and causes.
- Returned snapshots, collections, and DTOs cannot mutate persisted state.
- Retried operations revalidate current rules and refresh time; unresolvable conflicts return errors.

## 10. Boundaries and Deferred Decisions

The Application layer must not implement platform authentication, membership event detection, conversation state, display names, calendar rendering, UI slot generation, local input interpretation, time formatting, message construction, notification delivery, or database-specific queries and schemas.

The adapter establishes identity and Group membership, receives and interprets membership events, handles platform delivery and ordering, and invokes the trusted departure use case. Platform-specific membership event detection and recovery remain deferred until adapter implementation, subject to the required stale-event protection.

Other deferred design decisions include exact service/repository signatures, DTO fields, concurrency technology, bounded retry strategy, error helpers, and identifier collision handling beyond preventing overwrites. These decisions must preserve the authoritative function specification.

Session membership rosters, confirmation revocation, cancellation states, automatic expiration or deletion, and participant-based active-only listing are outside the revised feature set. Availability editing-screen version checks are not required by last-successful-write-wins; this does not relax departure-event freshness requirements.

Implement only abstractions required by these use cases. Keep business validation in the domain, orchestration in the Application layer, and infrastructure outside both. Update affected tests and run domain, application, and persistence checks when implementing the revised behavior.
