# SyncUp — Telegram Adapter Implementation TODO

## 1. Implementation Scope and Principles

- Preserve the existing Scheduling Domain, Application, and Persistence architecture.
- The Telegram Adapter invokes existing Application use cases without duplicating Scheduling business rules.
- Each task must have a clearly defined responsibility and completion criteria. Completed functionality must be independently verifiable.
- Features requiring persistence must include actual SQLite integration within the same task.
- Independent components may be implemented before their integration with the Telegram UI.
- Do not expose buttons or temporary behaviors for functionality that has not yet been implemented.
- Intermediate implementations are intended for development and testing only. Production deployment requires completion of all essential functionality, including chat membership changes and recovery.
- Ensure consistent processing of successfully observed events without attempting perfect recovery from abnormal termination or missed events.

---

## 2. Domain and Application Changes

### 2.1. Domain

Preserve the existing domain rules:

- Session GroupID and lifecycle policies.
- UTC-based TimeRange and Availability calculations.
- Support for arbitrary valid time ranges.
- Existing Availability normalization and intersection calculations.
- Existing confirmation validation rules.
- Existing title validation rules.

The following policies belong exclusively to the Telegram Adapter and must not become Domain constraints:

- Maximum title length of 50 characters.
- Thirty-minute slots for new Availability input.
- A minimum duration filter of 30 minutes for common availability queries.
- A minimum confirmation duration of 30 minutes and the corresponding selection rules.

### 2.2. Application

Review existing use cases and response models. Extend them only where functionality required by the Telegram Adapter is missing.

| Functionality | Required Behavior |
|---|---|
| Current Open Session query | Return a valid empty result when no Open Session exists. |
| Group Session listing | Return the Open Session and all Confirmed Sessions belonging to the group. |
| Session details | Provide the title, status, submissions, Availability, and confirmed time range. |
| Personal Availability query | Distinguish between an absent submission and an existing submission. |
| Common availability query | Allow an explicit minimum duration of 30 minutes. |
| Availability withdrawal | Remove the user's entire submission. |
| Chat member departure | Remove the departing user's submission from the Open Session through a trusted Adapter event. |
| Recovery target enumeration | Retrieve each Open Session's GroupID, SessionID, and submitter IDs. |

Distinguish chat member departure and recovery operations from voluntary Availability withdrawal.

Recovery must bind removal to the inspected SessionID. `HandleMemberDepartureFromSession` provides this trusted Session-targeted operation; `HandleMemberDeparture` selects the Open Session when called and cannot bind an earlier recovery inspection. Confirmed or deleted targets are no-ops and removal must never follow a replacement Session. Event freshness and authorization remain adapter responsibilities.

Identify mutation outcomes needed for notifications, including whether a submission was created or replaced and whether departure actually removed one. Derive these from the successful atomic update when exact classification is required; a separate preflight or follow-up query is not an authoritative mutation result. Repository update callbacks may be retried and must not produce external side effects. A failed refresh or message delivery after a successful mutation must not repeat that mutation.

The existing common query supplies the count and ranges, while Session details supply time zones. Separate reads may reflect different snapshots if another caller changes the Session; do not present them as an atomic snapshot without a combined query. Confirmation always revalidates against current persisted state.

### 2.3. Repository and Persistence

Extend the existing Repository interface and SQLite implementation together if additional functionality is required, including recovery target enumeration.

Preserve the existing guarantees:

- Atomic data mutations.
- Consistent concurrent mutations of the same Session.
- At most one Open Session per group.
- Isolation of operations targeting specific Session IDs.
- Existing SQLite connection management and migration infrastructure.

Telegram-specific settings and Chat ID mappings must remain outside the Scheduling Repository's responsibilities.

---

## 3. Implementation Tasks

# Phase 1. Scheduling Foundation

### Task 01. Review and Complete Scheduling Functionality

**Implementation**

- Review existing use cases and DTOs required by the Telegram Adapter.
- Verify current Open Session and group Session queries.
- Verify personal Availability and common availability queries.
- Verify Session-specific targeting and idempotency of chat member departure operations.
- Add internal functionality to enumerate Open Session GroupIDs, SessionIDs, and submitters, and support Session-bound trusted recovery removal.
- Provide atomic mutation outcomes where required for correct notification classification.
- Extend Repository interfaces, SQLite implementations, and migrations where necessary.
- Preserve the existing security policy for inaccessible and nonexistent Sessions.

**Completion Criteria**

All Scheduling functionality required by the Telegram Adapter is available through the actual SQLite repository. No Telegram-specific policies are introduced into the Domain.

---

# Phase 2. Telegram Adapter Foundation Components

### Task 02. Time Zone Search

**Implementation**

- Implement local search using GeoNames city data.
- Support English city names, available Korean city names, and IANA Time Zone IDs.
- Include GeoNames alternate-name data where necessary.
- Distinguish cities with identical names using country and regional information.
- Support appropriate English and Korean result ordering.
- Return valid IANA Time Zone IDs.
- Document data sources and licensing requirements.

**Completion Criteria**

Users can resolve valid time zones through city names or time zone IDs without relying on an external search API.

### Task 03. Local Date and Time Slot Generation

**Implementation**

- Generate time slots for a selected local date in an IANA time zone.
- Generate 30-minute slots based on the actual progression of UTC time.
- Anchor consecutive slots to the beginning of the selected local date's actual UTC interval; include only slots wholly within that interval.
- Offer only valid slots starting at or after the current time for new input.
- Do not impose a predefined upper limit on selectable dates.
- Handle dates outside the SQLite repository's supported persisted UTC years 0000–9999 with an appropriate error; the absence of an arbitrary UI date limit does not extend the storage range.
- Exclude nonexistent local times during DST transitions.
- Distinguish repeated local times using UTC offsets or equivalent information.
- Treat nonexistent local dates as unavailable for selection.
- Exclude remaining intervals that cannot form a complete 30-minute slot from new input.
- Ensure IANA time zone data is available in the runtime environment.

**Completion Criteria**

Each generated slot corresponds to an accurate UTC TimeRange on both ordinary dates and dates affected by DST transitions.

### Task 04. Availability Editing Model

**Implementation**

- Initialize an editor from existing Availability.
- Support an empty editor for new submissions.
- Select and deselect slots across multiple dates.
- Normalize adjacent and overlapping time ranges.
- Preserve the exact UTC boundaries of existing TimeRanges.
- Distinguish unselected, partially selected, and fully selected slots.
- Selecting a partially selected slot adds the entire slot.
- Selecting a fully selected slot removes that slot's time range.
- Support exact removal of an existing time range.
- Preserve existing past ranges while preventing new selections in the past.
- Preserve existing UTC TimeRanges when changing the display time zone.
- Keep time zone changes in the editor until final submission; do not persist them through `UpdateTimeZone` during editing.
- Produce Availability suitable for final submission.
- Distinguish an empty editor from explicit Availability withdrawal.

**Completion Criteria**

Submitting existing Availability without changes preserves its exact time ranges. Slot editing and time zone changes do not introduce unintended time loss or shifts.

### Task 05. User Input State Management

**Implementation**

- Manage input state by group and user.
- Track the target Session ID, operation type, current step, and temporary data.
- Expire input state after 30 minutes of inactivity.
- Support resuming and explicitly cancelling existing input.
- Request confirmation before discarding an existing input flow to start another.
- Correlate text input with the corresponding prompt through Telegram replies.
- Remove completed, cancelled, expired, and invalidated input state.
- Protect in-memory state against concurrent access.

The manager signals an active-flow conflict and requires the current flow ID
for replacement. The Telegram UI will request and handle confirmation when
concrete input flows are implemented. Flow-specific data and transitions remain
part of those flows; Callback step validation is implemented in Task 06.

**Completion Criteria**

Multiple users in the same group can independently maintain input flows. Interrupted input and Bot restarts do not modify previously persisted Scheduling data.

### Task 06. Callback Identification and Validation

**Implementation**

- Distinguish public buttons from user-specific buttons.
- Respect Telegram's 64-byte Callback Data limit.
- Use persistent data identifiers for public buttons where practical.
- Associate user-specific buttons with temporary input state.
- Validate the group, user, target Session, input flow, and current step.
- Reject expired callbacks and callbacks belonging to previous input steps.
- Reject attempts to use another user's restricted buttons.
- Process public callbacks against current persisted data.

**Completion Criteria**

Expired buttons, outdated input steps, and another user's restricted buttons cannot incorrectly modify current input state or another Session.

### Task 07. Chat Identity and Settings Persistence

**Implementation**

- Create Telegram Adapter-specific SQLite tables.
- Use the initially observed Telegram Chat ID as the immutable GroupID.
- Maintain the current Telegram Chat ID separately.
- Register basic Groups and Supergroups using the same model.
- Resolve the immutable GroupID from the current Chat ID.
- Resolve the current Chat ID from the immutable GroupID.
- Support updating the current Chat ID upon receiving a Group Migration event.
- Handle repeated Migration events idempotently.
- Reject conflicting mappings without automatically merging unrelated records.
- Persist group-level language and notification settings.
- Reuse the existing SQLite connection and migration infrastructure.
- Add migrations without modifying checksummed applied migrations. The existing connection pools are private to the SQLite repository; provide an explicit shared ownership and access boundary for adapter persistence, including one shared connection for `:memory:` databases and closing connections only after all users stop.

**Completion Criteria**

Chat identity mappings and group settings are persisted in SQLite. A Telegram Chat ID change does not modify the Scheduling GroupID or existing Scheduling data.

### Task 08. Group-Based Request Execution Management

**Implementation**

- Execute requests belonging to the same GroupID sequentially.
- Execute requests belonging to different GroupIDs concurrently.
- Bound overall execution concurrency and pending queue capacity.
- Apply backpressure when queue capacity is exhausted.
- Prevent duplicate registration of queued or running UpdateIDs.
- Maintain a bounded in-memory record of recently completed UpdateIDs.
- Exclude queued and running UpdateIDs from deduplication record eviction.
- Clean up unused execution state.
- Support stopping new request intake and draining existing work.
- Preserve execution ordering through the immutable GroupID when the current Chat ID changes.

**Completion Criteria**

Requests belonging to the same group do not execute concurrently or out of normal reception order. Requests belonging to different groups can progress independently.

---

# Phase 3. Telegram Integration and Shared Functionality

### Task 09. Bot Runtime and Update Reception

**Implementation**

- Integrate the `github.com/go-telegram/bot` library.
- Receive Telegram Updates through Long Polling.
- Configure the Bot Token through environment variables.
- Connect the Scheduling Application, SQLite repository, and Telegram Adapter.
- Configure reception of required Update types.
- Forward Telegram Updates to the group-based request execution component.
- Support both basic Groups and Supergroups.
- Provide usage guidance in private chats. Ignore unsupported channel Updates; do not assume the Bot can respond there.
- Process Migration service messages before dispatching ordinary requests.
- Dispatch subsequent requests after the Migration mapping has been updated.
- Preserve ordering between existing queued requests and subsequent requests belonging to the same group.
- Serialize admission and mapping changes in reception order. Resolve duplicate migration messages from either old or new Chat ID using retained identity information; do not create a new group for a migration message before resolving it. Existing queued work must resolve the current Chat ID when making Telegram API calls.
- Stop or reject affected admissions on mapping conflict or failed persistence; never route them to a newly created unrelated group. Missed migration events remain out of scope.
- Advance the Polling Offset only after successful queue admission.
- Prevent Offset advancement from skipping earlier Updates that have not been successfully admitted.

Review the selected Telegram library's Update reception and Offset management behavior. Adjust the reception mechanism if necessary to satisfy the agreed processing policy.
Use an ordered, synchronous admission path, including explicit handling for filtered or unsupported Updates, so they can be acknowledged without blocking the offset or skipping an earlier unadmitted Update. Pin and verify the actual library version; handler configuration alone must not be assumed to control polling acknowledgements.

**Completion Criteria**

The actual Telegram Bot runs and receives Updates from multiple groups. The agreed execution ordering and Offset policies are maintained throughout the actual Update reception path.

### Task 10. User Identity and Access Authorization

**Implementation**

- Convert Telegram user and chat identifiers into Scheduling identifiers.
- Identify the actual sender of messages and Callback Queries.
- Verify current chat membership through `getChatMember`.
- Verify that the Bot has administrator privileges.
- Authorize administrator-only settings operations.
- Verify ownership of user-specific input operations.
- Restrict Scheduling requests from anonymous administrators and Bot accounts.
- Deny access when required authorization information cannot be verified.
- Return the same user-facing response for inaccessible and nonexistent Sessions.

**Completion Criteria**

Only current chat members can access Scheduling functionality belonging to their group. Button visibility alone does not grant authorization.

### Task 11. User Display Name Resolution

**Implementation**

- Retrieve Telegram user information using known user IDs.
- Display names and optionally usernames.
- Cache display information in memory for 10 minutes.
- Fall back to available identifying information when lookup fails.
- Keep display-name caching separate from authorization.
- Allow lookup failures for historical submitters in Confirmed Sessions.

**Completion Criteria**

Availability submitters can be distinguished by name. Display-name lookup failures do not prevent Scheduling operations.

### Task 12. Group Language Settings

**Implementation**

- Organize English and Korean message resources.
- Use English as the default language.
- Implement the `/language` command.
- Restrict language changes to administrators.
- Persist language settings in SQLite.
- Apply the current language to newly created or updated screens.

**Completion Criteria**

Each group can independently configure its language, and the setting survives Bot restarts.

### Task 13. Group Notification Settings

**Implementation**

- Implement Default, Silent, and Off notification modes.
- Implement the `/notifications` command.
- Restrict notification setting changes to administrators.
- Persist notification settings in SQLite.
- Apply event-specific notification policies in Default mode.
- Send Bot group messages silently in Silent mode.
- Suppress automatic announcements in Off mode.
- Preserve explicitly requested screens, prompts, operation results, and error responses in Off mode.
- Separate Scheduling operation results from Telegram notification delivery results.

**Completion Criteria**

Notification settings survive Bot restarts, and messages are delivered according to the selected notification mode.

---

# Phase 4. Session Management

### Task 14. Main Menu and Basic Navigation

**Implementation**

- Provide welcome and initial setup guidance when the Bot is added.
- Implement `/start`, `/menu`, and `/cancel`.
- Generate the main menu dynamically based on whether an Open Session exists.
- Implement Inline Keyboard navigation.
- Update existing menu messages where appropriate.
- Support returning to the previous screen and main menu.
- Support resuming or cancelling existing input.
- Expose only functionality that has already been implemented.

**Completion Criteria**

The Bot displays an appropriate menu for the group's current state. Basic navigation and input cancellation work correctly.

### Task 15. Session Listing and Details

**Implementation**

- Retrieve Sessions belonging to the current group.
- Display the Open Session first.
- Display Confirmed Sessions in Ongoing, Upcoming, and Past order while preserving the Application's existing detailed sorting policy.
- Display three Sessions per page.
- Implement Open Session detail screens.
- Implement Confirmed Session detail screens.
- Display titles, statuses, submission counts, and confirmed time ranges where applicable.
- Display confirmed times in the distinct time zones of the submitters.
- Support viewing historical Confirmed Sessions.
- Handle nonexistent and inaccessible Sessions consistently.

**Completion Criteria**

All group Sessions persisted in SQLite can be accessed through Session listing and detail screens.

### Task 16. Session Creation

**Implementation**

- Offer Session creation when no Open Session exists.
- Prompt for a title and validate the corresponding reply.
- Trim leading and trailing whitespace and enforce a maximum of 50 Unicode code points.
- Allow duplicate titles.
- Handle input cancellation and expiration.
- Create the Session through the Application.
- Display the Session detail screen after successful creation.
- Preserve the invariant of at most one Open Session per group.
- Announce creation according to the notification policy.

**Completion Criteria**

A Session can be created through Telegram and persisted in SQLite. The created Session remains accessible after a Bot restart.

### Task 17. Session Title Modification

**Implementation**

- Allow title modification for Open Sessions.
- Display the existing title and prompt for a replacement.
- Apply the same Telegram-specific title validation policy as Session creation.
- Handle input cancellation and expiration.
- Verify the target Session's current state and access permissions.
- Persist the modification and refresh the detail screen.
- Announce the modification according to the notification policy.
- Preserve access to existing titles exceeding 50 characters.

**Completion Criteria**

An Open Session's title can be modified and persisted. Confirmed Sessions cannot be modified.

### Task 18. Session Deletion

**Implementation**

- Support deleting both Open and Confirmed Sessions.
- Display the deletion target and explain that deletion is irreversible.
- Provide a user-specific deletion confirmation button.
- Revalidate the target Session and authorization upon final confirmation.
- Permanently delete the Session through the Application.
- Invalidate input state associated with the deleted Session.
- Display the deletion result and apply the notification policy.

**Completion Criteria**

The target Session and its associated Scheduling data are removed from SQLite. Outdated deletion requests cannot affect another Session.

---

# Phase 5. Availability and Session Confirmation

### Task 19. Availability Withdrawal

**Implementation**

- Retrieve the requesting user's existing submission in an Open Session.
- Display an Availability withdrawal confirmation screen.
- Provide a user-specific confirmation button.
- Remove the user's entire submission.
- Remove the associated time zone and Availability information.
- Invalidate input state associated with editing the withdrawn submission.
- Display the withdrawal result and apply the notification policy.

**Completion Criteria**

A user can withdraw their Availability, and the submission is removed from SQLite. The Session itself remains intact.

### Task 20. Availability Submission and Editing

**Implementation**

- Provide entry points for submitting and editing Availability in an Open Session.
- Distinguish new submissions from editing existing submissions.
- Require time zone selection for new submissions.
- Reuse the stored time zone when editing existing submissions.
- Integrate city search and time zone changes.
- Provide the GeoNames attribution and license information described by the search component where users can find it.
- Provide local date selection and 30-minute slot selection.
- Support Availability editing across multiple dates.
- Distinguish unselected, partially selected, and fully selected slots.
- Provide a summary screen for viewing and removing exact existing time ranges.
- Preserve existing UTC TimeRanges when changing the time zone.
- Support resuming, cancelling, and expiring availability editing.
- Display a summary of selected time ranges before final submission.
- Reject empty submissions and direct users to explicit withdrawal functionality.
- Replace and persist the complete Availability through the Application.
- Display current persisted data after successful submission.
- Apply the appropriate notification policy for initial submissions and subsequent edits.

**Completion Criteria**

Users can select their time zone and Availability through Telegram and persist the result in SQLite. Editing or cancelling an input flow does not introduce unintended changes to existing Availability.

### Task 21. Submitted Availability Viewing

**Implementation**

- Display Availability submissions belonging to a Session.
- Display each submitter's name and submitted time zone.
- Display exact time ranges in each submitter's local time.
- Provide pagination where necessary.
- Support viewing submissions in both Open and Confirmed Sessions.
- Display an appropriate message when no submissions exist.
- Do not maintain a complete chat membership roster or a list of non-submitters.

**Completion Criteria**

Current chat members can view the persisted Availability submissions belonging to a Session.

### Task 22. Common Availability Viewing

**Implementation**

- Use the Application's existing intersection calculation functionality.
- Explicitly request a minimum duration of 30 minutes.
- Display common availability at or after the current time.
- Display each range's start, end, and duration.
- Display ranges in the distinct time zones of the submitters.
- Include local dates when dates differ across time zones.
- Display the number of submissions included in the intersection.
- Distinguish between no submissions and no qualifying common availability.
- Support result pagination.
- Prepare the integration point for Session confirmation.

**Completion Criteria**

Users can accurately view common availability calculated from actual persisted submissions.

### Task 23. Session Confirmation

**Implementation**

- Allow users to select a confirmation range from common availability.
- Support confirming an entire common availability range.
- Generate selection boundaries at 30-minute intervals anchored to the beginning of the common range.
- Include the exact end of the common range as a selectable boundary.
- Enforce a minimum confirmation duration of 30 minutes.
- Allow confirmation of an entire common range even when its duration is not a multiple of 30 minutes.
- Do not round or shift selected times to align with a particular time zone's clock boundaries.
- Display the title, selected time range, duration, time zone representations, and submission count on the final confirmation screen.
- Explain that confirmation is irreversible and the Session cannot subsequently be modified.
- Revalidate authorization, Session status, and the selected time range upon final confirmation.
- Confirm the Session through the Application using the latest persisted Availability.
- Request a refreshed common availability query when an outdated selection is no longer valid.
- Invalidate editing state associated with the Confirmed Session.
- Display the confirmation result and apply the notification policy.

**Completion Criteria**

A valid common availability range can be confirmed and persisted in SQLite. The Confirmed Session cannot be modified, and a new Open Session can subsequently be created within the same group.

---

# Phase 6. Chat Membership Changes and Recovery

Do not introduce a separate membership registration system or maintain a complete chat membership roster. Telegram remains responsible for chat membership. SyncUp uses observable membership changes and current membership information to manage Scheduling access and existing submissions.

### Task 24. Chat Member Arrival and Departure Handling

**Implementation**

- Receive and interpret Telegram `chat_member` Updates.
- Distinguish transitions representing chat member arrival and departure.
- Do not perform separate Scheduling registration when a user joins.
- Remove a departing user's Availability from the current Open Session.
- Remove temporary input state belonging to the departing user.
- Preserve submissions belonging to Confirmed Sessions.
- Do not restore previous Availability when a user rejoins.
- Process normally received arrival and departure events through the group's sequential execution path.
- Handle duplicate departure events and absent submissions without errors.
- Verify current chat membership when event ordering or freshness cannot be established following a failure.
- Treat replay after restart or eviction from the bounded deduplication record as potentially uncertain; do not claim all stale events are detectable without durable history.
- Preserve existing submissions when processing an uncertain departure event if the user is currently a chat member.
- Do not interpret membership lookup failures as evidence of departure.
- Apply the notification policy when Availability is removed.

The core requires stale departures not to remove post-rejoin submissions. Because the adapter does not keep durable membership generations or Update history, it cannot always prove whether an event is stale after a failure. When freshness is not established, fail safe using the current-membership rule above; document and test the remaining observational limitation rather than claiming an unconditional guarantee.

**Completion Criteria**

A normally received departure event removes the departing user's Open Session submission from SQLite. Under normal processing order, departure, rejoining, and subsequent resubmission do not result in incorrect removal of the new submission.

### Task 25. Startup and Administrator Privilege Recovery

**Implementation**

- Enumerate groups with Open Sessions when the Bot starts.
- Retrieve submitter IDs associated with each Open Session.
- Verify current Telegram membership only for known submitters.
- Remove submissions belonging to users confirmed to be no longer present in the group.
- Target the specific Session ID inspected during recovery.
- Process recovery through the same group-based sequential execution path as ordinary requests.
- Track recovery readiness independently for each group.
- Restrict Scheduling functionality until recovery for the corresponding group is complete.
- Establish readiness before admitting scheduling work, including groups with no Open Session and newly observed groups; do not let later requests overtake pending recovery. Treat absent or unresolved Chat ID mappings and unverified Bot privileges as not ready.
- Retry recovery following transient Telegram API failures.
- Schedule retries without blocking the only per-group executor while waiting; retain the readiness gate until successful reconciliation. Report persistent failures for diagnosis.
- Do not remove submissions based on unverified membership information.
- Perform the same recovery procedure when administrator privileges are restored or the Bot is re-added.
- Exclude Confirmed Sessions from recovery.

Do not attempt to reconstruct unobserved departure and rejoining histories. Recovery is based on currently verifiable membership information.

**Completion Criteria**

Following a Bot restart or administrator privilege restoration, existing Open Session submissions are reconciled with currently verifiable chat membership. Groups that have completed recovery can resume normal operation without waiting for other groups.

### Task 26. Bot Status Changes and Group Migration

**Implementation**

- Receive and interpret Telegram `my_chat_member` Updates.
- Handle Bot addition, removal, and administrator privilege changes.
- Restrict Scheduling functionality when administrator privileges are lost.
- Preserve existing Scheduling data and group settings when the Bot is removed.
- Clear temporary input state belonging to the group when the Bot is removed.
- Connect Bot re-addition and administrator privilege restoration to the recovery procedure.
- Verify the complete transition from a basic Group to a Supergroup.
- Verify handling of `migrate_to_chat_id` and `migrate_from_chat_id` service messages.
- Preserve the initial GroupID while updating the current Chat ID.
- Verify access to existing Sessions and settings through the updated Chat ID.
- Use the current Chat ID for Telegram API requests after Migration.
- Verify handling of duplicate Migration events and conflicting mappings.
- Do not implement automatic recovery of missed Migration events.

**Completion Criteria**

Bot privilege and chat status changes are correctly reflected in Scheduling access. Existing Sessions and settings remain accessible following a normally observed Group Migration.

---

# Phase 7. Reliability and Final Integration

### Task 27. Error Handling and Graceful Shutdown

Integrate the error handling and execution controls implemented throughout the preceding tasks and verify their behavior in the actual runtime environment.

**Implementation**

- Ensure consistent user-facing responses for Application error categories.
- Return identical responses for inaccessible and nonexistent Sessions.
- Appropriately acknowledge all Callback Queries.
- Handle Telegram API timeouts and transient failures.
- Implement bounded retries that respect Rate Limit `retry_after` values.
- Avoid unnecessary retries for permanent API failures.
- Do not re-execute completed Scheduling operations because message delivery failed.
- Accept possible duplicate messages when delivery outcomes are uncertain.
- Implement structured logging and error reporting.
- Stop accepting new Updates upon receiving a shutdown signal.
- Allow up to 30 seconds for queued and running work to complete.
- Cancel remaining work and discard unprocessed queued requests after the grace period.
- Acknowledged but discarded work may be lost even on a graceful shutdown timeout; cancellation is not proof that an in-flight database commit did not succeed. Wait for workers to stop before closing their database connections.
- Preserve atomic data mutations throughout shutdown.
- Clean up runtime state and close SQLite connections.

**Update Processing Guarantees**

- Preserve request ordering within each group during normal execution.
- Prevent duplicate queued, running, and recently completed Updates within the bounded in-memory deduplication scope.
- Advance the Polling Offset after successful queue admission.
- Accept possible loss of unprocessed Updates and re-execution of some Updates following abnormal termination.
- Do not guarantee complete deduplication across Bot restarts.
- Preserve existing Scheduling invariants and database atomicity regardless of abnormal termination.
- Do not introduce persistent Update records or an exactly-once processing system.

**Completion Criteria**

The Bot handles transient API failures and graceful shutdown. Possible Update loss or re-execution following abnormal termination does not violate Scheduling invariants or database consistency.

### Task 28. End-to-End Integration and Deployment Readiness

**Verification**

- Bot addition and initial setup.
- English and Korean language support.
- Group notification settings.
- Session creation, listing, title modification, and deletion.
- Availability submission, editing, withdrawal, and viewing.
- Preservation of existing non-slot-aligned TimeRanges.
- Partial-slot selection and removal, past-only editing state, and cancellation after a temporary time zone change.
- Time zone changes and DST transition handling.
- Nonexistent local dates, incomplete day-end slots, and confirmation ranges with non-aligned exact ends.
- Common availability queries and Session confirmation.
- Outdated callbacks and expired input handling.
- User and group authorization isolation.
- Sequential request execution within the same group.
- Concurrent request execution across different groups.
- SQLite persistence and data access following restarts.
- Chat member departure, rejoining, and resubmission.
- Submission recovery following Bot restarts.
- Administrator privilege loss and restoration.
- Bot removal and re-addition.
- Data preservation following Group-to-Supergroup Migration.
- Duplicate migration messages from both Chat IDs, queued work across migration, and mapping conflicts.
- Recovery against an inspected Session that is confirmed or deleted and replaced during membership lookup; no cleanup may affect the replacement.
- Queue saturation, polling offset advancement, replay within and beyond the in-memory deduplication window, and a shutdown drain timeout.
- Graceful shutdown and the accepted limitations of abnormal termination.

**Completion Criteria**

All essential functionality works together in the actual Telegram environment using SQLite persistence. Production deployment is permitted only after all essential tasks, including chat membership changes and recovery, have been completed.

---

## 4. Out of Scope for the Initial Implementation

- Scheduling through private chats.
- Group message interfaces visible exclusively to individual users.
- Automatic time zone suggestions based on previous Sessions.
- Bulk Availability input through direct start and end time selection.
- Persistent input editing state.
- Individual notification settings.
- Persistent user profiles and complete chat membership rosters.
- Perfect reconstruction of missed Telegram events.
- Automatic recovery of missed Group Migration events.
- Persistent Update records and complete deduplication across restarts.
- Exactly-once processing.
- Persistent message delivery queues and transactional outbox mechanisms.
- External message brokers.
- Distributed locking and multiple Bot instances.
- Fine-grained concurrent processing within the same group.
- PostgreSQL migration.
- Kakao Adapter implementation.

---

## 5. Implementation Progress Checklist

### Phase 1. Scheduling Foundation

- [x] Task 01. Review and Complete Scheduling Functionality

### Phase 2. Telegram Adapter Foundation Components

- [x] Task 02. Time Zone Search
- [x] Task 03. Local Date and Time Slot Generation
- [x] Task 04. Availability Editing Model
- [x] Task 05. User Input State Management
- [ ] Task 06. Callback Identification and Validation
- [ ] Task 07. Chat Identity and Settings Persistence
- [ ] Task 08. Group-Based Request Execution Management

### Phase 3. Telegram Integration and Shared Functionality

- [ ] Task 09. Bot Runtime and Update Reception
- [ ] Task 10. User Identity and Access Authorization
- [ ] Task 11. User Display Name Resolution
- [ ] Task 12. Group Language Settings
- [ ] Task 13. Group Notification Settings

### Phase 4. Session Management

- [ ] Task 14. Main Menu and Basic Navigation
- [ ] Task 15. Session Listing and Details
- [ ] Task 16. Session Creation
- [ ] Task 17. Session Title Modification
- [ ] Task 18. Session Deletion

### Phase 5. Availability and Session Confirmation

- [ ] Task 19. Availability Withdrawal
- [ ] Task 20. Availability Submission and Editing
- [ ] Task 21. Submitted Availability Viewing
- [ ] Task 22. Common Availability Viewing
- [ ] Task 23. Session Confirmation

### Phase 6. Chat Membership Changes and Recovery

- [ ] Task 24. Chat Member Arrival and Departure Handling
- [ ] Task 25. Startup and Administrator Privilege Recovery
- [ ] Task 26. Bot Status Changes and Group Migration

### Phase 7. Reliability and Final Integration

- [ ] Task 27. Error Handling and Graceful Shutdown
- [ ] Task 28. End-to-End Integration and Deployment Readiness
