# SyncUp — Application Service Specification

## 1. Purpose

The application service coordinates scheduling use cases by retrieving domain objects, invoking domain operations, persisting state changes, and constructing results for callers.

The application service must remain independent of chatbot platforms, transport protocols, database technologies, and presentation details.

Its primary responsibility is use case orchestration, not the implementation of domain business rules.

## 2. Package Organization

The domain and application layers reside in the same `internal/scheduling` package. They are logically separated by their responsibilities rather than by Go package boundaries.

```text
internal/scheduling/
├── time_range.go
├── availability.go
├── participant.go
├── session.go
├── service.go
├── repository.go
├── dto.go
├── errors.go
└── service_test.go
```

- `service.go`: application service and use case orchestration.
- `repository.go`: repository interfaces required by the application service.
- `dto.go`: application-level response DTOs.
- `errors.go`: shared error types and classifications.
- `service_test.go`: application-level tests.

The domain model must not depend on application services, repositories, or application DTOs.

Although both layers share the same package, the application service must interact with domain objects through their exposed operations rather than directly accessing or modifying their internal state.

## 3. Responsibilities

The application service is responsible for:

- Retrieving and persisting sessions through repository interfaces.
- Invoking appropriate domain operations.
- Coordinating complete application use cases.
- Enforcing application-level read-access policies.
- Obtaining the current instant when required.
- Generating identifiers for newly created sessions.
- Applying application-level query conditions and defaults.
- Constructing response DTOs.
- Handling repository failures and concurrent modifications.

Business rules already enforced by the domain model must not be duplicated in the application service.

## 4. Dependencies

External dependencies must be supplied through constructor injection.

The service is expected to have the following structure:

```go
type Service struct {
    repository SessionRepository
    now        func() time.Time
    generateID func() string
}
```

Required dependencies must be validated during service construction.

### 4.1 Session Repository

The repository provides the persistence and retrieval operations required by application use cases.

The repository interface must be defined according to application requirements rather than the capabilities of a particular database technology.

Its contract must support:

- Creating new sessions without overwriting existing sessions.
- Retrieving sessions by identifier.
- Persisting session state changes.
- Retrieving sessions associated with a current participant for active session queries.
- Maintaining consistency during concurrent operations.
- Preventing lost updates and unintended state changes.
- Preventing failed operations from modifying authoritative persisted state.

The exact repository interface must be derived from the application use cases.

The application service must not depend on database-specific transactions, queries, schemas, or locking primitives.

### 4.2 Current Time Provider

```go
now func() time.Time
```

The current time provider supplies the current instant for time-dependent use cases.

The application service must obtain the current instant and pass it explicitly to relevant domain operations.

When multiple time-dependent operations are performed against the same session state within a single execution attempt, they must use the same instant.

If an operation is retried against a newer session state, the current instant must be obtained again.

Production code may inject `time.Now`, while tests may inject a function returning a fixed instant.

A dedicated Clock interface is not required.

### 4.3 Identifier Generator

```go
generateID func() string
```

The identifier generator supplies identifiers for newly created sessions.

The application service must not depend on a specific identifier format or generation library, such as UUID or ULID.

The repository must prevent duplicate identifiers from overwriting existing sessions.

Tests may inject a function returning predictable identifiers.

A dedicated IDGenerator interface is not required.

## 5. Service Input and Output

### 5.1 Input Types

Application service methods may accept primitive values and domain value objects directly.

Acceptable domain inputs include:

- `TimeRange`
- `Availability`

External adapters may construct these value objects using their domain constructors before invoking application services.

Domain value objects remain responsible for enforcing their own invariants.

Separate input DTOs are not required unless a concrete use case introduces a need for them.

Stateful domain entities and aggregates, such as `Participant` and `Session`, must not be accepted as substitutes for retrieving the current authoritative state.

The application service must retrieve the relevant session through its repository.

### 5.2 Output Types

Application service methods must return application-level DTOs when returning structured scheduling information.

Domain entities and aggregates must not be exposed directly to external adapters.

DTOs must:

- Contain only information required by the corresponding use case.
- Remain independent of chatbot platforms and presentation formats.
- Represent the result of a particular operation or query.
- Avoid exposing mutable references to internal domain state.
- Allow the domain model to evolve without unnecessarily affecting external adapters.

Separate DTOs may be defined for:

- Session creation results.
- Session details.
- Participant availability.
- Common availability.
- Active session summaries.

State-changing operations that do not require additional response data may return only an error.

Exact DTO structures and field definitions will be determined during application service design.

## 6. Access Control

### 6.1 Read Access

Only current participants of a session may retrieve its information.

All current participants have equal read access, regardless of whether they have submitted their availability.

Participants may retrieve:

- Session details.
- Participant identities and time zones.
- Individual participant availability.
- Participant submission statuses.
- Common availability.
- Unsubmitted participant information.
- Confirmed meeting information.

Non-participants must not be permitted to retrieve session information.

The creator has no special read privileges and loses read access upon leaving the session.

Read access is not restricted solely because a session is confirmed or cancelled.

### 6.2 Modification Access

Modification permissions and session lifecycle restrictions are enforced by the domain model.

The application service must invoke the appropriate domain operation rather than duplicate these rules.

### 6.3 Joining a Session

Joining a session is an exception to the existing membership requirement.

A non-participant may submit a join request without first retrieving session details.

The domain model determines whether the join operation is permitted.

This exception must not grant general read access to non-participants.

### 6.4 Caller Identity

External adapters are responsible for authenticating users and establishing their identities.

The application service receives the authenticated user's identifier and applies session-specific authorization rules.

A caller must not be allowed to impersonate another participant by supplying an arbitrary user identifier.

## 7. Use Cases

### 7.1 CreateSession

Creates a new scheduling session.

**Input**

- Creator user ID
- Session title
- Creator's time zone

**Processing**

1. Generate a new session identifier.
2. Create a session using the domain constructor.
3. Persist the newly created session.
4. Return the creation result as a DTO.

The creator is automatically registered as a participant by the domain model.

Creating a session must not overwrite an existing session.

### 7.2 GetSession

Retrieves detailed session information.

**Input**

- Session ID
- Requesting user ID

**Processing**

1. Retrieve the session.
2. Verify that the requester is a current participant.
3. Construct and return a session details DTO.

The result includes relevant session information, such as:

- Session ID
- Title
- Creator ID
- Session status
- Participant information
- Participant submission statuses
- Confirmed time range, when applicable

Individual participant availability must be accessible to all current participants, either through this use case or through a dedicated query.

Non-participants must not receive session details.

### 7.3 GetActiveSessions

Retrieves sessions that currently require the requesting user's attention or management.

This use case includes both ongoing scheduling activities and confirmed meetings that have not yet ended.

It is not a general-purpose session history query.

**Input**

- Requesting user ID

**Processing**

1. Obtain the current instant.
2. Retrieve relevant sessions in which the requester is currently a participant.
3. Apply the active session inclusion rules.
4. Separate open sessions from confirmed sessions.
5. Apply the relevant ordering policies.
6. Return active session summary DTOs.

**Inclusion Rules**

| Session Status | Inclusion Condition |
|---|---|
| Open | The requester is a current participant. |
| Confirmed | The requester is a current participant and the confirmed end instant is strictly after the current instant. |
| Cancelled | Never included. |

Sessions in which the requester is no longer a participant must not appear in the result.

Open sessions must not be excluded based on their age or the availability of their participants.

Open sessions have no confirmed meeting time and are not subject to automatic expiration.

Confirmed meetings that have already started but have not yet ended must remain included.

Confirmed meetings whose end instant is equal to or earlier than the current instant must be excluded.

These query conditions must not modify the underlying session status.

**Result Organization**

Open and confirmed sessions should be returned as separate collections.

The expected conceptual result structure is:

```go
type ActiveSessionsDTO struct {
    Open      []OpenSessionSummaryDTO
    Confirmed []ConfirmedSessionSummaryDTO
}
```

Open session summaries should provide information relevant to ongoing scheduling, such as:

- Session ID
- Title
- Participant count
- Submitted participant count
- Requesting participant's submission status

Confirmed session summaries should provide information relevant to confirmed meetings, such as:

- Session ID
- Title
- Participant count
- Confirmed time range
- Requesting participant's display time zone

Exact summary fields will be determined during DTO design.

**Ordering Policy**

Confirmed sessions must be ordered by confirmed start instant in ascending order.

The ordering policy for open sessions remains to be determined. Prioritizing sessions in which the requester has not submitted availability may be considered.

**Scope**

A general-purpose `ListSessions` use case and a separate `GetUpcomingMeetings` use case are not required.

Historical session listing is outside the current scope.

### 7.4 JoinSession

Registers a user as a participant of an existing session.

**Input**

- Session ID
- User ID
- Participant's time zone

**Processing**

1. Retrieve the session.
2. Invoke `Session.Join()`.
3. Persist the updated session.

Duplicate membership and session lifecycle restrictions are enforced by the domain model.

A newly registered participant begins with an unsubmitted availability state.

A returning participant must not recover availability removed during a previous departure.

### 7.5 LeaveSession

Removes a participant from a session.

**Input**

- Session ID
- User ID

**Processing**

1. Retrieve the session.
2. Invoke `Session.Leave()`.
3. Persist the updated session.

The domain model removes the departing participant's availability.

The session must not be automatically cancelled or deleted when its last participant leaves.

The departing participant loses read access to the session.

### 7.6 UpdateTitle

Changes the title of a session.

**Input**

- Session ID
- Requesting user ID
- New title

**Processing**

1. Retrieve the session.
2. Invoke `Session.SetTitle()`.
3. Persist the updated session.

Title validation, modification permissions, and lifecycle restrictions are enforced by the domain model.

### 7.7 UpdateTimeZone

Changes a participant's display time zone.

**Input**

- Session ID
- User ID
- New time zone

**Processing**

1. Retrieve the session.
2. Invoke `Session.SetTimeZone()`.
3. Persist the updated session.

Changing a participant's time zone must not change previously registered availability instants.

### 7.8 GetMyAvailability

Retrieves the requesting participant's current and future availability.

**Input**

- Session ID
- User ID

**Processing**

1. Retrieve the session.
2. Verify that the requester is a current participant.
3. Obtain the current instant.
4. Invoke `Participant.AvailabilityFrom()`.
5. Return an availability DTO containing the resulting ranges and submission status.

The result must distinguish between:

- Availability that has not been submitted.
- Submitted availability with no remaining available time.
- Submitted availability containing current or future ranges.

Past portions of availability must be excluded from the returned ranges.

The query must not modify stored availability.

### 7.9 SubmitAvailability

Replaces a participant's registered availability.

**Input**

- Session ID
- User ID
- Valid `Availability` value object

**Processing**

1. Retrieve the session.
2. Invoke `Session.SubmitAvailability()`.
3. Persist the updated session.

Submission replaces the participant's entire availability collection rather than applying incremental changes.

Empty availability submissions are permitted and must remain distinguishable from an unsubmitted state.

Past time ranges must not cause submission rejection.

Submitted availability must be stored without time-based clipping. Past portions are excluded when availability is queried or used for common availability calculations.

This use case does not require access to the current time.

Submitting availability must not modify another participant's availability or unrelated session information.

Concurrent submissions must follow the policies defined in the Concurrency and Consistency section.

### 7.10 GetCommonAvailability

Retrieves common availability among participants who have submitted their availability.

**Input**

- Session ID
- Requesting user ID
- Optional minimum duration

**Processing**

1. Retrieve the session.
2. Verify that the requester is a current participant.
3. Resolve and validate the minimum duration condition.
4. Obtain the current instant.
5. Invoke `Session.CommonAvailability()`.
6. Apply the minimum duration filter.
7. Retrieve unsubmitted participant IDs using `Session.UnsubmittedUserIDs()`.
8. Construct and return a common availability DTO.

All returned information must be derived from the same consistent session state.

**Minimum Duration Policy**

- The default minimum duration is one hour.
- An explicitly provided zero duration disables duration filtering.
- Negative durations are invalid.
- Ranges whose duration equals the minimum duration must be included.

The input representation must distinguish an omitted minimum duration from an explicitly provided zero duration.

Minimum duration is an application-level query condition. It is not a persistent session property or a domain-level confirmation restriction.

**Result Semantics**

The result must allow callers to distinguish between:

- No participant has submitted availability.
- Participants have submitted availability, but no common availability exists.
- Common availability exists, but no range satisfies the minimum duration condition.
- Common availability satisfying the requested condition exists.

Unsubmitted participants are excluded from common availability calculations but must be identified in the query result.

Submitted-empty availability must remain part of the calculation.

The application service must not implement its own overlap calculation algorithm.

### 7.11 ConfirmSession

Confirms a selected meeting time.

**Input**

- Session ID
- Requesting user ID
- Selected `TimeRange` value object

**Processing**

1. Retrieve the latest authoritative session state.
2. Obtain the current instant.
3. Invoke `Session.Confirm()`.
4. Persist the confirmed session.

The selected range must be fully contained within the current or future common availability of submitted participants.

This validation is performed by the domain model.

Minimum duration query filtering must not restrict confirmation.

**Unsubmitted Participants**

The presence of unsubmitted participants must not prevent confirmation.

External adapters must inform users about missing submissions before users choose to confirm a meeting when the preceding query identifies unsubmitted participants.

The application service provides the necessary information through its query results.

Missing submissions must not become a mandatory confirmation restriction.

**State Consistency**

Membership and availability may change between a common availability query and the subsequent confirmation request.

Confirmation must not rely solely on previously returned query results.

The selected range and all applicable domain rules must be evaluated against the authoritative session state used for the successful update.

The exact user notification policy for changes to unsubmitted participants between the initial warning and final confirmation remains to be determined.

### 7.12 RevokeConfirmation

Reopens a confirmed session.

**Input**

- Session ID
- Requesting user ID

**Processing**

1. Retrieve the session.
2. Invoke `Session.RevokeConfirmation()`.
3. Persist the updated session.

Revoking confirmation clears the confirmed meeting time and returns the session to the open state.

Previously submitted participant availability must remain unchanged.

The session becomes eligible for inclusion in active session queries as an open session.

### 7.13 CancelSession

Cancels a session.

**Input**

- Session ID
- Requesting user ID

**Processing**

1. Retrieve the session.
2. Invoke `Session.Cancel()`.
3. Persist the updated session.

Cancellation is a session state transition, not a deletion operation.

The cancelled state is terminal.

Cancelled sessions must no longer appear in active session queries.

## 8. Error Handling

### 8.1 Shared Custom Error Type

The scheduling package must define a shared custom error type used consistently by the domain and application layers.

Errors should provide sufficient information for programmatic handling and debugging without introducing unnecessary classification complexity.

The initial error structure is expected to contain:

```go
type Error struct {
    Kind    ErrorKind
    Op      string
    Message string
    Cause   error
}
```

- `Kind`: programmatically identifiable error classification.
- `Op`: operation in which the error occurred.
- `Message`: descriptive information about the failure.
- `Cause`: underlying error, when applicable.

The error type must implement Go's `error` interface and support standard error unwrapping.

Callers should be able to inspect error classifications using `errors.As()`.

Underlying errors must remain accessible through standard Go error inspection mechanisms, including `errors.Is()` where applicable.

Error classification must not depend on matching error message strings.

### 8.2 Error Classifications

The initial classifications are:

| Kind | Description |
|---|---|
| `InvalidInput` | Invalid input or domain value |
| `NotFound` | Requested resource does not exist |
| `Forbidden` | Caller is not authorized to perform the operation |
| `InvalidState` | Operation is not permitted in the current domain state |
| `Conflict` | Concurrent modification or conflicting operation that cannot be safely resolved |
| `Internal` | Unexpected internal or infrastructure failure |

Additional classifications should be introduced only when callers need to handle a failure differently.

A separate error code must not be introduced for every individual validation rule.

Descriptive messages and underlying causes should provide detailed debugging information without unnecessarily expanding the classification system.

### 8.3 Error Propagation

- Domain errors must retain their meaningful classifications when propagated through the application service.
- Repository errors must be appropriately classified.
- Underlying error information must be preserved when wrapping errors.
- Failed domain operations must not be persisted.
- Failed persistence operations must not be reported as successful use cases.
- Failed updates must not leave partially modified authoritative state.

### 8.4 External Error Presentation

Domain and application errors must remain independent of transport-specific concepts, such as HTTP status codes or chatbot response codes.

External adapters are responsible for translating error classifications into appropriate user-facing responses.

Internal error messages and underlying infrastructure errors must not be exposed directly to users.

Error presentation must not disclose protected session information to unauthorized callers.

Unauthorized read requests must not reveal protected session details or allow callers to distinguish existing inaccessible sessions from nonexistent sessions through externally presented errors.

## 9. Concurrency and Consistency

### 9.1 General Principles

Multiple users may perform operations against the same session concurrently.

The application service and repository must ensure that:

- Successful changes are not unintentionally lost.
- Independent and compatible operations can all succeed.
- Domain invariants remain valid after concurrent operations.
- Authorization and lifecycle restrictions are evaluated against the authoritative state used for the update.
- Failed operations do not partially modify persisted state.
- Read operations return internally consistent results.

Storage-level contention must not automatically be treated as a business-level conflict.

### 9.2 Compatible Concurrent Operations

Concurrent operations that can be validly executed in sequence should be allowed to succeed.

Examples include:

- Different participants submitting their availability.
- Different participants joining the same open session.
- One participant submitting availability while another changes their time zone.
- One participant submitting availability while another changes the session title.

The implementation must not unnecessarily reject these operations solely because they target the same session.

Internal contention should be resolved transparently whenever it can be resolved safely.

### 9.3 Incompatible Concurrent Operations

Some operations may change whether another operation remains valid.

Examples include:

- Two participants attempting to confirm the same open session.
- A participant submitting availability while another confirms the session.
- A participant joining while another cancels the session.

The outcome must be consistent with a valid sequential execution of the operations.

If an operation becomes invalid because another operation has already changed the session state, the operation must fail with an appropriate error.

For example:

- Two concurrent confirmation requests cannot both successfully transition the same open session to a confirmed state.
- If confirmation occurs before an availability submission, the submission must fail because the session is no longer open.
- If an availability submission occurs before confirmation, confirmation must be validated against the updated availability.
- If cancellation occurs before a join operation, the join operation must fail.

The user must be informed when the requested operation cannot be completed.

### 9.4 Concurrent Availability Submissions by the Same Participant

Availability submissions follow a Last Write Wins policy for the same participant.

- The last successfully persisted submission becomes the participant's authoritative availability.
- Successful persistence order determines the final result, rather than request creation time or arrival time.
- An older editing screen does not, by itself, make a submission invalid.
- Each submission replaces only the submitting participant's availability.
- A submission must never overwrite another participant's availability or unrelated session changes.
- Every successful submission must satisfy the applicable domain rules at the time of its authoritative update.

Participant-specific version checks and stale editing screen detection are not required.

Internal versioning may still be introduced as part of the persistence implementation.

Intentional replacement of the same participant's availability must be distinguished from unintended lost updates affecting other participants or unrelated session state.

### 9.5 Conflict Resolution

Internal concurrency conflicts should be resolved transparently whenever doing so is safe and consistent with the defined business policies.

If a conflict cannot be safely resolved, the application service must return an appropriate error.

If an operation is re-executed against a newer session state, all relevant domain validations must be performed again.

Any time-dependent validation must use a newly obtained current instant.

Automatic retries, if introduced, must be bounded.

Retries must not bypass domain validation, duplicate unintended side effects, or violate the defined Last Write Wins policy.

### 9.6 Implementation Independence

This specification defines required consistency guarantees and observable behavior rather than a particular concurrency control technology.

Possible implementation mechanisms include:

- Serialized updates.
- Database transactions.
- Pessimistic locking.
- Optimistic locking with safe retries.

The concrete mechanism will be selected during repository design.

## 10. Required Domain Layer Changes

The following changes must be applied to the existing domain model to support the application layer.

### 10.1 Participant Enumeration

Add the following method to `Session`:

```go
func (s *Session) Participants() []Participant
```

The method must:

- Return all current participants.
- Return an empty collection when the session has no participants.
- Return participant values without exposing the internal participant map.
- Avoid exposing mutable references that allow callers to modify session state indirectly.

The application service must use this method when constructing DTOs that require participant information.

The application service must not access `Session.participants` directly.

The method does not need to guarantee a particular participant ordering. Ordering required by a use case may be applied by the application service.

### 10.2 Shared Error Handling

Replace existing `errors.New()` calls in the domain model with the shared custom error type defined in the Error Handling section.

The implementation must:

- Assign appropriate error classifications to existing domain failures.
- Preserve the original meaning of each error.
- Preserve existing domain validation and authorization behavior.
- Preserve underlying errors when applicable.
- Update affected domain tests to verify error classifications rather than relying on error message matching.

The shared error type must remain independent of application services, repository implementations, and external transport protocols.

### 10.3 Domain Encapsulation

The application service must use exposed domain operations and accessors when interacting with domain objects.

Additional read-only accessors may be introduced when required for DTO construction or application-level queries.

Such accessors must not expose mutable internal state or introduce application-specific business logic into the domain model.

### 10.4 Constraints

All required domain changes must:

- Preserve existing business rules and invariants.
- Preserve the distinction between unsubmitted and submitted-empty availability.
- Preserve the existing session lifecycle.
- Preserve participant permissions.
- Preserve existing time range and availability semantics.
- Avoid introducing dependencies on application services, repositories, or DTOs.
- Avoid unrelated domain refactoring.

## 11. Testing

The application service must be testable without a real database, chatbot platform, external identifier generator, or system clock.

Tests must cover application orchestration, access control, query policies, persistence behavior, and consistency guarantees.

### 11.1 Use Case Execution

- Successful execution of each use case.
- Correct invocation of domain operations.
- Correct construction of response DTOs.
- Predictable identifier generation.
- Deterministic time-dependent operations.
- Correct persistence of successful changes.

### 11.2 Access Control

- Current participants can retrieve session information.
- Unsubmitted participants have the same read access as submitted participants.
- Non-participants cannot retrieve protected session information.
- Former participants lose read access after leaving.
- The creator has no special read privileges after leaving.
- Non-participants can attempt to join an open session.
- Cancelled and confirmed sessions remain readable by current participants.

### 11.3 Active Session Queries

- Open sessions associated with the requester are included.
- Open sessions are not excluded based on age.
- Open sessions are included regardless of participant submission status.
- Future confirmed meetings are included.
- Confirmed meetings currently in progress are included.
- Confirmed meetings ending exactly at the current instant are excluded.
- Confirmed meetings that have already ended are excluded.
- Cancelled sessions are excluded.
- Sessions in which the requester is not a current participant are excluded.
- Open and confirmed sessions are returned as separate collections.
- Confirmed sessions are ordered by confirmed start instant.
- Revoking confirmation makes the session eligible as an open session.
- Cancelling a session removes it from active session query results.
- Active session queries do not modify stored session status.

### 11.4 Availability and Query Policies

- Past availability portions are excluded from relevant query results.
- Submissions containing past ranges are accepted and stored without clipping.
- Unsubmitted and submitted-empty availability remain distinguishable.
- Minimum duration defaults to one hour.
- Explicit zero duration disables filtering.
- Negative durations are rejected.
- Ranges equal to the minimum duration are included.
- Common availability result conditions remain distinguishable.
- Unsubmitted participants are identified in common availability results.
- Minimum duration query filtering does not restrict confirmation.
- Confirmation is validated against current authoritative availability rather than stale query results.

### 11.5 Error and Persistence Handling

- Session retrieval failures.
- Nonexistent sessions.
- Domain operation failures.
- Persistence failures.
- Duplicate session identifiers.
- Preservation of error classifications and underlying causes.
- Prevention of partial or unintended persisted changes.
- Prevention of mutation through returned DTOs.

### 11.6 Concurrency

- Concurrent submissions by different participants preserve both submissions.
- Concurrent submissions by the same participant follow Last Write Wins.
- Availability submissions do not overwrite unrelated session changes.
- Compatible concurrent operations can all succeed.
- Concurrent confirmation attempts cannot produce inconsistent confirmed state.
- Concurrent lifecycle changes and availability submissions produce outcomes consistent with valid sequential execution.
- Retried operations revalidate domain rules against the latest authoritative state.
- Time-dependent retries obtain a new current instant.
- Unresolvable conflicts return appropriate errors.

### 11.7 Required Domain Changes

- `Session.Participants()` returns all current participants.
- Participant enumeration works for empty sessions.
- Returned participant collections do not expose mutable session state.
- Domain errors expose the appropriate custom error classifications.
- Existing domain behavior remains unchanged.

### 11.8 Testing Boundaries

Application tests should verify observable behavior without depending unnecessarily on a particular concurrency control implementation.

Detailed tests of domain invariants and algorithms remain the responsibility of domain-level tests.

Repository implementations must also be tested against the required persistence and consistency contract.

An in-memory repository may be used to test application behavior before introducing a database-backed implementation.

## 12. Out of Scope

The application service must not implement:

- Chatbot commands or callback handling.
- Platform-specific authentication.
- Calendar rendering.
- Time slot generation for presentation.
- Interpretation of local date and time inputs.
- Conversion of local time inputs into unambiguous UTC instants.
- User-facing date and time formatting.
- User-facing message construction and translation.
- Database schemas or database-specific queries.
- Notification delivery.

These responsibilities belong to external adapters or separately defined components.

The following features are also outside the current scope:

- General-purpose session listing.
- Historical session listing.
- Automatic session expiration.
- Automatic cancellation of empty sessions.
- Participant-specific availability version management.
- Stale availability editing screen detection.

## 13. Deferred Decisions

The following decisions are intentionally deferred:

- Exact repository interface and persistence contract signatures.
- Concrete concurrency control mechanism.
- Internal retry strategy and retry limits, if applicable.
- Exact application service method signatures.
- Exact DTO structures and field definitions.
- Ordering policy for open sessions in active session queries.
- Whether individual participant availability requires a dedicated query or is included in session details.
- User notification behavior when missing submissions change between the initial warning and final confirmation.
- Concrete error construction helpers and implementation details.
- Handling of session identifier collisions beyond preventing existing sessions from being overwritten.

These decisions must be made without violating the business policies and consistency guarantees established in this specification.

## 14. Implementation Guidelines

- Implement only the abstractions required by the defined use cases.
- Derive repository interfaces from application requirements.
- Do not introduce database-specific dependencies into the scheduling package.
- Keep domain validation within the domain model.
- Keep application orchestration within the application service.
- Preserve domain encapsulation despite the shared Go package.
- Avoid unnecessary interfaces, DTOs, error classifications, and architectural layers.
- Follow existing project formatting conventions, including blank lines between logical blocks and readable formatting of long expressions.
- Update affected tests whenever existing domain interfaces or error behavior change.
- Run all domain and application tests after implementation.
- Do not introduce unrelated features or refactoring.

The application service should remain simple, testable, and independent of infrastructure while preserving all established scheduling rules and consistency guarantees.