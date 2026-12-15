# SyncUp Function Specification

This document is the authoritative source of user-visible scheduling policies.
The Domain, Application, and Repository layers implement the core behavior.
Messaging adapters are planned for Telegram first, followed by KakaoTalk;
platform-specific interactions remain to be designed within these policies.

## 1. Group

- A Group represents a chat room.
- Every Session belongs to exactly one Group, whose ID cannot change.
- A Group may contain multiple Sessions but at most one Open Session at a time.
- There is no limit on Confirmed Sessions.
- The messaging platform manages membership. SyncUp keeps no separate membership roster.

## 2. Permissions

All current Group members have equal permissions, regardless of whether they
have submitted Availability. Within their Group, a member may:

- Create a Session and view all existing Sessions.
- View Session details and individual and common Availability.
- Submit, replace, withdraw, or change the time zone of their own Availability submission while the Session is Open.
- Change an Open Session's title or confirm it.
- Permanently delete an Open or Confirmed Session.

Members cannot submit, modify, or withdraw Availability on behalf of another
user. Trusted Group departure processing is a separate system operation.
The creator has no special privileges. Access to another Group's Sessions is
prohibited. Adapters establish identity and current membership before invoking
member-authorized operations.

## 3. Session

A Session contains a unique ID, immutable Group ID, creator ID, nonblank title,
status, Availability submissions, and a confirmed time range when applicable.

| Status | Behavior |
|---|---|
| Open | Members may change the title, submit or change their own Availability and its time zone, withdraw Availability, confirm, or delete the Session. |
| Confirmed | The title, Availability submissions, their time zones, and the confirmed range are immutable. Members may still read or delete the Session. |

- A newly created Session is Open and has no Availability submissions.
- Creation requires no creator time zone and does not create a submission for the creator.
- Creation is rejected if the Group already has an Open Session, including concurrent creation attempts.
- Confirmation is irreversible. A Confirmed Session cannot be reopened.
- Confirming or deleting the Open Session immediately allows a new Open Session in the Group.
- Sessions never expire or get deleted automatically, including when no submissions remain or the meeting time has passed.
- Passing the confirmed meeting time does not change Session status.

## 4. Group Membership

There are no Session-level join or leave operations. Current Group membership
alone grants eligibility to interact with the Group's Sessions.

A new Group member immediately becomes eligible to access existing Sessions.
A departing member loses access, including to Confirmed Sessions. Processing a
valid departure event removes that user's submission from the applicable Open
Session; Confirmed Session submissions remain unchanged.

Rejoining does not restore previously removed Availability. A stale departure
event must not remove a submission made after rejoining. Adapters are responsible
for event freshness, duplication, ordering, and recovery before invoking trusted
departure handling.

## 5. Availability

Each submission contains a User ID, valid IANA time zone identifier, and one or
more available time ranges. A user's record exists only after submission; its
existence indicates that the user has submitted.

- A user has at most one submission per Session.
- Resubmission replaces the entire submission, including its supplied time zone and ranges.
- Empty submissions are invalid. A user without a record is unsubmitted.
- Submissions may be created, replaced, or removed only while the Session is Open.
- There is no predefined scheduling date range or fixed time slot duration.
- Each range has a start strictly before its end and represents a half-open interval `[start, end)`.
- Storage and calculations use UTC.
- Duplicate, overlapping, and adjacent ranges are normalized into sorted, non-overlapping ranges.

Past, ongoing, future, and **entirely past submissions are valid**, including
replacement submissions. Stored ranges are not clipped, rejected because of
their dates, or automatically pruned as time passes.

Individual Availability queries and Session details return complete stored
submissions, including past portions. Display filtering belongs to adapters.
Only common Availability calculations and confirmation eligibility exclude past
portions; querying them does not change stored data.

## 6. Availability Removal

### Voluntary Withdrawal

- A current Group member may withdraw their own entire submission from an Open Session.
- Withdrawal removes the user's submission record, time zone, and all ranges.
- The user becomes unsubmitted and retains all Group-based permissions.
- The user may submit again while the Session remains Open.
- Removing a nonexistent submission from an Open Session is a no-op.
- Withdrawal from a Confirmed Session is rejected, even if the user has no submission.
- A request targeting a missing Session fails rather than selecting another Session.

### Group Departure

- Trusted departure handling looks up the Group's Open Session once and binds removal to that Session's unique ID.
- If no Open Session or departing-user submission exists, no changes are made.
- If that Session is confirmed or deleted before the authoritative update, departure handling becomes a no-op.
- Confirmed Sessions remain unchanged, and processing never redirects removal to a replacement Open Session.
- Stale events after rejoining must be rejected by the adapter before they can remove a new submission.

Both paths use the same domain removal rule, with different authorization
requirements. Removed submissions stop contributing to common Availability.
Removing the last submission does not delete or close the Session.

## 7. Submission Time Zone

A time zone belongs to a user's Availability submission within a Session, not
to Group membership or a global user profile. A user may use different zones in
different Sessions. Zones must be valid IANA identifiers; an empty identifier
or the server-dependent `Local` zone is invalid.

A current member may change the time zone of their own **existing submission in
an Open Session**. This retains every selected UTC instant; it does not
reinterpret existing selections as new instants. A time zone change does not
create a submission or a time-zone-only record when Availability is absent.

Resubmission supplies a complete replacement time zone and range collection.
Removing a submission removes its time zone. Confirmed submission time zones
cannot change. Adapters use time zones to interpret local input and present
local output; presentation choices when no submission exists remain adapter concerns.

## 8. Common Availability

Common Availability is the intersection of **all existing submissions** in the
Session. Users without submissions and users whose submissions were removed
are excluded.

An entirely past submission still counts as submitted and participates in the
intersection. Its lack of current or future Availability must not cause it to be
ignored: it leaves no current common Availability, even if other users have
future ranges.

- No submissions means no common Availability.
- Disjoint submissions also produce no common Availability.
- Portions before the current instant are excluded. A range crossing that instant contributes only its remaining portion.
- The default query minimum duration is one hour.
- An explicit minimum of zero disables duration filtering; negative durations are invalid.
- A range exactly equal to the requested minimum is included.
- Query results distinguish no submissions, no current common Availability, and common Availability excluded only by the duration filter.
- The indication that common Availability exists is evaluated after excluding past portions but before minimum-duration filtering. It can be true while the filtered range list is empty.
- The query filter imposes no minimum confirmation duration.

## 9. Confirmation

Any current Group member may confirm an Open Session without having submitted
Availability, obtaining creator approval, obtaining other members' approval, or
waiting for submissions from every Group member.

Confirmation requires an Open Session and a valid selected range entirely
contained within current or future common Availability. No common Availability
means confirmation is rejected. Validation uses the latest persisted submissions
and the current instant for the successful update, rather than a prior query result.

Success atomically stores the selected range and changes the status to Confirmed.
The Group may then create another Open Session immediately. Confirmation cannot
be revoked or edited, and the common-query minimum duration does not restrict it.

## 10. Deletion

Any current Group member may permanently delete an Open or Confirmed Session in
their Group, regardless of submission status or whether the meeting is upcoming,
ongoing, or past.

Deletion atomically removes the Session, its submissions, and all associated
ranges. It is irreversible and creates no Cancelled state. Deleting the Open
Session frees the Group to create another one. A deletion request for a missing
or already deleted Session fails; it never targets a replacement Session.

## 11. Queries

### Group Sessions

Return all existing Sessions in the requested Group, independently of the
requester's submission status or Session age. Return the optional Open Session
separately from the Confirmed Session list. Deleted Sessions are excluded.

Order Confirmed Sessions using one current instant for the query:

| Order | Category | Classification | Ordering within the category |
|---|---|---|---|
| 1 | Ongoing | `start <= now < end` | Start time ascending. |
| 2 | Upcoming | `start > now` | Start time ascending. |
| 3 | Past | `end <= now` | Start time descending, most recent first. |

Equal-start ties within a category use Session ID in ascending order. A meeting
starting exactly now is ongoing; a meeting ending exactly now is past. These
categories affect listing order only, not stored status or membership permissions.

### Current Open Session

Return the Group's Open Session, if present. Absence is a valid result.

### Session Details and Individual Availability

Any current Group member may view Session details, including all stored
submissions ordered by User ID ascending and the confirmed range when present.
A member may also query their own submission; absence is valid. Both paths return
complete stored ranges, including entirely past ranges, for Open and Confirmed
Sessions.

### Common Availability

Any current Group member may query common Availability in an Open or Confirmed
Session under the temporal and duration policies in section 8.

## 12. Consistency and Concurrency

- A Group never has more than one Open Session, including under concurrent creation or modification.
- Session changes and deletion are atomic. Failed operations leave no partial changes.
- Concurrent changes to a Session have outcomes equivalent to a valid sequential execution.
- Confirmation uses the latest persisted submissions. Availability cannot change or be removed after confirmation.
- Same-user concurrent submissions follow last-successful-write-wins, determined by successful persistence order rather than request arrival or editing-screen age.
- Writes preserve other users' submissions and unrelated Session changes.
- Session IDs are globally unique and must never be reused, including after deletion.
- Operations on an existing Session remain bound to its ID when the Group's Open Session changes.
- An update after deletion fails without recreating the Session or affecting another one. An update committed before deletion is removed with that Session.

## 13. Implemented Core and Pending Adapters

The implemented Domain defines scheduling invariants, the Application coordinates
use cases and enforces Group scope, and the Repository provides atomicity,
isolated reads, deletion, and Open Session uniqueness. These layers remain
independent of messaging platforms; domain and application code also remain
independent of persistence technology.

Messaging integration is planned in this order: **Telegram, then KakaoTalk**.
Neither platform adapter is complete. Adapters must establish authenticated
identity and current membership, prevent impersonation and cross-Group access,
and validate membership-event freshness before invoking core use cases.

Commands, callbacks, conversation state, display names, calendar or time input
controls, daylight-saving ambiguity handling, local presentation and filtering,
message formatting, notifications, and platform-specific membership event
recovery remain adapter work. Their UI/UX design is unresolved; it must preserve
the business policies above. Input controls and interaction flows do not change
domain time-range semantics, Group permissions, or approval rules.
