# SyncUp — Telegram Adapter Implementation TODO

## 1. Implementation Scope and Principles

- Preserve the existing Scheduling Domain, Application, and Persistence architecture.
- The Telegram Adapter invokes existing Application use cases without duplicating Scheduling business rules.
- Repository interfaces and associated types belong to the consuming package; concrete database implementations belong to Persistence.
- The composition root owns the database lifecycle and constructs repositories as peers. Database connection management remains separate from repository operations.
- Each task must have a clearly defined responsibility and completion criteria. Completed functionality must be independently verifiable. Implement in the listed order; introduce shared functionality at its first real use and extend it in later features. Do not require an unimplemented screen to complete a task.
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

### Execution Order and Status

Tasks 01–05 retain their original numbers and are recorded as implemented based on the shared code. Their UI integration is explicitly covered by later tasks. Remaining tasks are renumbered; original task numbers are shown for traceability. No previously agreed business policy is changed. The remaining task grouping and implementation order are revised; completed tasks are not reopened except for concrete integration needs. All intermediate Bot runs are development-only.

For every new feature: implement the actual entry point, authorization, input/callback validation, persistence when applicable, response/error handling, and navigation together. Only expose completed features. Use the same group execution path for all state-changing work and reconciliation.


# Phase 1. Completed Foundations


### Task 01. Review and Complete Scheduling Functionality

**Status:** Implemented; integration remains where applicable.  
**Original task(s):** 01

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


### Task 02. Time Zone Search

**Status:** Implemented; integration remains where applicable.  
**Original task(s):** 02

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

**Status:** Implemented; integration remains where applicable.  
**Original task(s):** 03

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

**Status:** Implemented; integration remains where applicable.  
**Original task(s):** 04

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

**Status:** Implemented; integration remains where applicable.  
**Original task(s):** 05

**Implementation**

- Manage input state by group and user.
- Track the target Session ID, operation type, current step, and user-entered form values.
- Expire input state after 30 minutes of inactivity.
- Support resuming and explicitly cancelling existing input.
- Request confirmation before discarding an existing input flow to start another.
- Correlate text input with the corresponding prompt through Telegram replies.
- Remove completed, cancelled, expired, and invalidated input state.
- Protect in-memory state against concurrent access.

The manager signals an active-flow conflict and requires the current flow ID
for replacement. The Telegram UI will request and handle confirmation when
concrete input flows are implemented. Flow-specific data and transitions remain
part of those flows; Callback step validation is integrated with the actual UI flows in later tasks.

**Completion Criteria**

Multiple users in the same group can independently maintain input flows. Interrupted input and Bot restarts do not modify previously persisted Scheduling data.

**Implemented design:** InputKey, InputStateManager, typed InputFlowData and AvailabilityEditor integration point; synchronized access via UpdateData, metadata-only snapshots, flow identity, prompt correlation, expiration and invalidation. Actual screens and concrete flow transitions remain pending.


# Phase 2. Persistent Identity and Running Bot


### Task 06. Chat Identity and Settings Persistence

**Status:** Implemented; runtime integration remains in later tasks.  
**Original task(s):** 07

**Implementation**

- Create Telegram Adapter-specific SQLite tables.
- Use the initially observed Telegram Chat ID as the immutable GroupID.
- Maintain the current Telegram Chat ID separately.
- Register basic Groups and Supergroups using the same model.
- Resolve the immutable GroupID from the current Chat ID.
- Resolve the current Chat ID from the immutable GroupID.
- Support updating the current Chat ID upon receiving a Group Migration event.
- Handle repeated Migration events idempotently.
- Reject conflicting mappings without merging group data. If the new Chat ID was registered before the migration event, pause new work and drain already admitted duplicate-group work. An empty duplicate may then be removed only when its settings are defaults, it has no Sessions, and it has no queued or running work or active input. Reserve the duplicate against new work and input while atomically removing it and updating the original mapping.
- Persist group-level language and notification settings.
- Reuse the existing SQLite connection and migration infrastructure.
- Add migrations without modifying checksummed applied migrations. The independently owned SQLite database supplies both repositories, including one shared connection for `:memory:` databases. Close it only after all users stop.

- Persist default English and Default notification settings from first registration; implement their interactive settings screens later. Store the initial and current Chat IDs in a single group table so both endpoints can be resolved; do not maintain a separate history or membership roster.

**Completion Criteria**

Chat identity mappings and group settings are persisted in SQLite. A Telegram Chat ID change does not modify the Scheduling GroupID or existing Scheduling data.


### Task 07. Bot Runtime, Ordered Update Reception and Group Execution

**Status:** Implemented; verification in actual Telegram groups remains pending.

**Original task(s):** 08, 09


#### Group-Based Request Execution Management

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

- Implement the executor together with actual ordered polling admission, rather than designing an unused execution framework. Introduce shutdown control, bounded API retry, structured logging and callback acknowledgement at the first point they are used. Do not admit Scheduling operations until authorization and recovery are connected. Use the development runtime to verify actual reception, ordering, migration and shutdown without exposing incomplete Scheduling actions.

**Completion Criteria**

Requests belonging to the same group do not execute concurrently or out of normal reception order. Requests belonging to different groups can progress independently.


#### Bot Runtime and Update Reception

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
- Stop polling and log unexpected mapping conflicts or persistence failures without acknowledging the failed Update or routing it to an unrelated group. Missed migration events and automatic recovery are out of scope.
- Advance the Polling Offset only after successful queue admission.
- Prevent Offset advancement from skipping earlier Updates that have not been successfully admitted.

Review the selected Telegram library's Update reception and Offset management behavior. Adjust the reception mechanism if necessary to satisfy the agreed processing policy.
Use an ordered, synchronous admission path, including explicit handling for filtered or unsupported Updates, so they can be acknowledged without blocking the offset or skipping an earlier unadmitted Update. Pin and verify the actual library version; handler configuration alone must not be assumed to control polling acknowledgements.

**Completion Criteria**

The actual Telegram Bot runs and receives Updates from multiple groups. The agreed execution ordering and Offset policies are maintained throughout the actual Update reception path.


### Task 08. User Identity and Access Authorization

**Status:** Implemented; Scheduling screens are introduced in later tasks.

**Original task(s):** 10

**Implementation**

- Convert Telegram user and chat identifiers into Scheduling identifiers.
- Identify the actual sender of messages and Callback Queries.
- Verify current chat membership through `getChatMember`.
- Verify that the Bot has administrator privileges.
- Authorize administrator-only settings operations.
- Provide verified group and user identities for handlers to check ownership of user-specific input operations through the Input State Manager as those flows are implemented.
- Restrict Scheduling requests from anonymous administrators and Bot accounts. Use stable platform-scoped numeric identifiers, never usernames as identity. All current group members have equal Scheduling permissions; only settings require administrator privileges. No creator-only privilege or explicit participant registration.
- Deny access when required authorization information cannot be verified.
- At the handler boundary, return the same user-facing response for inaccessible and nonexistent Sessions using Scheduling errors. Session handlers will apply this policy as they are implemented.

- Establish a common authorization boundary before exposing any Scheduling screen or mutation. Resolve group identity before authorization. Verify actual callback sender and current membership independently of button ownership; use current Chat ID. Membership status must account for restricted members who are still members. No public Scheduling UI is exposed in this task.

**Completion Criteria**

Only current chat members can access Scheduling functionality belonging to their group. Button visibility alone does not grant authorization.


### Task 09. Group Readiness, Membership Changes, Bot Lifecycle and Recovery

**Status:** Implemented; verification in actual Telegram groups remains pending.
**Original task(s):** 25, 26, 24


#### Startup and Administrator Privilege Recovery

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
- Mark the group Blocked and stop automatic retries when the Bot's own membership lookup confirms it was kicked, or when current membership confirms administrator access is absent. Match only known Bot-removal responses; other Forbidden errors remain unverified and retryable. Resume recovery on Bot re-addition, privilege restoration, or an authorized request, without deleting Sessions or group settings.
- Schedule retries without blocking the only per-group executor while waiting; retain the readiness gate until successful reconciliation. Report persistent failures for diagnosis.
- Do not remove submissions based on unverified membership information.
- Perform the same recovery procedure when administrator privileges are restored or the Bot is re-added.
- Exclude Confirmed Sessions from recovery.

Do not attempt to reconstruct unobserved departure and rejoining histories. Recovery is based on currently verifiable membership information.

- Build readiness, Bot lifecycle and member-event handling together in this task, using the already running executor and authorization boundary. Register required update types in runtime. Keep readiness closed until reconciliation succeeds; retry without blocking unrelated groups. Initially no interactive Scheduling UI is exposed. Implement departure notification delivery using the persisted notification mode and English/Korean resources here, as the first actual automatic announcement; reuse that delivery path later. Implement welcome/setup guidance on Bot addition here, using only available commands and capabilities; extend the menu as features become available. Invalidate only the departing user's input (not other users' input); add a key-scoped clearing operation to the existing manager as needed. Process recovery removals and observed departures with atomic outcomes. Do not announce unsuccessful or no-op removals. Preserve confirmed data.

**Completion Criteria**

Following a Bot restart or administrator privilege restoration, existing Open Session submissions are reconciled with currently verifiable chat membership. Groups that have completed recovery can resume normal operation without waiting for other groups.


#### Bot Status Changes and Group Migration

**Implementation**

- Receive and interpret Telegram `my_chat_member` Updates.
- Handle Bot addition, removal, and administrator privilege changes.
- Restrict Scheduling functionality when administrator privileges are lost.
- Preserve existing Scheduling data and group settings when the Bot is removed.
- Clear input state belonging to the group when the Bot is removed.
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


#### Chat Member Arrival and Departure Handling

**Implementation**

- Receive and interpret Telegram `chat_member` Updates.
- Distinguish transitions representing chat member arrival and departure.
- Do not perform separate Scheduling registration when a user joins.
- Remove a departing user's Availability from the current Open Session.
- Remove input state belonging to the departing user.
- Preserve submissions belonging to Confirmed Sessions.
- Do not restore previous Availability when a user rejoins.
- Process normally received arrival and departure events through the group's sequential execution path.
- Handle duplicate departure events and absent submissions without errors.
- Verify current chat membership when event ordering or freshness cannot be established following a failure.
- Treat replay after restart or eviction from the bounded deduplication record as potentially uncertain; do not claim all stale events are detectable without durable history.
- Preserve existing submissions when processing an uncertain departure event if the user is currently a chat member.
- Do not interpret membership lookup failures as evidence of departure. For a normally ordered, fresh departure, remove the old submission even if the user has already rejoined by the time of processing; use current membership as a fallback only when freshness is uncertain.
- Apply the notification policy when Availability is removed.

The core requires stale departures not to remove post-rejoin submissions. Because the adapter does not keep durable membership generations or Update history, it cannot always prove whether an event is stale after a failure. When freshness is not established, fail safe using the current-membership rule above; document and test the remaining observational limitation rather than claiming an unconditional guarantee.

The runtime treats both member and Bot membership events dated at or before its startup, and events whose Update ID does not advance the last processed ID for the group, as uncertain. Other events are treated as fresh. Telegram timestamps have one-second resolution and neither timestamps nor the bounded in-memory observations establish a durable membership history; an undetectable stale event remains a documented limitation. Recovery retries unverified lookup failures, including forbidden responses; confirmed loss of Bot access or administrator privileges waits for a corresponding state change. An authorized request can also trigger reconciliation after privileges are restored. An uncertain Bot event that indicates a possible interruption triggers reconciliation even when current administrator privileges are verified.

**Completion Criteria**

A normally received departure event removes the departing user's Open Session submission from SQLite. Under normal processing order, departure, rejoining, and subsequent resubmission do not result in incorrect removal of the new submission.


# Phase 3. First Usable Screens and Session Management


### Task 10. Main Menu, Public Callbacks, Session Listing and Details

**Status:** Implemented; verification in actual Telegram groups remains pending.
**Original task(s):** 14, 15 (plus relevant portions of 06)


#### Main Menu and Basic Navigation

**Implementation**

- Extend the welcome and initial setup guidance implemented in the lifecycle task to the available menu features.
- Implement `/start`, `/menu`, and `/cancel`.
- Generate the main menu dynamically based on whether an Open Session exists.
- Implement Inline Keyboard navigation.
- Update existing menu messages where appropriate.
- Support returning to the previous screen and main menu.
- Connect cancellation and navigation to InputStateManager; complete actual resume behavior with the first concrete input flow in Task 12.
- Expose only functionality that has already been implemented.

- Implement public callback identification and validation with the first real navigation buttons: enforce 1–64 UTF-8 bytes, use persistent action/target identifiers where practical, resolve group from the actual update, authorize current membership, validate Session belongs to group, and load current persisted data. Acknowledge every callback, including invalid ones. Public buttons should remain usable after restart where practical. Do not introduce generic callback registries or speculative payloads. Use English/Korean resources and existing persisted group language from the first screen. Group-visible owner-restricted buttons are not private messages. No pinning or private-chat scheduling. Implement requested response delivery with notification mode semantics from the first screen. /cancel and /menu use the existing InputStateManager; actual resume and replacement confirmation behavior is connected with the first input flow. Do not expose a create button until creation is implemented. A group with no Sessions may show an empty list and available navigation.

**Completion Criteria**

The Bot displays an appropriate menu for the group's current state. Basic navigation works, including safe cancellation when no input flow exists. Actual input resumption and cancellation are verified in Task 12.


#### Session Listing and Details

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


### Task 11. Group Language and Notification Settings

**Status:** Implemented; verification in actual Telegram groups remains pending.
**Original task(s):** 12, 13 (plus relevant portions of 06)


#### Group Language Settings

**Implementation**

- Organize English and Korean message resources.
- Replace the interim bilingual strings from Task 10 with a language-independent localization structure before introducing additional user-facing features.
- Use English as the default language.
- Implement the `/language` command.
- Restrict language changes to administrators.
- Persist language settings in SQLite.
- Apply the current language to newly created or updated screens.

- Implement actual administrator-only settings screens on the established navigation and callback path. Apply the persisted settings immediately to new/updated screens; preserve old messages. Complete event-specific delivery behavior incrementally in each mutation task, rather than inventing event producers or fake buttons. Use current persisted settings for each delivery. If settings use user-specific buttons, implement their owner, group, current prompt/step and expiration validation here, then extend that mechanism to input flows in Task 12. Verify administrator privileges again on execution.

**Completion Criteria**

Each group can independently configure its language, and the setting survives Bot restarts.


#### Group Notification Settings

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

**Default delivery policy (apply when each event is implemented):**

| Event | Default delivery |
|---|---|
| Session creation, confirmation, deletion | Normal group announcement |
| Title modification, first Availability submission, withdrawal, departure removal | Silent group announcement |
| Availability replacement | Update the requesting user’s group-visible editing/result screen |
| Explicit queries, prompts and results | Requested screen or response |
| Unauthorized or expired callback | Callback response to the invoking user |
| Invalid input or internal error | Appropriate prompt, callback response or concise error |

Silent mode makes Bot group messages silent; Off suppresses automatic announcements only. Explicit results must remain available in every mode. Do not duplicate a response solely to produce an announcement.


### Task 12. Session Creation

**Status:** Implemented; verification in actual Telegram groups remains pending.
**Original task(s):** 16 (plus relevant portions of 06)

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

- Connect InputStateManager to the first actual input flow: prompt reply correlation, 30-minute inactivity, cancellation, resumption, and explicit confirmation before replacing an active flow. Complete and reuse user-specific callback validation for input flows (including replacement confirmation): bind to actual group, owner, target Session when applicable, FlowID and current step/screen identity; reject expired, outdated and other-user requests. Keep callback data within 1–64 UTF-8 bytes using short references to in-memory state as needed. Never accept an earlier screen merely because its FlowID is still current. Apply these rules to all later restricted buttons. Validate membership and current persisted state before final operations. Keep API/DB calls outside InputStateManager locks. Do not repeat successful mutations after failed refresh or notification. Expose creation in the main menu only after it works.

An unconfirmed replacement is stored separately from the current input, which remains usable. A valid replacement request or decision renews the input inactivity timeout; invalid or outdated actions do not. Filter unrelated replies before membership checks and recovery. Selective title prompts identify their initiating user; current group membership and input ownership are still checked when a reply arrives. Terminal Session errors invalidate the affected flow, while recoverable failures leave it available for retry.

**Completion Criteria**

A Session can be created through Telegram and persisted in SQLite. The created Session remains accessible after a Bot restart.


### Task 13. Session Title Modification

**Status:** Implemented; verification in actual Telegram groups remains pending.
**Original task(s):** 17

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


### Task 14. Session Deletion

**Status:** Implemented; verification in actual Telegram groups remains pending.
**Original task(s):** 18 (plus relevant portions of 06)

**Implementation**

- Support deleting both Open and Confirmed Sessions.
- Display the deletion target and explain that deletion is irreversible.
- Provide a user-specific deletion confirmation button.
- Revalidate the target Session and authorization upon final confirmation.
- Permanently delete the Session through the Application.
- Invalidate input state associated with the deleted Session.
- Display the deletion result and apply the notification policy.

- Reuse restricted callback validation, including step/screen identity and exact target Session; recheck authorization and persisted state. Invalidate all input targeting the deleted Session, not a later replacement.

**Completion Criteria**

The target Session and its associated Scheduling data are removed from SQLite. Outdated deletion requests cannot affect another Session.


# Phase 4. Availability and Confirmation


### Task 15. Availability Withdrawal

**Status:** Implemented; verification in actual Telegram groups remains pending.
**Original task(s):** 19 (plus relevant portions of 06)

**Implementation**

- Retrieve the requesting user's existing submission in an Open Session.
- Display an Availability withdrawal confirmation screen.
- Provide a user-specific confirmation button.
- Remove the user's entire submission.
- Remove the associated time zone and Availability information.
- Invalidate input state associated with editing the withdrawn submission.
- Display the withdrawal result and apply the notification policy.

- Apply the shared input ownership, expiry and confirmation rules. Invalidate the requesting user's matching editing state only. Expose withdrawal wherever an existing submission is available, without requiring submission UI to exist yet.

The Scheduling withdrawal operation reports the outcome of its successful atomic update. A no-op withdrawal is acknowledged without a withdrawal announcement.

**Completion Criteria**

A user can withdraw their Availability, and the submission is removed from SQLite. The Session itself remains intact.


### Task 16. Availability Submission and Editing

**Status:** Implemented; real Telegram group verification pending.
**Original task(s):** 20 (plus relevant portions of 06)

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
- Display current persisted data after successful submission. Keep existing persisted Availability unchanged until final submission succeeds; a restart or cancellation loses only unsubmitted edits.
- Apply the appropriate notification policy for initial submissions and subsequent edits.

- Reuse completed time zone search, slot generation and AvailabilityEditor. Store typed input flow data via InputStateManager.UpdateData; do not serialize editor state. Validate current flow and screen before mutating it, including old buttons after time zone/date changes. Keep locked operations limited to in-memory state; do not retain mutable editor references outside the manager. Obtain display snapshots and final submission values safely. Connect resumption, replacement confirmation, cancellation and expiration to the actual editing flow. Expose submit/edit buttons only when complete.

**Completion Criteria**

Users can select their time zone and Availability through Telegram and persist the result in SQLite. Editing or cancelling an input flow does not introduce unintended changes to existing Availability.


### Task 17. Submitted Availability Viewing and Display Name Resolution

**Status:** Implemented; real Telegram group verification pending.
**Original task(s):** 11, 21


#### User Display Name Resolution

**Implementation**

- Retrieve Telegram user information using known user IDs.
- Display names and optionally usernames.
- Cache display information in memory for 10 minutes.
- Fall back to available identifying information when lookup fails.
- Keep display-name caching separate from authorization.
- Allow lookup failures for historical submitters in Confirmed Sessions.

- Implement display-name lookup and its cache together with the first screen that actually needs submitter names. Reuse it wherever names are displayed later; keep lookup failure separate from authorization.

**Completion Criteria**

Availability submitters can be distinguished by name. Display-name lookup failures do not prevent Scheduling operations.


#### Submitted Availability Viewing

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


### Task 18. Common Availability Viewing

**Status:** Implemented; real Telegram group verification pending.
**Original task(s):** 22

**Implementation**

- Use the Application's existing intersection calculation functionality.
- Explicitly request a minimum duration of 30 minutes.
- Display common availability at or after the current time. Include only actual submissions, not all group members; no all-member submission requirement.
- Display each range's start, end, and duration.
- Display ranges in the distinct time zones of the submitters.
- Include local dates when dates differ across time zones.
- Display the number of submissions included in the intersection.
- Distinguish between no submissions and no qualifying common availability.
- Support result pagination.
- Prepare the integration point for Session confirmation.

- Keep displayed common ranges and submission count coherent with the Application response. If time zones come from a separate Session read, do not claim the reads are atomic; refresh or handle mismatches. Add confirmation entry only when confirmation is implemented.

The Application returns distinct submission time zones with the common ranges
and submission count from the same Session read.

**Completion Criteria**

Users can accurately view common availability calculated from actual persisted submissions.


### Task 19. Session Confirmation

**Status:** Implemented; real Telegram group verification pending.
**Original task(s):** 23 (plus relevant portions of 06)

**Implementation**

- Allow any current group member to select a confirmation range from common availability, even without their own submission.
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

- Use the existing restricted callback and input flow mechanisms. Validate the precise Session and selected UTC range against latest persisted state. Invalidate all affected editing flows after confirmation.

**Completion Criteria**

A valid common availability range can be confirmed and persisted in SQLite. The Confirmed Session cannot be modified, and a new Open Session can subsequently be created within the same group.


# Phase 5. Reliability and Deployment


### Task 20. Error Handling and Graceful Shutdown

**Status:** Implemented; real Telegram group verification pending.
**Original task(s):** 27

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

- This task is a consolidation and verification pass, not the first implementation of runtime safety. Each previous task must already handle errors, callback acknowledgement, appropriate retry and shutdown integration at its own boundary.

Authorization and startup lookups retry transient transport and server errors
within bounded deadlines. Display-name lookup makes one short attempt and uses
its fallback on failure. Message delivery retries explicit rate limits only;
an uncertain delivery does not cause the Scheduling operation or message send
to be repeated.

**Completion Criteria**

The Bot handles transient API failures and graceful shutdown. Possible Update loss or re-execution following abnormal termination does not violate Scheduling invariants or database consistency.


### Task 21. End-to-End Integration and Deployment Readiness

**Status:** Pending.  
**Original task(s):** 28

**Verification**

- Bot addition and initial setup.
- English and Korean language support.
- Group notification settings.
- Session creation, listing, title modification, and deletion.
- Availability submission, editing, withdrawal, and viewing.
- Preservation of existing non-slot-aligned TimeRanges.
- Partial-slot selection and removal, past-only editing state, and cancellation after an unsubmitted time zone change.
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


### Phase 1. Completed Foundations

- [x] Task 01. Review and Complete Scheduling Functionality
- [x] Task 02. Time Zone Search
- [x] Task 03. Local Date and Time Slot Generation
- [x] Task 04. Availability Editing Model
- [x] Task 05. User Input State Management


### Phase 2. Persistent Identity and Running Bot

- [x] Task 06. Chat Identity and Settings Persistence
- [ ] Task 07. Bot Runtime, Ordered Update Reception and Group Execution
- [x] Task 08. User Identity and Access Authorization
- [x] Task 09. Group Readiness, Membership Changes, Bot Lifecycle and Recovery


### Phase 3. First Usable Screens and Session Management

- [x] Task 10. Main Menu, Public Callbacks, Session Listing and Details
- [x] Task 11. Group Language and Notification Settings
- [x] Task 12. Session Creation
- [x] Task 13. Session Title Modification
- [x] Task 14. Session Deletion


### Phase 4. Availability and Confirmation

- [x] Task 15. Availability Withdrawal
- [x] Task 16. Availability Submission and Editing
- [x] Task 17. Submitted Availability Viewing and Display Name Resolution
- [x] Task 18. Common Availability Viewing
- [x] Task 19. Session Confirmation


### Phase 5. Reliability and Deployment

- [x] Task 20. Error Handling and Graceful Shutdown
- [ ] Task 21. End-to-End Integration and Deployment Readiness


## 6. Original Task Coverage

| Original Task | Revised Task |
|---|---|
| 01. Review and Complete Scheduling Functionality | 01 |
| 02. Time Zone Search | 02 |
| 03. Local Date and Time Slot Generation | 03 |
| 04. Availability Editing Model | 04 |
| 05. User Input State Management | 05 |
| 06. Callback Identification and Validation | 10 (public), 11 (restricted settings if needed), 12 (restricted input), and subsequent feature tasks |
| 07. Chat Identity and Settings Persistence | 06 |
| 08. Group-Based Request Execution Management | 07 |
| 09. Bot Runtime and Update Reception | 07 |
| 10. User Identity and Access Authorization | 08 |
| 11. User Display Name Resolution | 17 |
| 12. Group Language Settings | 11 |
| 13. Group Notification Settings | 11 |
| 14. Main Menu and Basic Navigation | 10 |
| 15. Session Listing and Details | 10 |
| 16. Session Creation | 12 |
| 17. Session Title Modification | 13 |
| 18. Session Deletion | 14 |
| 19. Availability Withdrawal | 15 |
| 20. Availability Submission and Editing | 16 |
| 21. Submitted Availability Viewing | 17 |
| 22. Common Availability Viewing | 18 |
| 23. Session Confirmation | 19 |
| 24. Chat Member Arrival and Departure Handling | 09 |
| 25. Startup and Administrator Privilege Recovery | 09 |
| 26. Bot Status Changes and Group Migration | 09 |
| 27. Error Handling and Graceful Shutdown | 20 |
| 28. End-to-End Integration and Deployment Readiness | 21 |


The callback requirements from original Task 06 are deliberately distributed across real public and restricted button implementations; all other original tasks are retained individually or grouped with their direct integration dependencies.
