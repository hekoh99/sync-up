package telegram

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"strings"
	"sync"
	"time"
)

const inputStateTimeout = 30 * time.Minute

var (
	ErrInputAlreadyActive = errors.New("an input flow is already active")
	ErrInputNotFound      = errors.New("input flow is missing or expired")
	ErrInputExpired       = errors.New("input flow has expired")
	ErrInputOutdated      = errors.New("input flow is outdated")
	ErrInputReplyMismatch = errors.New("reply does not match the active prompt")
	ErrInvalidInputState  = errors.New("invalid input state")
)

// InputKey identifies one user's input in a group.
type InputKey struct {
	GroupID string
	UserID  string
}

// InputFlowData marks typed, in-memory data owned by an input flow.
// Concrete flow data types can be added as their input flows are implemented.
type InputFlowData interface {
	inputFlowData()
}

// InputState describes one temporary input flow. Flow data is accessible only
// through the manager's synchronized UpdateData operation.
type InputState struct {
	FlowID          string
	Operation       string
	Step            string
	SessionID       string
	PromptMessageID int64
	LastActivity    time.Time
	data            InputFlowData
}

type inputReplacement struct {
	FlowID          string
	PromptMessageID int64
	Operation       string
	SessionID       string
	orphaned        bool
	expires         time.Time
}

// InputStateManager stores temporary input independently for each group and user.
// A new manager starts empty; no state is persisted across restarts.
type InputStateManager struct {
	mutex        sync.Mutex
	states       map[InputKey]InputState
	replacements map[InputKey]inputReplacement
	now          func() time.Time
}

func NewInputStateManager() *InputStateManager {
	return &InputStateManager{
		states:       make(map[InputKey]InputState),
		replacements: make(map[InputKey]inputReplacement),
		now:          time.Now,
	}
}

// Start creates a flow only when none is active. ErrInputAlreadyActive lets
// the UI ask before replacing an existing flow.
func (manager *InputStateManager) Start(key InputKey, state InputState) (InputState, error) {
	if !validInput(key, state) {
		return InputState{}, ErrInvalidInputState
	}

	manager.mutex.Lock()
	defer manager.mutex.Unlock()

	now := manager.now()
	if _, exists := manager.active(key, now); exists {
		return InputState{}, ErrInputAlreadyActive
	}

	if replacement, exists := manager.replacements[key]; exists && replacement.orphaned {
		if now.Before(replacement.expires) {
			return InputState{}, ErrInputAlreadyActive
		}

		delete(manager.replacements, key)
	}

	return manager.newState(key, state, now)
}

// Replace discards the specified active flow after the caller has obtained
// confirmation. An outdated confirmation cannot replace a newer flow.
func (manager *InputStateManager) Replace(key InputKey, flowID string, state InputState) (InputState, error) {
	if !validInput(key, state) {
		return InputState{}, ErrInvalidInputState
	}

	manager.mutex.Lock()
	defer manager.mutex.Unlock()

	now := manager.now()
	current, exists := manager.active(key, now)
	if !exists {
		return InputState{}, ErrInputNotFound
	}
	if current.FlowID != flowID {
		return InputState{}, ErrInputOutdated
	}

	return manager.newState(key, state, now)
}

// Get returns a metadata snapshot without extending the inactivity timeout.
func (manager *InputStateManager) Get(key InputKey) (InputState, error) {
	manager.mutex.Lock()
	defer manager.mutex.Unlock()

	state, exists := manager.active(key, manager.now())
	if !exists {
		return InputState{}, ErrInputNotFound
	}

	return inputStateSnapshot(state), nil
}

// GetForReply accepts only a reply to the current prompt and counts it as
// activity. A failed or unrelated reply does not extend the timeout.
func (manager *InputStateManager) GetForReply(key InputKey, replyToMessageID int64) (InputState, error) {
	manager.mutex.Lock()
	defer manager.mutex.Unlock()

	now := manager.now()
	previous, exists := manager.states[key]
	if exists && expiredInputState(previous, now) &&
		previous.PromptMessageID == replyToMessageID && replyToMessageID != 0 {
		delete(manager.states, key)
		delete(manager.replacements, key)
		return InputState{}, ErrInputExpired
	}

	state, exists := manager.active(key, now)
	if !exists {
		return InputState{}, ErrInputNotFound
	}
	if replyToMessageID == 0 || state.PromptMessageID != replyToMessageID {
		return InputState{}, ErrInputReplyMismatch
	}

	state.LastActivity = now
	manager.states[key] = state

	return inputStateSnapshot(state), nil
}

// Update replaces an active flow's mutable fields and records activity. The
// operation and target Session remain fixed. FlowID and LastActivity are
// assigned by the manager, not by the caller.
func (manager *InputStateManager) Update(key InputKey, flowID string, state InputState) (InputState, error) {
	if !validInput(key, state) {
		return InputState{}, ErrInvalidInputState
	}

	manager.mutex.Lock()
	defer manager.mutex.Unlock()

	now := manager.now()
	current, exists := manager.active(key, now)
	if !exists {
		return InputState{}, ErrInputNotFound
	}
	if current.FlowID != flowID {
		return InputState{}, ErrInputOutdated
	}
	if current.Operation != state.Operation || current.SessionID != state.SessionID {
		return InputState{}, ErrInputOutdated
	}

	if current.Step != state.Step || current.PromptMessageID != state.PromptMessageID {
		delete(manager.replacements, key)
	}

	state.FlowID = current.FlowID
	state.LastActivity = now
	state.data = current.data
	manager.states[key] = state

	return inputStateSnapshot(state), nil
}

// UpdateData accesses or replaces typed flow data while the manager is locked.
// The callback must not retain the data, call the manager, or perform external
// operations. It must handle errors before mutating data; changes to referenced
// mutable data cannot be rolled back if the callback returns an error. A
// successful change dismisses any pending replacement of the active flow.
func (manager *InputStateManager) UpdateData(
	key InputKey,
	flowID string,
	change func(InputFlowData) (InputFlowData, error),
) error {
	if change == nil {
		return ErrInvalidInputState
	}

	manager.mutex.Lock()
	defer manager.mutex.Unlock()

	now := manager.now()
	state, exists := manager.active(key, now)
	if !exists {
		return ErrInputNotFound
	}
	if state.FlowID != flowID {
		return ErrInputOutdated
	}

	data, err := change(state.data)
	if err != nil {
		return err
	}

	state.data = data
	state.LastActivity = now
	manager.states[key] = state
	delete(manager.replacements, key)
	return nil
}

// ReadData provides a synchronized snapshot without extending inactivity.
// The callback must not retain mutable flow data or perform external work.
func (manager *InputStateManager) ReadData(
	key InputKey,
	flowID string,
	read func(InputFlowData) error,
) error {
	if read == nil {
		return ErrInvalidInputState
	}

	manager.mutex.Lock()
	defer manager.mutex.Unlock()

	state, exists := manager.active(key, manager.now())
	if !exists {
		return ErrInputNotFound
	}
	if state.FlowID != flowID {
		return ErrInputOutdated
	}

	return read(state.data)
}

// Remove completes or cancels a specific flow without affecting a replacement.
func (manager *InputStateManager) Remove(key InputKey, flowID string) error {
	manager.mutex.Lock()
	defer manager.mutex.Unlock()

	state, exists := manager.active(key, manager.now())
	if !exists {
		return ErrInputNotFound
	}
	if state.FlowID != flowID {
		return ErrInputOutdated
	}

	delete(manager.states, key)
	delete(manager.replacements, key)
	return nil
}

// MatchesReply performs a read-only check before authorization or API calls.
func (manager *InputStateManager) MatchesReply(key InputKey, messageID int64) bool {
	manager.mutex.Lock()
	defer manager.mutex.Unlock()

	state, exists := manager.states[key]
	return exists && messageID != 0 && state.PromptMessageID == messageID
}

// RecordActivity refreshes an active flow only when its identity matches.
func (manager *InputStateManager) RecordActivity(key InputKey, flowID string) error {
	manager.mutex.Lock()
	defer manager.mutex.Unlock()

	now := manager.now()
	state, exists := manager.active(key, now)
	if !exists || state.FlowID != flowID {
		return ErrInputOutdated
	}

	state.LastActivity = now
	manager.states[key] = state

	return nil
}

func (manager *InputStateManager) SetReplacement(key InputKey, replacement inputReplacement) error {
	if replacement.FlowID == "" || replacement.PromptMessageID <= 0 ||
		strings.TrimSpace(replacement.Operation) == "" {
		return ErrInvalidInputState
	}

	manager.mutex.Lock()
	defer manager.mutex.Unlock()

	now := manager.now()
	state, exists := manager.active(key, now)
	if !exists || state.FlowID != replacement.FlowID {
		return ErrInputOutdated
	}
	if _, exists := manager.replacements[key]; exists {
		return ErrInputAlreadyActive
	}

	state.LastActivity = now
	manager.states[key] = state
	manager.replacements[key] = replacement
	return nil
}

func (manager *InputStateManager) HasReplacement(key InputKey, flowID string) bool {
	manager.mutex.Lock()
	defer manager.mutex.Unlock()

	now := manager.now()
	manager.active(key, now)
	replacement, exists := manager.replacements[key]
	if exists && replacement.orphaned && !now.Before(replacement.expires) {
		delete(manager.replacements, key)
		return false
	}

	return exists && replacement.FlowID == flowID
}

func (manager *InputStateManager) GetReplacement(
	key InputKey,
	flowID string,
	promptID int64,
) (inputReplacement, error) {
	manager.mutex.Lock()
	defer manager.mutex.Unlock()

	_, replacement, err := manager.validReplacement(key, flowID, promptID, manager.now())
	return replacement, err
}

// GetReplacementForAction records activity only for the current confirmation screen.
func (manager *InputStateManager) GetReplacementForAction(
	key InputKey,
	flowID string,
	promptID int64,
) (inputReplacement, error) {
	manager.mutex.Lock()
	defer manager.mutex.Unlock()

	now := manager.now()
	state, replacement, err := manager.validReplacement(key, flowID, promptID, now)
	if err != nil {
		return inputReplacement{}, ErrInputOutdated
	}

	if replacement.orphaned {
		replacement.expires = now.Add(inputStateTimeout)
		manager.replacements[key] = replacement
	} else {
		state.LastActivity = now
		manager.states[key] = state
	}

	return replacement, nil
}

func (manager *InputStateManager) CancelReplacement(key InputKey, flowID string, promptID int64) error {
	manager.mutex.Lock()
	defer manager.mutex.Unlock()

	now := manager.now()
	state, replacement, err := manager.validReplacement(key, flowID, promptID, now)
	if err != nil {
		return ErrInputOutdated
	}

	if !replacement.orphaned {
		state.LastActivity = now
		manager.states[key] = state
	}

	delete(manager.replacements, key)
	return nil
}

func (manager *InputStateManager) ConfirmReplacement(
	key InputKey,
	flowID string,
	promptID int64,
	newState InputState,
) (InputState, error) {
	manager.mutex.Lock()
	defer manager.mutex.Unlock()

	now := manager.now()
	_, replacement, err := manager.validReplacement(key, flowID, promptID, now)
	if err != nil || replacement.Operation != newState.Operation ||
		replacement.SessionID != newState.SessionID || !validInput(key, newState) {
		return InputState{}, ErrInputOutdated
	}

	return manager.newState(key, newState, now)
}

// validReplacement must be called with the manager mutex held.
func (manager *InputStateManager) validReplacement(
	key InputKey,
	flowID string,
	promptID int64,
	now time.Time,
) (InputState, inputReplacement, error) {
	state, exists := manager.active(key, now)
	replacement, pending := manager.replacements[key]
	if !pending || replacement.FlowID != flowID || replacement.PromptMessageID != promptID {
		return InputState{}, inputReplacement{}, ErrInputOutdated
	}

	if replacement.orphaned {
		if exists || !now.Before(replacement.expires) {
			delete(manager.replacements, key)
			return InputState{}, inputReplacement{}, ErrInputOutdated
		}

		return InputState{}, replacement, nil
	}

	if !exists || state.FlowID != flowID {
		return InputState{}, inputReplacement{}, ErrInputOutdated
	}

	return state, replacement, nil
}

// CancelOrphanedReplacement discards a pending flow whose original input was invalidated.
func (manager *InputStateManager) CancelOrphanedReplacement(key InputKey) bool {
	manager.mutex.Lock()
	defer manager.mutex.Unlock()

	replacement, exists := manager.replacements[key]
	if !exists || !replacement.orphaned {
		return false
	}

	delete(manager.replacements, key)
	return manager.now().Before(replacement.expires)
}

// InvalidateSession removes all input targeting one Session in a group.
func (manager *InputStateManager) InvalidateSession(groupID, sessionID string) int {
	if strings.TrimSpace(groupID) == "" || strings.TrimSpace(sessionID) == "" {
		return 0
	}

	manager.mutex.Lock()
	defer manager.mutex.Unlock()

	removed := 0
	for key, state := range manager.states {
		if key.GroupID == groupID && state.SessionID == sessionID {
			delete(manager.states, key)
			delete(manager.replacements, key)
			removed++
		} else if key.GroupID == groupID && manager.replacements[key].SessionID == sessionID {
			delete(manager.replacements, key)
		}
	}

	for key, replacement := range manager.replacements {
		if key.GroupID == groupID && replacement.SessionID == sessionID {
			delete(manager.replacements, key)
		}
	}

	return removed
}

// InvalidateSessionOperations removes the specified operations targeting a
// Session while retaining other inputs and pending replacements.
func (manager *InputStateManager) InvalidateSessionOperations(groupID, sessionID string, operations ...string) {
	if strings.TrimSpace(groupID) == "" || strings.TrimSpace(sessionID) == "" {
		return
	}

	invalidOperations := make(map[string]bool, len(operations))
	for _, operation := range operations {
		invalidOperations[operation] = true
	}

	manager.mutex.Lock()
	defer manager.mutex.Unlock()

	for key, state := range manager.states {
		if key.GroupID != groupID || state.SessionID != sessionID || !invalidOperations[state.Operation] {
			continue
		}

		delete(manager.states, key)
		replacement, pending := manager.replacements[key]
		if pending && (replacement.SessionID != sessionID || !invalidOperations[replacement.Operation]) {
			replacement.orphaned = true
			replacement.expires = state.LastActivity.Add(inputStateTimeout)
			manager.replacements[key] = replacement
		} else {
			delete(manager.replacements, key)
		}
	}

	for key, replacement := range manager.replacements {
		if key.GroupID == groupID && replacement.SessionID == sessionID && invalidOperations[replacement.Operation] {
			delete(manager.replacements, key)
		}
	}
}

// ClearUser removes the departing user's temporary input in one group.
func (manager *InputStateManager) ClearUser(key InputKey) {
	manager.mutex.Lock()
	defer manager.mutex.Unlock()

	delete(manager.states, key)
	delete(manager.replacements, key)
}

// ClearGroup removes temporary input when the bot leaves a group.
func (manager *InputStateManager) ClearGroup(groupID string) int {
	manager.mutex.Lock()
	defer manager.mutex.Unlock()

	removed := 0
	for key := range manager.states {
		if key.GroupID == groupID {
			delete(manager.states, key)
			delete(manager.replacements, key)
			removed++
		}
	}

	for key := range manager.replacements {
		if key.GroupID == groupID {
			delete(manager.replacements, key)
		}
	}

	return removed
}

// PruneExpired removes inactive flows. Runtime code may call it periodically.
func (manager *InputStateManager) PruneExpired() int {
	manager.mutex.Lock()
	defer manager.mutex.Unlock()

	now := manager.now()
	removed := 0
	for key, state := range manager.states {
		if expiredInputState(state, now) {
			delete(manager.states, key)
			delete(manager.replacements, key)
			removed++
		}
	}

	for key, replacement := range manager.replacements {
		if replacement.orphaned && !now.Before(replacement.expires) {
			delete(manager.replacements, key)
			removed++
		}
	}

	return removed
}

// active must be called with the manager mutex held.
func (manager *InputStateManager) active(key InputKey, now time.Time) (InputState, bool) {
	state, exists := manager.states[key]
	if exists && expiredInputState(state, now) {
		delete(manager.states, key)
		delete(manager.replacements, key)
		return InputState{}, false
	}

	return state, exists
}

func (manager *InputStateManager) newState(key InputKey, state InputState, now time.Time) (InputState, error) {
	var identifier [16]byte
	if _, err := rand.Read(identifier[:]); err != nil {
		return InputState{}, err
	}

	state.FlowID = hex.EncodeToString(identifier[:])
	state.LastActivity = now
	state.data = nil
	manager.states[key] = state
	delete(manager.replacements, key)

	return inputStateSnapshot(state), nil
}

func validInput(key InputKey, state InputState) bool {
	return strings.TrimSpace(key.GroupID) != "" && strings.TrimSpace(key.UserID) != "" &&
		strings.TrimSpace(state.Operation) != ""
}

func expiredInputState(state InputState, now time.Time) bool {
	return !now.Before(state.LastActivity.Add(inputStateTimeout))
}

func inputStateSnapshot(state InputState) InputState {
	state.data = nil
	return state
}
