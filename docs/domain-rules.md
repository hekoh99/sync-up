# SyncUp Domain Rules

[Function specification](function-specification-doc.md) is the source of truth for business behavior. This document describes the target domain model; existing code may still require changes to implement it.

## User Scenario

1. A current member creates a scheduling Session in their Group chat.
2. Other current Group members can immediately view and interact with the Session without joining it.
3. Members submit nonempty Availability in their own local time zones.
4. The system calculates common Availability using all existing submissions.
5. Any current Group member selects a current or future common time range and confirms the Session, even if they have not submitted Availability.
6. The Group can immediately create another Open Session. The Confirmed Session remains readable and may be deleted.

## Core Domain Concepts

- **Group:** A chat room identified by its Group ID. Membership is managed by the messaging platform; SyncUp stores no separate membership roster.
- **Session:** A scheduling aggregate belonging to exactly one Group.
- **AvailabilitySubmission:** A user's identity, time zone, and nonempty collection of available time ranges within a Session. A record's existence represents a submission; there is no separate submitted flag.
- **TimeRange:** A half-open interval with a start strictly before its end.
- **Common Availability:** The intersection of all existing Availability submissions within a Session.

There is no independent Session membership or join/leave operation. A submission record represents Availability, not permission to access the Session.

## Group and Permissions

- A Group may contain multiple Sessions, with at most one Open Session at any time.
- There is no limit on Confirmed Sessions.
- All current Group members have equal permissions, regardless of submission status.
- Any current Group member may create and view Sessions, view individual and common Availability, change an Open Session's title, confirm an Open Session, and delete an Open or Confirmed Session.
- Users may submit, replace, or withdraw only their own Availability.
- The creator has no special privileges.
- Access to another Group's Sessions is prohibited.
- Joining a Group immediately grants access to its Sessions; leaving the Group removes that access.
- Adapters establish current Group membership, and the Application layer enforces Group-scoped access. The domain does not maintain a membership roster.

## Session

### Attributes

- Unique Session ID
- Group ID
- Creator ID
- Title
- Status
- Availability submissions
- Confirmed TimeRange, when applicable

### Lifecycle

| Status | Permitted behavior |
|---|---|
| Open | Submit, replace, or withdraw Availability; change the title; confirm; delete. |
| Confirmed | Read or delete. Title, Availability, and confirmed time range are immutable. |

- Every new Session is Open.
- Creation is rejected if the Group already has an Open Session, including during concurrent creation requests.
- Creation requires no creator time zone and creates no Availability submission.
- Open → Confirmed is the only status transition. Confirmation is irreversible.
- Confirmation or deletion of the Open Session immediately allows another Open Session to be created.
- Both Open and Confirmed Sessions can be permanently deleted along with their submissions, regardless of scheduled dates.
- Deletion is irreversible; there is no Cancelled state.
- Sessions never expire or get deleted automatically, even when no submissions remain or the confirmed time has passed.

## TimeRange

- A TimeRange consists of a start instant and an end instant, with `start < end`.
- Intervals are half-open: `[start, end)`.
- Storage and calculations use UTC.
- Ranges that share only a boundary do not overlap.
- TimeRange supports intersection and duration calculation.
- TimeRange itself does not restrict whether an interval is past or future.
- There is no predefined scheduling date range or domain-specific time slot size.
- UI selection methods, local-time interpretation, and daylight saving time ambiguity handling belong to adapters.

## Availability Submission

- Each submission contains User ID, a valid IANA time zone identifier, and one or more TimeRanges.
- A user may have at most one submission per Session.
- The first submission creates the record. Subsequent submissions replace the entire record's submitted Availability and associated time zone.
- Empty submissions are invalid. To return to an unsubmitted state, remove the submission.
- Duplicate, overlapping, and adjacent ranges are normalized into sorted, non-overlapping ranges.
- Submission, replacement, and removal are permitted only while the Session is Open.
- Submissions and replacements may contain past, ongoing, and future ranges. Store the complete normalized collection without time-based rejection or clipping.
- Stored ranges are not automatically deleted when they become past ranges. Past portions are excluded from common Availability calculations and confirmation eligibility.
- A submission containing only past ranges still exists and contributes to the intersection, even though it has no current or future Availability.
- Empty query or intersection results are valid; they are distinct from an invalid empty submission.
- `TimeRange` and `NewAvailability` own interval validation and range normalization. Availability internals are private; submission creation and reconstitution accept an already valid `Availability` value rather than revalidating its ranges.
- Creation and reconstitution validate the same submission invariants: nonempty Availability, nonblank User ID, and a valid IANA time zone. The server-dependent `Local` zone is invalid. Persistence must reconstruct stored ranges through `NewTimeRange` and `NewAvailability` before restoring a submission.
- Session reconstitution rejects invalid submissions and duplicate submission User IDs. Read accessors return submission values without exposing the internal map or mutable ranges.
- Availability is stored as selected UTC instants rather than an indefinitely generated collection of future slots.

## Availability Removal

Voluntary withdrawal and automatic removal on Group departure share a domain operation that removes the entire submission, including its time zone and ranges. Their authorization paths differ in the Application layer.

### Voluntary Withdrawal

- A current Group member may withdraw their own submission from an Open Session.
- The user becomes unsubmitted and retains all Group-based permissions.
- The user may submit again while the Session remains Open.

### Group Departure

- Processing a trusted Group departure event removes the departing user's submission from that Group's Open Session.
- Confirmed Sessions and their submissions remain unchanged.
- If no applicable Open Session or submission exists, processing makes no changes.
- A stale departure event must not remove a submission made after the user rejoined the Group.
- Rejoining never restores previously removed Availability.
- Platform-specific event detection, duplication, ordering, and recovery belong to adapters; their mechanisms are deferred until adapter implementation.

### Shared Rules

- Removing a nonexistent submission from an Open Session is a no-op.
- Removal is not permitted for a Confirmed Session.
- Removed submissions no longer contribute to common Availability.
- Removing the last submission does not delete the Session or change its status.

## Time Zone

- A time zone belongs to a user's Availability submission within a Session, not to a Group membership or global user profile.
- Users may use different time zones in different Sessions.
- Time zones must be valid IANA identifiers.
- Adapters use time zones to interpret local input and present local output.
- Changing a submission's time zone while Open does not change the UTC instants of retained ranges.
- Removing a submission removes its time zone as well.
- A member without a submission has no stored time zone for that Session.

## Common Availability

- Intersect all existing submissions, including submissions with no remaining current or future time.
- Exclude users without submissions and users whose submissions have been removed.
- No submissions means no common Availability. Disjoint submissions also produce no common Availability.
- Return normalized ranges and exclude portions before the current instant.
- The Application layer applies an optional minimum duration filter: one hour by default, zero to disable, and negative values invalid.
- A range exactly equal to the requested duration is included.
- The filter affects query results only and imposes no minimum confirmation duration.
- SyncUp does not keep a Group roster from which to enumerate all members who have not submitted.

## Confirmation

- Any current Group member may confirm an Open Session, including a member without a submission.
- Confirmation requires no creator approval, other members' approval, or submissions from every member.
- The selected TimeRange must be valid and entirely contained in current or future common Availability.
- Confirmation is rejected if no common Availability exists.
- Validation must use the latest persisted submissions and the current instant for the successful update.
- Success atomically stores the selected range and changes the status to Confirmed.
- Confirmation cannot be revoked, and a Confirmed Session cannot be reopened or edited.

## Queries

- Group Session queries return every existing Session in the Group: the Open Session, if any, and upcoming, ongoing, and past Confirmed Sessions.
- Results exclude deleted Sessions and are independent of the requester's submission status.
- An absent Open Session is a valid result.
- Session details expose submissions and the confirmed range to any current Group member.
- A member may query their own submission; absence is valid.
- Individual and common Availability are readable by current Group members, including for Confirmed Sessions.
- Individual Availability queries and Session details return complete stored submissions, including past ranges. Display filtering belongs to adapters and requires no Application-layer clock access.
- Common Availability queries exclude past portions without changing stored submissions or the confirmed range.

## Consistency and Boundaries

- Persistence must enforce Group-level Open Session uniqueness, atomic changes, and outcomes equivalent to valid sequential execution.
- Confirmation and Availability changes must respect the latest persisted Session state.
- Concurrent submissions by the same user follow last-successful-write-wins; they must not overwrite other users' submissions or unrelated changes.
- Failed operations must leave no partially persisted changes.
- Operations on an existing Session remain bound to its unique ID, even when the Group's current Open Session changes. Requests targeting a deleted Session must not affect a replacement Session.
- Domain and Application code remain independent of messaging platforms and persistence technologies.
- Conversation state, display names, formatting, and local-time presentation belong to adapters.

See [Application Service Specification](service-layer-rules.md) for orchestration, repository requirements, and validation coverage.
