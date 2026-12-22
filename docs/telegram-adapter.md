# SyncUp — Telegram Adapter Specification

## 1. Purpose and Scope

The Telegram Adapter provides access to SyncUp's scheduling functionality through Telegram group chats.

The adapter is responsible for translating Telegram interactions into Scheduling Application use cases and presenting their results through Telegram-compatible user interfaces.

The existing Scheduling Domain, Application, and Repository remain responsible for business rules, scheduling operations, and data consistency.

The initial implementation prioritizes:

- Simple and intuitive group-based scheduling.
- Independent availability editing for individual users.
- Correct time zone and daylight saving time handling.
- Safe concurrent request processing.
- Reliable group membership management within Telegram's technical limitations.
- Minimal infrastructure and operational complexity.
- Separation of platform-specific concerns from scheduling business logic.

## 2. Architecture and Responsibilities

### 2.1. Scheduling Domain and Application

The existing Scheduling Domain and Application remain independent of Telegram.

They are responsible for:

- Session lifecycle and business rules.
- Availability submission and withdrawal.
- Common availability calculation.
- Confirmation and deletion.
- Validation of scheduling operations.
- Enforcement of scheduling invariants.

The adapter must use existing Application use cases rather than directly manipulating domain objects or scheduling persistence.

### 2.2. Telegram Adapter

The Telegram Adapter is responsible for:

- Telegram command, message, and callback handling.
- User and group identification.
- Group membership verification.
- User interface rendering and navigation.
- Temporary conversation state.
- Time zone search and selection.
- Local date and time presentation.
- Time slot generation.
- Localization.
- Notification policies.
- Telegram-specific error handling.
- Group membership event handling.

### 2.3. Update Dispatcher

The Update Dispatcher is responsible for:

- Receiving and routing Telegram Updates.
- Preserving processing order within each group.
- Allowing concurrent processing across independent groups.
- Preventing duplicate queued, running, and recently completed Updates within a bounded in-memory deduplication scope.
- Managing processing queues and concurrency limits.

### 2.4. Persistence

The existing Scheduling Repository remains responsible for scheduling data consistency and atomicity.

Telegram-specific persistent settings are managed separately from Scheduling persistence, even when they share the same SQLite database.

## 3. Telegram Platform Support

### 3.1. Supported Chat Types

The initial implementation supports:

- Telegram Groups.
- Telegram Supergroups.

Telegram Channels are not supported.

Private chats may provide instructions on how to use SyncUp but do not provide scheduling functionality.

Forum Topics are not treated as separate scheduling groups. All topics within the same Supergroup share the same Sessions and group settings.

### 3.2. Administrator Permissions

The Bot must have administrator permissions in the group.

Administrator permissions are required to support reliable individual membership verification and membership change event handling.

If administrator permissions have not been granted, scheduling functionality is unavailable and the Bot instructs the group to grant the required permissions.

If administrator permissions are revoked:

- Scheduling functionality is temporarily suspended for the affected group.
- Existing Sessions and group settings are preserved.
- Normal operation resumes after administrator permissions are restored and existing Open Session submissions are reconciled against current group membership.

### 3.3. Privacy Mode

Telegram Privacy Mode remains enabled.

Because administrator Bots may receive ordinary group messages, the adapter must ignore messages unrelated to SyncUp interactions.

Ordinary conversation must not trigger scheduling operations.

## 4. User Interface Principles

All scheduling interactions take place within the group chat.

The interface distinguishes between shared screens and user-specific input screens.

### 4.1. Shared Screens

Shared screens are accessible to current group members and include:

- Main menu.
- Session list.
- Session details.
- Submitted availability.
- Common availability.

Any authorized group member may interact with shared navigation controls.

Shared screens display the latest available scheduling data.

### 4.2. User-Specific Input Screens

User-specific input screens are used for:

- Session title input.
- Time zone selection.
- Availability submission and editing.
- Confirmation time selection.
- Final operation confirmation.

These screens remain visible within the group chat but may only be operated by the user who initiated the interaction.

Other users must not be able to modify the associated input state.

User-specific screens are not private messages and must not be presented as such.

### 4.3. Navigation

Inline Keyboards are the primary navigation mechanism.

Existing messages should be edited when practical rather than generating a new message for every navigation action.

Starting a user-specific input flow creates an independent input screen without taking ownership of the shared screen.

Child screens provide appropriate back or main menu navigation.

The Bot does not automatically pin the main menu.

## 5. Entry Points and Commands

### 5.1. Supported Commands

| Command | Purpose |
|---|---|
| `/start` | Introduce SyncUp and display the main menu |
| `/menu` | Display the current main menu |
| `/cancel` | Cancel the user's active input flow |
| `/resume` | Resume the user's availability editing or confirmation flow |
| `/back` | Return to the availability editing summary or confirmation range list |
| `/language` | Configure the group's language |
| `/notifications` | Configure the group's notification policy |

When the Bot is added to a group, it provides a welcome message and the appropriate setup or main menu instructions.
If the Bot has administrator access, show the main menu after group recovery completes.
Otherwise, explain how a group administrator can grant access and offer Telegram's
administrator setup link when the Bot's username is available. The link asks the
user to choose a group; it does not grant access without confirmation.
The setup link requests Manage Chat and preselects Ban Users (`restrict_members`).

### 5.2. Main Menu Without an Open Session

When no Open Session exists, the main menu provides:

- Create Session.
- View Sessions.

### 5.3. Main Menu With an Open Session

When an Open Session exists, the main menu displays its title and availability submission count.

Available actions include:

- Submit or Edit Availability.
- View Current Session.
- View Sessions.

The menu is generated from the current scheduling state rather than a previously cached Session status.

## 6. Session Management

### 6.1. Session Creation

Session creation requires only a title.

The title is collected through a user-specific text input flow using a reply to the Bot's prompt.

The creator is not required to select a time zone or submit availability during creation.

The existing Application enforces the restriction of at most one Open Session per group.

After successful creation, the Bot displays the new Session's details.

### 6.2. Session Title

- A title must not be empty.
- For Telegram creation and renaming, trim surrounding whitespace and limit the resulting title to 50 Unicode code points. This is an adapter policy; existing longer titles remain readable and the Domain limit is unchanged.
- Duplicate titles are allowed.
- Sessions are identified internally by Session ID rather than title.
- Only Open Sessions may be renamed.

### 6.3. Session List

The Session list includes all existing Sessions belonging to the group.

The Open Session, if present, is displayed first.

Confirmed Sessions follow the Application's ordering: ongoing, upcoming, then past, including its ordering and tie-breaking rules within each category.

Past Confirmed Sessions remain accessible.

Deleted Sessions are not displayed.

The list displays three Sessions per page and provides previous and next page navigation.

### 6.4. Open Session Details

The Open Session details screen displays:

- Session title.
- Session status.
- Number of availability submissions.

Available actions include:

- Submit or Edit Availability.
- View Submitted Availability.
- View Common Availability.
- Rename Session.
- Delete Session.
- Return to the previous screen.

### 6.5. Confirmed Session Details

The Confirmed Session details screen displays:

- Session title.
- Session status.
- Confirmed time range.
- Confirmed time in the submitted time zones.
- Existing availability submissions.

Confirmed Sessions cannot be modified.

Deletion remains available according to the existing business policy.

## 7. Time Zone Selection

### 7.1. Selection Policy

Users select a time zone when preparing their first availability submission for a Session.

A time zone is associated with an individual availability submission, not a global user profile.

When editing an existing submission, its current time zone is used by default.

Users may change their time zone during editing.

Changing the time zone changes the presentation of previously selected UTC instants but does not shift those instants.

Withdrawing an availability submission removes its associated time zone.

Time zone recommendations based on previous Sessions are deferred.

### 7.2. City Search

The adapter supports searching for time zones using:

- English city names.
- Available Korean city names.
- IANA Time Zone IDs.

Search results are presented through Inline Keyboards.
The input prompt uses familiar city names as examples; IANA IDs remain accepted.

Cities with identical or similar names should include country or regional information to distinguish them.

The selected value must resolve to a valid IANA Time Zone ID.

### 7.3. City Data Source

GeoNames `cities15000` is the initial city data source.

The required fields are extracted from the GeoNames dataset and made available locally to the adapter.

Relevant information includes:

- City name.
- Available alternate names.
- Country or regional information.
- IANA Time Zone ID.

City search is implemented using the Go standard library.

The adapter does not depend on external city search APIs at runtime.

GeoNames licensing and attribution requirements must be respected.

### 7.4. Search Localization and Ordering

For English-language groups:

- English city names are used for presentation.
- Results are ordered alphabetically.

For Korean-language groups:

- Korean city names are preferred when available.
- Korean names are ordered according to Korean alphabetical order.
- English names are used as a fallback when Korean names are unavailable.

The initial implementation does not attempt to manually translate or obtain Korean names for every city.

### 7.5. Shared Time Presentation

Shared scheduling screens display relevant time ranges in all distinct time zones associated with existing submissions.

Duplicate time zones are displayed only once.

Local dates must be included when time ranges fall on different dates across time zones.

The adapter does not infer or require time zones from users who have not submitted availability.

## 8. Availability Input and Editing

### 8.1. Input Method

Availability is entered through an Inline Keyboard-based calendar and time slot selection interface.

The user selects a date and then selects or deselects individual time slots for that date.
Show input command guidance before the calendar, with the month and localized
weekday labels directly above the date buttons.

Display dates as `YYYY.MM.DD` and separate time range boundaries with `~`.
Time slots use `HH:mm ~ HH:mm`; show UTC offsets when needed to distinguish
repeated local times during an offset transition. Date input accepts
`YYYY.MM.DD` as well as `YYYY-MM-DD`.

The initial implementation uses individual slot selection rather than start-and-end range selection.

The design should allow a future range selection interface without requiring changes to the underlying availability model.

### 8.2. Time Slot Granularity

The default time slot duration is 30 minutes.

At least one valid slot must be selected before an availability submission can be completed.

There is no additional user-configurable minimum availability duration.

Consecutive selected slots are merged into continuous time ranges.

### 8.3. Date and Time Selection

- New selections must begin in the future or at the current time.
- No predefined scheduling date range is imposed.
- No arbitrary upper date limit is imposed.
- Users may select slots across multiple dates.
- Continuous availability may extend across midnight.
- Time selection and presentation use the user's selected time zone.
- Scheduling time ranges are represented and submitted as UTC instants.

Past availability already stored in Scheduling remains subject to the existing Application policies.
SQLite accepts persisted UTC years 0000 through 9999; inputs outside this storage range require an appropriate error even though the adapter imposes no arbitrary scheduling window.

### 8.4. Daylight Saving Time

Time slots must be generated from the actual UTC interval corresponding to the selected local date.

The adapter must not assume that every local date contains exactly 24 hours or 48 half-hour slots.

For daylight saving time transitions:

- Nonexistent local times are not presented.
- Repeated local times are presented as distinct selectable slots.
- Repeated local times include their UTC offsets to distinguish them.
- Slot identity and time calculations are based on UTC instants.

The slot generation logic must account for changes other than standard one-hour DST transitions.

Only valid selectable time intervals are presented.

Anchor consecutive 30-minute UTC slots to the beginning of the selected local date's actual UTC interval. A nonexistent local date is unavailable; omit any remainder that cannot form a complete slot within that date.

### 8.5. Availability Editing

The editing screen presents the user's current selection as a list of time ranges.

Supported actions include:

- Add time slots.
- Modify existing time ranges.
- Remove time ranges.
- Change the selected time zone.
- Submit the complete availability.
- Withdraw an existing submission.
- Cancel editing.

Existing submissions are loaded into the editing state when the user begins an editing flow.

Preserve exact stored UTC ranges, including past and non-slot-aligned boundaries. Show slots as unselected, partially selected, or fully selected. Selecting a partial slot adds the entire slot; selecting a full slot removes that slot's interval. Allow exact removal of an existing range. New selections cannot start in the past. Time zone changes remain in the editor until final submission and preserve existing UTC instants.

Hide past availability in editing and submission-result views. For a range
that is still ongoing, display only its current and future portion. Its stored
boundaries remain unchanged unless the user explicitly removes that range.

### 8.6. Editing State

All intermediate editing changes are stored exclusively in the adapter's in-memory Conversation State.

No intermediate availability changes are written to Scheduling persistence.

The complete availability replaces the existing submission only when the user explicitly submits it successfully.

Cancellation, expiration, or Bot restart discards the editing state without modifying the previously persisted submission.

Persistence and recovery of editing state are outside the initial implementation scope.

### 8.7. Withdrawal

An empty availability submission is not allowed.

Removing every selected slot from an existing submission does not automatically withdraw it.

The user is directed to the explicit withdrawal operation.

Withdrawal requires confirmation and removes the entire existing submission, including its associated time zone.

The user remains eligible to submit availability again while the Session is Open.

## 9. Common Availability

### 9.1. Calculation

Common availability is calculated by the existing Scheduling Application.

The adapter must not independently reimplement the intersection algorithm.

Only existing availability submissions contribute to the intersection.

Users who have not submitted availability do not prevent common availability calculation or Session confirmation.

### 9.2. Minimum Duration

The Telegram interface does not provide a configurable minimum-duration selector.

Common availability is requested and presented according to the 30-minute slot selection policy.

Where the Application supports a minimum-duration query parameter, the adapter explicitly requests 30 minutes rather than relying on the existing default.

Only valid intervals that support the applicable time selection policy are offered for confirmation.

The 30-minute restriction is an adapter input and presentation policy, not an additional Scheduling Domain invariant.

Confirmation requires a duration of at least 30 minutes. The user may select the entire common range without rounding. For a partial selection, boundaries are spaced 30 minutes apart from the exact start of the common range, with its exact end also available; the selected range must still satisfy the minimum duration.

### 9.3. Result Presentation

The common availability screen displays:

- Number of existing submissions.
- Common availability ranges.
- Duration of each range.
- Corresponding local times in all distinct submitted time zones.

The adapter does not display a complete list of users who have not submitted availability because SyncUp does not maintain a full group membership roster.

### 9.4. Empty Results

Appropriate messages are displayed when:

- No availability has been submitted.
- No common availability exists.
- No selectable current or future common availability remains.

The adapter distinguishes these conditions only when sufficient information is available from the Application.

### 9.5. Navigation

Common availability results support pagination when necessary.

Eligible ranges provide an entry point to the confirmation flow.

## 10. Confirmation and Deletion

### 10.1. Confirmation Eligibility

Any current group member may confirm an Open Session according to the existing business policy.

The confirming user is not required to have submitted availability.

Submission or approval from every group member is not required.

### 10.2. Confirmation Flow

1. Display the current common availability.
2. Allow the user to select a common availability range.
3. Allow selection of the entire range or a valid subrange.
4. Apply the 30-minute time selection policy.
5. Display a final confirmation screen.
6. Execute the confirmation operation after explicit user approval.
7. Display the operation result and apply the group's notification policy.

When notifications are Off, update the requesting user's confirmation screen
with the result without sending an automatic group announcement. Cancelling
the confirmation process discards its input; it does not reverse a confirmed
Session.

The confirmation screen includes:

- Session title.
- Selected time range.
- Selected duration.
- Local times in the relevant submitted time zones.
- Number of submissions on which the selection is based.
- A warning that confirmation is irreversible.

### 10.3. Final Validation

The selected time range must be validated against the latest persisted scheduling state when confirmation is executed.

A previously displayed common availability result is not sufficient authorization to confirm a time range.

If availability or Session status has changed, the Application's validation result determines whether confirmation can proceed.

Invalid or outdated selections require the user to review the current common availability.

### 10.4. Deletion

Any current group member may delete an Open or Confirmed Session according to the existing business policy.

Deletion requires a user-specific confirmation screen displaying the target Session and a warning that deletion is irreversible.

Only the user who initiated the deletion flow may execute its final confirmation.

After successful deletion, the Bot displays the operation result and applies the group's notification policy.

## 11. Conversation State

### 11.1. State Ownership

Conversation State is maintained exclusively within the Telegram Adapter.

It is separate from persistent Scheduling state.

A conversation is identified by the combination of Telegram Chat ID and User ID.

Different users in the same group may maintain independent input flows.

The same user may maintain independent input flows in different groups.

### 11.2. State Contents

Conversation State may include:

- Input flow type.
- Current input step.
- Target Session ID.
- Input owner.
- Selected time zone.
- Selected local date.
- Temporary availability selection.
- Pending confirmation details.
- Related Telegram Message IDs.
- Callback identifiers.
- Last interaction time.

The exact internal representation is an implementation detail.

### 11.3. Expiration

Conversation State expires after 30 minutes of inactivity.

Expired states are removed from memory.

Interactions with expired input screens produce an appropriate expiration message and allow the user to start a new flow.

### 11.4. Interruption and Resumption

Calling `/menu` does not cancel an active input flow.

A user may resume an existing flow through its valid input screen.
For availability editing, `/resume` restores the current screen and `/back`
returns to the selection summary.
For confirmation, `/resume` restores the current screen and `/back` returns to
the common-range selection screen.

Calling `/cancel` discards the user's active input state.

If a user starts another input flow while one is already active, the Bot asks whether the existing flow should be discarded.

### 11.5. Invalidation

An input flow becomes invalid when:

- It is completed.
- It is explicitly cancelled.
- It expires.
- Its target Session is deleted.
- Its target Session enters a state that no longer permits the operation.
- Its owner leaves the group.
- The Bot restarts.

An input flow targeting a previous Session must never be applied to a newly created Open Session.

## 12. Identity and Group Membership

### 12.1. Identity Mapping

Telegram User IDs and Chat IDs are used to identify users and groups.

Platform-specific prefixes prevent identifier collisions with future adapters.

Examples:

- UserID: `telegram:123456789`
- GroupID: `telegram:-1001234567890`

Usernames and display names are not used as unique identifiers.

The GroupID is derived from the initially observed Chat ID and remains immutable. The current Telegram Chat ID is stored separately and used for API requests. Both basic Groups and Supergroups use this model.

The actual user interacting with a Callback is identified through the CallbackQuery sender information.

### 12.2. Membership Verification

All Session-related operations require current group membership.

The adapter verifies the identity and membership of the requesting user.

User-specific input operations additionally require ownership of the corresponding Conversation State.

Authorization must be enforced during operation handling, not merely through UI visibility.

Requests from anonymous administrators whose actual user identity cannot be established are not supported.

Other Bot accounts are excluded from scheduling interactions.

### 12.3. User Display Names

The adapter associates Scheduling User IDs with Telegram display information.

Telegram Updates provide user information when users interact with the Bot.

For known User IDs, the adapter may use `getChatMember` to retrieve individual user information and membership status.

The inability to retrieve a complete group membership roster does not prevent individual user lookup.

Display names are managed separately from Scheduling Domain data.

The adapter uses:

- First name and last name as the default display name.
- Username when appropriate.
- A fallback label containing the user identifier when display information is unavailable.

### 12.4. User Information Cache

User information is cached in memory.

The default cache lifetime is 10 minutes.

Information received through Telegram Updates may populate or refresh the cache.

Missing or expired information may be retrieved using `getChatMember`.

Display-name lookup failures must not prevent otherwise valid scheduling operations.

Cached display information must not be treated as sufficient proof of current membership for authorization.

No permanent user profile table or complete membership roster is maintained.

Historical Confirmed Sessions may contain submissions from former group members whose display names are no longer retrievable. Fallback labels are acceptable in such cases.

## 13. Membership Events

### 13.1. Event Sources

The adapter uses:

- `chat_member` Updates for group membership changes.
- `my_chat_member` Updates for changes to the Bot's own membership or administrator status.

Required Update types are explicitly included in `allowed_updates`.

### 13.2. User Arrival

When a user joins a group:

- No Participant record is created.
- No availability submission is created.
- The user becomes eligible to use existing group scheduling functionality.

### 13.3. User Departure

When a user leaves or is removed from a group:

- Remove the user's availability submission from the group's Open Session, if applicable.
- Discard the user's active Conversation State for that group.
- Preserve all Confirmed Sessions and their historical submissions.

Departure processing is a no-op when no applicable Open Session or submission exists.

### 13.4. User Rejoining

A returning user is treated as a current group member.

Previously removed availability is not automatically restored.

The user may submit new availability to an Open Session.

### 13.5. Event Ordering and Duplication

Membership events and scheduling interactions must be processed in a consistent order within the same group.

Duplicate Updates are identified using Telegram Update IDs.

Operations should be idempotent where practical.

Normally received events are processed sequentially with group interactions. When freshness or ordering is uncertain following a failure, check current membership before applying a departure: preserve the submission if the user is currently a member, and do not infer departure from a failed lookup. This protects post-rejoin submissions but can preserve an older submission when historical events cannot be reconstructed.

### 13.6. Reconciliation and Recovery

Membership reconciliation is performed:

- When the Bot starts.
- When administrator permissions are restored.
- When the Bot is re-added to a group.

Reconciliation checks the current membership status of users with submissions in applicable Open Sessions.

Submissions belonging to users who are confirmed to have left the group are removed.

A temporary membership lookup failure is not treated as evidence of departure.

Reconciliation must not modify Confirmed Sessions.

Recovery is serialized through the same group execution path as requests and targets the specific inspected Session ID. Scheduling access remains gated per group until recovery and required Bot permissions are verified, including after startup, re-addition, and administrator privilege restoration. Retry transient failures without blocking the group executor while waiting. A missing mapping or an unverified permission does not establish readiness.

When Telegram confirms that the Bot has been kicked from the group, or a
membership result confirms that it lacks administrator access, mark the group
Blocked and stop automatic retries until a re-addition, privilege restoration,
or an authorized request triggers recovery. Recognize only known Bot-removal
responses from a lookup of the Bot itself. Other Forbidden responses remain
unverified and are retried; they do not establish that anyone has departed.
Preserve Sessions and group settings while recovery is blocked. If Telegram
changes its removal response, treat the unrecognized response as unverified.

### 13.7. Recovery Limitations

The initial implementation maintains consistency using observable Telegram events and current membership information.

It does not attempt to reconstruct historical events that are no longer observable.

For example, if a user leaves and rejoins while the Bot is offline and the corresponding events are unavailable, current membership information alone cannot establish that the departure occurred.

Such unrecoverable historical gaps are accepted limitations of the initial implementation.

A durable event store or complete event replay system is not introduced.

### 13.8. Bot Removal and Rejoining

When the Bot is removed from a group:

- Associated temporary input states are discarded.
- Existing Sessions are preserved.
- Language and notification settings are preserved.

When the Bot is re-added, administrator permissions and relevant membership states are verified before normal operation resumes.

## 14. Message and Callback Management

### 14.1. Shared Query Callbacks

Shared query Callbacks are primarily stateless.

They contain sufficient information to identify the requested operation and its target.

They retrieve current Scheduling data rather than relying on a previously rendered screen.

Shared query buttons should remain usable after a Bot restart whenever practical.

If the target no longer exists, the Bot provides an appropriate message.

### 14.2. User-Specific Callbacks

User-specific input and execution Callbacks are stateful.

They use compact identifiers to reference in-memory Conversation State.

The adapter validates:

- Input owner.
- Group identity.
- Target Session.
- Current input step.
- State validity.
- Relevant authorization.

Callbacks from previous input steps must not incorrectly modify the current input state.

User-specific Callbacks become invalid when their associated state is completed, cancelled, expired, or lost during restart.

### 14.3. Callback Data Constraints

Telegram Callback Data must remain within the supported 1–64 byte limit.

Large input payloads, temporary availability selections, and complete conversation details are not embedded in Callback Data.

Compact operation identifiers and temporary state references are used where appropriate.

The exact Callback encoding format is determined during implementation.

### 14.4. Callback Responses

Callback requests receive an appropriate acknowledgement.

`answerCallbackQuery` may be used for short user-specific messages, including:

- Unauthorized interaction.
- Expired input.
- Invalid selection.
- Other brief interaction feedback.

These responses do not replace full input screens or persistent group messages.

## 15. Notifications

### 15.1. Default Notification Policy

| Operation | Default behavior |
|---|---|
| Session creation | Normal group notification |
| Session title change | Silent group notification |
| Initial availability submission | Silent group notification |
| Availability modification | Update the user-specific input screen |
| Availability withdrawal | Silent group notification |
| Availability removal following departure | Silent group notification |
| Session confirmation | Normal group notification |
| Session deletion | Normal group notification |
| General queries | Update the existing screen |
| Unauthorized interaction | User-specific callback response |
| Expired interaction | User-specific callback response |
| Invalid input | Input screen feedback or callback response |
| Internal error | Concise error message |

Silent messages use Telegram's `disable_notification` option.

### 15.2. Group Notification Modes

Each group supports three notification modes.

**Default**

Apply the operation-specific default notification policy.

**Silent**

Send all Bot-generated group messages silently.

Messages remain visible in the group chat but are sent without an audible notification.

**Off**

Suppress automatic group notification messages.

Explicitly requested screens, input prompts, operation results, and necessary error messages remain available.

Disabling automatic notifications must not prevent users from completing scheduling operations or determining their results.

### 15.3. Notification Settings

The default notification mode is Default.

Notification settings:

- Apply to the entire group.
- Are configurable through `/notifications`.
- May only be changed by group administrators.
- Are persisted across Bot restarts.
- Do not affect Scheduling business rules.

Individual user notification preferences are not managed by SyncUp.

## 16. Internationalization

### 16.1. Supported Languages

The initial implementation supports:

- English.
- Korean.

English is the default language.

Language settings apply to the entire group rather than individual users.

Shared screens, user-specific input screens, notifications, and error messages use the group's configured language.

### 16.2. Language Configuration

The `/language` command provides English and Korean selection options.

Only group administrators may change the group's language.

Language settings are persisted across Bot restarts.

Existing messages are not retroactively translated or updated in bulk.

Subsequent interactions with existing valid buttons render screens using the current group language.

### 16.3. Message Resources

Localized strings are separated from business logic and UI interaction logic.

The initial implementation does not require an external translation framework.

Dates, times, labels, and city search presentation should follow the applicable language conventions.

## 17. Adapter Persistence

### 17.1. Persistent Data

The Telegram Adapter maintains persistent data for:

- Group language settings.
- Group notification settings.
- Telegram Chat ID to internal GroupID mappings.

These settings are stored in separate tables within the existing SQLite database.

### 17.2. Separation from Scheduling

Telegram-specific settings are not Scheduling Domain properties.

The existing Scheduling Repository interface must not be extended with Telegram-specific configuration operations.

Adapter persistence follows the existing database connection, migration, and transaction management strategy where applicable.

### 17.3. Temporary Data

The following data is not persisted:

- Conversation State.
- Temporary availability selection.
- User display-name cache.
- Temporary Callback state.
- In-memory processing queues.

Loss of this temporary data during restart is acceptable.

### 17.4. Group Migration

Telegram may assign a new Chat ID when a Group is migrated to a Supergroup.

The adapter maintains a persistent mapping between Telegram Chat IDs and the stable internal GroupID.

Existing Sessions and group settings must remain accessible following migration.

The migration must not create an unrelated scheduling group or invalidate the immutable GroupID of existing Sessions.

Process observed migration messages in reception order, update the mapping before admitting subsequent work, and route old queued and new work through the same GroupID. Store the initial and current Chat IDs in the group record, so either endpoint of the observed Group-to-Supergroup migration can be resolved and duplicate messages handled idempotently. Queued work uses the current Chat ID for API requests. Separate migration history and automatic recovery of missed migration events are out of scope.

An update for the new Supergroup can arrive before the migration message and create a duplicate mapping. Pause admission of new duplicate-group work and let already admitted work finish before checking whether it can be removed. The adapter may remove that duplicate only if it has default settings, no Sessions, and no queued or running work or active input state. Block new work and input for the duplicate during this check. Remove it and update the original mapping in one transaction, preserving the original GroupID and its data. Reject every other conflict without merging group data.

Telegram's [Bot API dialog IDs](https://core.telegram.org/api/bots/ids) are unique across peers, with distinct ranges for Basic Groups and Supergroups. A conflict that does not meet the empty-duplicate exception, or a storage failure, stops polling with a clear error before the failed Update is acknowledged. Investigate the failure before restarting; SyncUp does not maintain a separate identity quarantine.

## 18. Telegram Library and Update Reception

### 18.1. Library

The initial implementation uses:

`github.com/go-telegram/bot`

The library is used for Telegram Bot API communication and Update reception.

Scheduling Domain and Application packages remain independent of the Telegram library.

The library's Update processing configuration must support SyncUp's required ordering and concurrency policies.

### 18.2. Long Polling

Updates are received through Long Polling.

The initial deployment uses a single Bot process.

A public webhook endpoint is not required.

The Update reception mechanism must deliver Updates to the dispatcher in an order compatible with group-level sequential processing.

Advance the polling offset after successful queue admission without skipping earlier unadmitted Updates, and apply backpressure when the bounded queue is full. Verify that the selected library supports this behavior or adapt the reception mechanism. Queued and running Update IDs are retained in deduplication state; completed IDs have a bounded in-memory retention. Abnormal termination can lose admitted work or cause re-execution, and deduplication does not survive restart. No durable update tracking or exactly-once processing is provided.

## 19. Update Processing and Concurrency

### 19.1. Concurrency Model

The initial implementation uses:

- Sequential Update processing within the same group.
- Concurrent Update processing across different groups.

The Update Dispatcher routes Updates according to their associated group.

The sequential processing unit is an individual Update, not an entire user conversation.

A user editing availability does not prevent other group members from independently editing their own availability.

### 19.2. Bounded Concurrency

Concurrent processing is bounded through a limited Worker Pool or an equivalent mechanism.

The dispatcher must preserve per-group ordering while allowing independent groups to progress concurrently.

Inactive group queues and associated resources are cleaned up when no longer needed.

Unbounded goroutine creation is avoided.

### 19.3. Scheduling Data Consistency

The existing Scheduling Repository remains responsible for:

- Atomic scheduling operations.
- Concurrent Session modification safety.
- Consistent aggregate persistence.
- Enforcement of persistence-level invariants.

The adapter must not replace these guarantees with its own scheduling locks or duplicate business validation.

### 19.4. Adapter State Consistency

The adapter is responsible for safe concurrent access to:

- Conversation State.
- User information caches.
- Temporary Callback state.
- Group processing resources.
- Other shared adapter state.

Background cleanup and reconciliation operations must also respect applicable synchronization and ordering requirements.

### 19.5. Event Consistency

The Update Dispatcher manages processing order and duplicate detection.

Particular attention is given to ordering relationships between:

- Availability submission.
- Availability withdrawal.
- Session confirmation.
- Session deletion.
- User departure.
- User rejoining.
- Bot administrator status changes.

Group migration events must also be coordinated with the group's stable identity and processing order.

Additional concurrency within a single group is deferred until a demonstrated need exists.

## 20. Error Handling

### 20.1. Application Errors

Scheduling Application errors are translated into appropriate localized user-facing messages.

| Error Kind | User-facing behavior |
|---|---|
| InvalidInput | Explain the invalid input |
| NotFound | Indicate that the target no longer exists |
| Forbidden | Explain the authorization failure |
| InvalidState | Explain that the operation is unavailable in the current state |
| Conflict | Request a refresh or review of the current state |
| Internal | Provide a concise internal error message |

Internal implementation details and sensitive error information are not exposed to users.

Inaccessible and nonexistent Session targets receive the same user-facing response. Other authorization failures may be distinguished where appropriate.

### 20.2. Telegram API Errors

Telegram API errors are handled separately from Scheduling Application errors.

The adapter:

- Applies appropriate API request timeouts.
- Respects Telegram's `retry_after` value for rate limiting.
- Uses limited retries for transient failures.
- Avoids unnecessary retries for permanent failures.
- Accounts for possible duplicate messages when the result of a previous send request is uncertain.

Authorization and startup lookups use bounded retries for transient transport
and server failures. Display-name lookup makes one short attempt and falls back
on failure. Message delivery retries explicit rate-limit rejections only; other
delivery failures may have an uncertain outcome and are not retried.

### 20.3. Business Operations and Message Delivery

Scheduling operation success and Telegram message delivery success are separate outcomes.

A successful Scheduling operation must not be executed again solely because its result message could not be delivered.

Users must be able to retrieve the latest persisted scheduling state through subsequent queries.

The initial implementation does not introduce a durable notification delivery or transactional outbox system.

## 21. Runtime and Operations

### 21.1. Configuration

The Bot Token is supplied through an environment variable.

Runtime configuration includes the applicable adapter settings, timeouts, and concurrency limits.

Sensitive credentials must not be embedded in source code or exposed through logs.

### 21.2. Time Zone Data

The implementation uses Go's standard `time` package and embedded `time/tzdata`.

This reduces dependency on the availability of system-installed time zone data in the deployment environment.

City search data and time zone conversion data are treated as separate concerns.

### 21.3. Logging

Structured logging is implemented using Go's standard `log/slog` package.

Logs should provide sufficient information to diagnose:

- Update processing failures.
- Scheduling operation failures.
- Telegram API failures.
- Membership reconciliation failures.
- Runtime and shutdown issues.

Bot Tokens and unnecessary personal information must not be logged.

The Telegram Adapter may log code-defined Scheduling error operations and
messages. It does not log raw causes or Telegram API error text.

### 21.4. Graceful Shutdown

The shutdown process follows this general sequence:

1. Stop receiving new Updates.
2. Allow queued and in-progress operations to finish within a bounded shutdown period.
3. Release adapter processing resources.
4. Discard temporary Conversation State.
5. Close database connections.

Allow up to 30 seconds for draining, then cancel remaining work and discard queued requests. Previously acknowledged work discarded at timeout may be lost. Cancellation does not establish whether an in-flight commit succeeded; wait for workers to stop before closing their database connections.

### 21.5. Initial Deployment

The initial deployment uses a single Bot process and the existing SQLite database.

A separate HTTP health check server is not required.

Operational complexity should remain proportional to the actual workload.

## 22. Deferred Features

The following features are outside the initial implementation scope:

- Private-chat-based scheduling.
- User-specific message visibility mechanisms, subject to Telegram platform support.
- Time zone recommendations based on previous Sessions.
- Start-and-end range selection for bulk availability input.
- Persistent availability editing state and recovery.
- Additional languages beyond English and Korean.
- Individual notification preferences.
- Permanent user profile storage.
- Complete group membership roster management.
- Complete historical membership event reconstruction.
- Durable Update storage and event replay.
- Durable notification delivery and transactional outbox.
- External message queues.
- Distributed locks.
- Multi-instance Bot deployment.
- Additional concurrency within a single group.

These features may be reconsidered based on actual usage and operational requirements.

## 23. Implementation Principles

The implementation should preserve the existing separation between Scheduling and platform-specific concerns.

The Telegram Adapter should remain replaceable without requiring changes to the fundamental scheduling model.

Implementation decisions should favor simplicity, readability, and clear responsibility boundaries.

Infrastructure and abstractions should be introduced in response to concrete requirements rather than speculative future needs.

The specification defines required behavior and architectural responsibilities. Exact package boundaries, internal data structures, Callback encoding, and synchronization mechanisms remain implementation decisions.
