# SyncUp Domain Rules

## User Scenario

1. User A creates a scheduling session.
2. Users B and C join the session.
3. Each participant opens a calendar in their local time zone and freely selects their available time ranges.
4. The system calculates the common availability among participants who have submitted their availability.
5. A participant selects a time range from the common availability and confirms the meeting.

## Core Policies

- A scheduling session does not have a predefined candidate date range.
- Users may freely select time ranges from the current time onward.
- Time ranges are managed in UTC and converted to the user's local time zone for display.
- Future time slots are not pre-generated or stored indefinitely.
- Only explicitly registered time ranges are managed and stored.

## Core Domain Concepts

- **Session:** Represents and manages a single scheduling session.
- **Participant:** Represents a participant's identity and time zone information within a session.
- **Availability:** Represents a collection of time ranges during which a participant is available.
- **TimeRange:** Represents a time interval with a start and an end.
- **Overlap:** Calculates common availability among multiple participants.

## Session

### Attributes

- ID
- Creator ID
- Title
- Participants
- Status
- Confirmed TimeRange (when the meeting is confirmed)

### Rules

- Each Session represents a single scheduling session.
- A user cannot join the same Session more than once concurrently.
- No predefined candidate date range restricts the time ranges that participants may register.
- The time range selected for confirmation must be fully contained within the common availability of participants who have submitted their Availability.

## Participant

### Attributes

- User ID
- Time Zone
- Availability
- Submission Status

### Rules

- Time zones must be represented using identifiers from the IANA Time Zone Database.
- A participant who has not submitted their Availability must be distinguished from a participant who has explicitly submitted an empty Availability.
- Changing a participant's time zone does not alter the actual instants represented by previously registered time ranges.

## TimeRange

- A TimeRange consists of a start instant and an end instant.
- Time ranges are represented as half-open intervals: `[start, end)`.
- Internal time values are normalized to UTC.
- The end instant must be strictly later than the start instant.
- The intersection between two TimeRanges can be calculated.
- Two time ranges that share only a boundary do not overlap.
- The duration of a TimeRange can be calculated.
- TimeRange itself does not impose restrictions on whether an interval is in the past or the future.

## Availability

- Availability consists of a collection of TimeRanges.
- Time ranges are sorted by their start instants.
- Duplicate time ranges are removed.
- Overlapping time ranges are merged.
- Adjacent time ranges are merged.
- An empty collection of time ranges is valid.

## Availability Submission

- Past time ranges cannot be newly registered.
- Local time inputs must be converted to their corresponding actual instants before registration.
- Nonexistent and ambiguous local times caused by Daylight Saving Time (DST) transitions must be handled correctly.
- Time ranges that have become past since their registration are excluded when querying common availability.

## Overlap

- Overlap calculates the intersection of multiple participants' Availability.
- The result is returned as a normalized collection of TimeRanges.
- If no common availability exists, an empty collection is returned.
- When querying common availability, any portion of a time range before the current instant is excluded.
- The application layer may filter results by a minimum duration.
- The minimum duration is a query parameter rather than a fixed attribute of a Session.
- The default minimum duration for application queries is one hour.

### Overlap and Confirmation

- Common availability is calculated using only current participants who have submitted their Availability.
- Common availability may be queried and a meeting may be confirmed even when some participants have not submitted their Availability.
- The presence of participants who have not submitted their Availability must be clearly indicated both when displaying common availability and when confirming a meeting.
- The presence of unsubmitted participants must not prevent confirmation.
- The time range selected for confirmation must be fully contained within the common availability of participants who have submitted their Availability.
- An unsubmitted Availability and an explicitly submitted empty Availability are treated as distinct states.
- Participants who have submitted an empty Availability are included in the overlap calculation.

## Additional Domain Rules

### Session Lifecycle

A Session has three possible states.

| Status | Description |
|---|---|
| Open | Scheduling is in progress. |
| Confirmed | A meeting time has been confirmed. |
| Cancelled | The scheduling session has been cancelled. |

The following state transitions are permitted:

- Open → Confirmed: Confirm the meeting.
- Confirmed → Open: Revoke the confirmation.
- Open → Cancelled: Cancel the session.
- Confirmed → Cancelled: Cancel the session.

Rules:

- Every Session is initially created in the Open state.
- Session details, participant membership, and Availability may only be modified while the Session is in the Open state.
- A confirmation must be revoked before any modifications can be made to a Confirmed Session.
- Revoking a confirmation returns the Session to the Open state and clears the confirmed TimeRange. Participants, their Availability, and all other session data remain unchanged.
- Cancelled is a terminal state. A cancelled Session cannot be reactivated.
- Sessions do not expire automatically.
- The status of a Session does not change automatically when the confirmed meeting time passes.

### Participation

- The creator of a Session automatically joins the Session as a participant.
- A user cannot have multiple concurrent memberships within the same Session.
- Participants may freely leave a Session.
- If all participants leave a Session, the Session remains Open with no participants. No additional action or automatic state transition is triggered.
- Joining and leaving a Session are permitted only while the Session is in the Open state.
- The creator may leave the Session under the same conditions as any other participant.
- When a participant leaves a Session, their registered Availability is removed.
- If a former participant rejoins the Session, they must submit their Availability again.
- When some participants have not submitted their Availability, common availability is calculated using only those who have submitted it. The presence of unsubmitted participants must be clearly indicated.

### Permissions

- All participants have equal permissions.
- The creator of a Session is not granted any special privileges or administrative authority.
- Any current participant may confirm a meeting, revoke a confirmation, or cancel the Session.
- Participants may only register or modify their own Availability.
- A participant who leaves a Session loses all permissions associated with their membership in that Session.
- Every operation must satisfy both the permission rules and the Session state rules.

### Time Selection

- Time slot duration and input methods are determined entirely by the user interface.
- The domain does not depend on any specific time slot duration or input mechanism.
- User-selected times are converted into TimeRanges for domain-level processing.
- TimeSlot is not defined as an independent domain model.
- Availability updates follow a full replacement strategy rather than an incremental update strategy.
    - When a participant opens the Availability editing interface, their existing selections are loaded.
    - The participant may freely add or remove selections before submitting the complete updated collection of time ranges.
    - Upon submission, the existing Availability is entirely replaced by the newly submitted Availability.
    - Only valid portions of existing Availability from the current instant onward are provided to the editing interface.
    - Replacement submissions must contain only time ranges from the current instant onward.

## Future Extensions

- An optional permission restriction that allows only the Session creator to confirm meetings, revoke confirmations, and cancel the Session.
- Policies governing creator departure and the transfer of administrative authority when restricted permissions are introduced.
- A user-configurable minimum duration filter for common availability queries.
