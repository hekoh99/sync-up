# SyncUp — Revised Business Rules

## 1. Group

- A Group represents a chat room.
- Every Session belongs to exactly one Group.
- A Group may contain multiple Sessions but at most one Open Session at any given time.
- There is no limit on the number of Confirmed Sessions.
- Group membership is managed by the external messaging platform, not by SyncUp.
- SyncUp does not maintain a separate membership roster.

## 2. Permissions

All current Group members have equal permissions within their Group, regardless of whether they have submitted Availability.

A Group member may:

- Create a Session.
- View all Sessions belonging to the Group.
- View individual and common Availability.
- Submit, replace, or withdraw their own Availability.
- Change the title of an Open Session.
- Confirm an Open Session.
- Delete a Session.

Users cannot submit, modify, or withdraw Availability on behalf of another user.

The Session creator has no special privileges.

Access to Sessions belonging to another Group is prohibited.

## 3. Session

A Session contains:

- A unique Session ID.
- Group ID.
- Creator ID.
- Title.
- Status.
- Availability submissions.
- Confirmed time range, if applicable.

A Session has two possible states:

- **Open:** Availability can be submitted, modified, or withdrawn, and the Session can be confirmed or deleted.
- **Confirmed:** The Session has a finalized time range. Its title, Availability, and confirmed time range cannot be modified. It can still be deleted.

A newly created Session is Open.

Session creation is rejected if the Group already has an Open Session.

Once a Session is confirmed, the Group may create a new Session immediately.

Confirmation is irreversible. A Confirmed Session cannot return to the Open state.

Sessions do not expire or get deleted automatically.

## 4. Participation and Group Membership

Explicit Session participation is not required.

Every current Group member is automatically eligible to interact with Sessions belonging to that Group.

There are no join or leave operations at the Session level.

Creating a Session does not automatically create an Availability submission for its creator.

A user's Availability record is created when the user first submits Availability.

When a user joins a Group, they immediately become eligible to access its Sessions.

When a user leaves a Group:

- They lose access to the Group's Sessions.
- Their Availability submission in the Group's Open Session is automatically removed upon processing the departure event.
- Their Availability submissions in Confirmed Sessions remain unchanged.

Rejoining a Group does not restore previously removed Availability.

## 5. Availability

Availability represents a collection of time ranges during which a user is available.

Each Availability submission contains:

- User ID.
- Time zone.
- One or more available time ranges.

A user may have at most one Availability submission per Session.

Submitting Availability again replaces the user's previous submission in its entirety.

Empty Availability submissions are not allowed.

A user without an Availability submission is considered unsubmitted.

Availability may only be submitted, modified, or removed while the Session is Open.

There is no predefined scheduling date range.

Time ranges must:

- Have a start time strictly earlier than their end time.
- Be represented as half-open intervals.
- Be stored and calculated in UTC.

Overlapping, adjacent, and duplicate time ranges are normalized into non-overlapping ranges.

Previously stored time ranges are not automatically removed when they become past ranges.

Past Availability ranges may be submitted and stored. Individual Availability queries return the complete stored submission; display filtering belongs to the adapter.

Past portions of Availability are excluded from common Availability calculations and confirmation eligibility.

## 6. Availability Removal

Availability may be removed in two circumstances:

### Voluntary Withdrawal

- A Group member may withdraw their own Availability submission from an Open Session.
- Withdrawal removes the entire submission, including its time zone and time ranges.
- The user returns to the unsubmitted state.
- The user retains all permissions associated with Group membership.
- The user may submit Availability again while the Session remains Open.

### Automatic Removal on Group Departure

- When a Group departure event is processed, the departing user's Availability submission is removed from the Group's Open Session.
- Confirmed Sessions are unaffected.
- If no applicable Open Session or Availability submission exists, no changes are made.
- A stale departure event must not remove a submission made after the user has rejoined the Group.

### Common Rules

- Removing a nonexistent Availability submission is a no-op.
- Availability removal is not permitted for Confirmed Sessions.
- Removed Availability no longer contributes to common Availability calculations.
- Removing Availability does not delete the Session, even if no submissions remain.

Voluntary withdrawal and automatic removal share the same domain operation but have different authorization requirements.

## 7. Time Zone

A time zone is stored per user's Availability submission within a Session.

Time zones must be valid IANA time zone identifiers.

A user may use different time zones in different Sessions.

Time zones are used to interpret local time input and present time ranges in local time.

Changing a time zone does not change the underlying UTC instants of previously selected time ranges.

Session creation does not require the creator's time zone.

Removing an Availability submission also removes its associated time zone.

## 8. Common Availability

Common Availability is calculated as the intersection of all existing Availability submissions within a Session.

Users who have not submitted Availability are excluded from the calculation.

Users whose Availability submissions have been removed are also excluded.

If no Availability has been submitted, there is no common Availability.

If submitted Availability has no overlapping time ranges, there is no common Availability.

Only current and future portions of common Availability are eligible for scheduling.

The default minimum duration for common Availability queries is one hour.

An explicitly specified minimum duration of zero disables duration filtering. Negative durations are invalid.

The minimum duration filter affects query results only and does not impose a minimum confirmation duration.

## 9. Confirmation

Any current Group member may confirm an Open Session.

The user performing confirmation does not need to have submitted Availability.

Confirmation does not require:

- Availability submissions from every Group member.
- Approval from the Session creator.
- Approval from other Group members.

Confirmation requires:

- An Open Session.
- A valid selected time range.
- A selected time range entirely contained within the current or future common Availability.

Confirmation is not allowed when no common Availability exists.

Successful confirmation stores the selected time range and changes the Session status to Confirmed.

The Group may then create another Open Session.

## 10. Deletion

Any current Group member may delete a Session belonging to their Group.

Both Open and Confirmed Sessions may be deleted, regardless of their scheduled dates.

Deletion permanently removes the Session and its associated Availability submissions.

Deletion is irreversible.

Deleting an Open Session allows the Group to create a new Open Session.

There is no separate Cancelled state.

## 11. Queries

### Group Sessions

Return all existing Sessions belonging to the requested Group, including:

- The current Open Session, if any.
- Upcoming Confirmed Sessions.
- Ongoing Confirmed Sessions.
- Past Confirmed Sessions.

Deleted Sessions are excluded.

Results are not filtered by the requesting user's Availability submission status.

### Current Open Session

Return the Group's Open Session, if one exists.

The absence of an Open Session is a valid result.

### Session Details

Any current Group member may retrieve the details of a Session belonging to their Group, including its Availability submissions and confirmed time range.

### Individual Availability

A Group member may retrieve their own Availability submission for a Session.

The absence of a submission is a valid result.

### Common Availability

Any current Group member may retrieve the common Availability of a Session belonging to their Group.

## 12. Consistency and Concurrency

The following guarantees must hold regardless of the persistence implementation:

- A Group must never have more than one Open Session.
- Concurrent Session creation requests must not violate this constraint.
- Session modifications must be atomic.
- Concurrent modifications to the same Session must produce a result equivalent to a valid sequential execution.
- Availability cannot be modified or removed after confirmation.
- Confirmation must be validated against the latest persisted Availability.
- Availability submission, replacement, removal, and confirmation must respect the Session's current persisted state.
- Operations targeting a deleted Session must not affect another Session.
- Failed operations must not leave partially persisted changes.

Concurrent Availability submissions from the same user follow a last-successful-write-wins policy.

Operations targeting an existing Session must remain bound to that Session's unique ID, even when the Group's current Open Session changes.

## 13. Architectural Boundaries

The Domain and Application layers remain independent of messaging platforms and persistence technologies.

The external adapter is responsible for:

- Establishing the requesting user's identity and Group membership.
- Receiving and interpreting Group membership events.
- Handling platform-specific event delivery, duplication, and ordering concerns.
- Invoking the appropriate Application use case when a Group departure is detected.

The Application layer is responsible for:

- Enforcing Group-scoped Session access.
- Coordinating use cases.
- Distinguishing user-initiated Availability withdrawal from trusted Group departure events.

The Domain layer defines the rules governing Availability removal without depending on the source of the request.

The persistence implementation is responsible for enforcing atomicity, consistency, and Group-level Open Session uniqueness.

Conversation state, display names, message formatting, and local time presentation are adapter concerns.

Platform-specific membership event detection and recovery mechanisms are deferred until adapter implementation.