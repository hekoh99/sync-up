package telegram

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/go-telegram/bot/models"
	"github.com/hekoh99/sync-up/internal/scheduling"
)

const confirmationScreen = "confirmation"

type confirmationFlow struct {
	revision   uint64
	view       string
	page       int
	title      string
	common     scheduling.CommonAvailabilityDTO
	rangeIndex int
	startIndex int64
	selected   scheduling.TimeRangeDTO
}

func (*confirmationFlow) inputFlowData() {}

type confirmationSnapshot struct {
	revision   uint64
	view       string
	page       int
	title      string
	common     scheduling.CommonAvailabilityDTO
	rangeIndex int
	startIndex int64
	selected   scheduling.TimeRangeDTO
}

func (runtime *Runtime) confirmationSnapshot(key InputKey, flowID string) (confirmationSnapshot, error) {
	var snapshot confirmationSnapshot
	err := runtime.inputs.ReadData(key, flowID, func(data InputFlowData) error {
		flow, ok := data.(*confirmationFlow)
		if !ok {
			return ErrInputOutdated
		}

		snapshot = confirmationSnapshot{
			revision:   flow.revision,
			view:       flow.view,
			page:       flow.page,
			title:      flow.title,
			common:     flow.common,
			rangeIndex: flow.rangeIndex,
			startIndex: flow.startIndex,
			selected:   flow.selected,
		}

		snapshot.common.Ranges = append([]scheduling.TimeRangeDTO(nil), flow.common.Ranges...)
		snapshot.common.TimeZones = append([]string(nil), flow.common.TimeZones...)

		return nil
	})

	return snapshot, err
}

func (runtime *Runtime) startConfirmation(ctx context.Context, group ChatGroup, key InputKey, state InputState) error {
	if err := runtime.validateInputFlow(ctx, group.GroupID, key.UserID, flowConfirm, state.SessionID); err != nil {
		return err
	}

	details, err := runtime.visibleSession(ctx, group, state.SessionID)
	if err != nil {
		return err
	}

	minimum := 30 * time.Minute
	common, err := runtime.scheduling.GetCommonAvailability(ctx, state.SessionID, group.GroupID, &minimum)
	if err != nil {
		return err
	}

	if len(common.Ranges) == 0 {
		return errConfirmationOutdated
	}

	flow := &confirmationFlow{
		revision: 1,
		view:     "ranges",
		title:    details.Title,
		common:   common,
	}

	err = runtime.inputs.UpdateData(key, state.FlowID, func(InputFlowData) (InputFlowData, error) {
		return flow, nil
	})
	if err != nil {
		return err
	}

	return runtime.sendConfirmationScreen(ctx, group, key, state)
}

func (runtime *Runtime) sendConfirmationScreen(ctx context.Context, group ChatGroup, key InputKey, state InputState) error {
	snapshot, err := runtime.confirmationSnapshot(key, state.FlowID)
	if err != nil {
		return err
	}

	view := renderConfirmation(group, state.FlowID, snapshot)
	if !validKeyboard(view.keyboard) {
		return ErrInvalidInputState
	}

	message, err := runtime.sendInputMessage(ctx, group, view.text, view.keyboard, nil)
	if err != nil {
		return err
	}

	state.Step = confirmationScreen
	state.PromptMessageID = int64(message.ID)
	_, err = runtime.inputs.Update(key, state.FlowID, state)

	return err
}

func (runtime *Runtime) resumeConfirmation(ctx context.Context, group ChatGroup, member authorizedMember, back bool) {
	key := InputKey{
		GroupID: member.GroupID,
		UserID:  member.UserID,
	}

	state, err := runtime.inputs.Get(key)
	if err != nil || state.Operation != flowConfirm {
		runtime.sendRequested(ctx, group, member.ChatID, message(group.Language, msgFlowUnavailable), nil)
		return
	}

	if err := runtime.validateInputFlow(ctx, group.GroupID, member.UserID, flowConfirm, state.SessionID); err != nil {
		runtime.invalidateFailedFlow(key, state, err)

		response := runtime.errorResponse(group, flowConfirm, operationError, err)
		runtime.sendRequested(ctx, group, member.ChatID, response, nil)
		return
	}

	err = runtime.inputs.UpdateData(key, state.FlowID, func(data InputFlowData) (InputFlowData, error) {
		flow, ok := data.(*confirmationFlow)
		if !ok {
			return data, ErrInputOutdated
		}

		if back {
			flow.view = "ranges"
			flow.page = 0
		}

		flow.revision++
		return flow, nil
	})
	if err != nil {
		response := runtime.errorResponse(group, flowConfirm, operationError, err)
		runtime.sendRequested(ctx, group, member.ChatID, response, nil)
		return
	}

	if err := runtime.sendConfirmationScreen(ctx, group, key, state); err != nil {
		text := runtime.errorResponse(group, "confirmation_screen", operationError, err) + " " +
			message(group.Language, msgConfirmResume)
		runtime.sendRequested(ctx, group, member.ChatID, text, nil)
	}
}

func confirmationCallback(flowID string, revision uint64, action, argument string) string {
	data := fmt.Sprintf("c:%s:%d:%s", flowID, revision, action)
	if argument != "" {
		data += ":" + argument
	}

	return data
}

func (runtime *Runtime) handleConfirmationCallback(
	ctx context.Context,
	group ChatGroup,
	member authorizedMember,
	callback *models.CallbackQuery,
	parts []string,
) string {
	if len(parts) < 4 || len(parts) > 5 || callback.Message.Message == nil {
		return message(group.Language, msgFlowUnavailable)
	}

	key := InputKey{
		GroupID: member.GroupID,
		UserID:  member.UserID,
	}

	state, err := runtime.inputs.Get(key)
	if err != nil || state.Operation != flowConfirm || state.Step != confirmationScreen ||
		state.FlowID != parts[1] || state.PromptMessageID != int64(callback.Message.Message.ID) {
		return message(group.Language, msgFlowUnavailable)
	}

	revision, err := strconv.ParseUint(parts[2], 10, 64)
	if err != nil {
		return message(group.Language, msgFlowUnavailable)
	}

	snapshot, err := runtime.confirmationSnapshot(key, state.FlowID)
	if err != nil || snapshot.revision != revision {
		return message(group.Language, msgFlowUnavailable)
	}

	if err := runtime.validateInputFlow(ctx, group.GroupID, member.UserID, flowConfirm, state.SessionID); err != nil {
		runtime.invalidateFailedFlow(key, state, err)

		return runtime.errorResponse(group, flowConfirm, operationError, err)
	}

	action := parts[3]
	argument := ""
	if len(parts) == 5 {
		argument = parts[4]
	}

	if action == "cancel" && argument == "" {
		_ = runtime.inputs.Remove(key, state.FlowID)

		return message(group.Language, msgConfirmCancelled)
	}

	if action == "approve" && argument == "" && snapshot.view == "review" {
		if err := runtime.inputs.RecordActivity(key, state.FlowID); err != nil {
			return message(group.Language, msgFlowUnavailable)
		}

		return runtime.approveConfirmation(ctx, group, key, state, snapshot, callback.Message.Message.ID)
	}

	var selected scheduling.TimeRangeDTO
	var refreshed scheduling.CommonAvailabilityDTO
	var refreshedTitle string
	if (action == "whole" && argument == "" && snapshot.view == "choice") ||
		(action == "end" && snapshot.view == "end") {
		selected, err = confirmationSelection(snapshot, action, argument)
		if err != nil {
			return message(group.Language, msgFlowUnavailable)
		}

		minimum := 30 * time.Minute
		refreshed, err = runtime.scheduling.GetCommonAvailability(ctx, state.SessionID, group.GroupID, &minimum)
		if err != nil {
			runtime.invalidateFailedFlow(key, state, err)

			return runtime.errorResponse(group, flowConfirm, operationError, err)
		}

		if !confirmationContained(refreshed, selected) {
			return runtime.rejectConfirmation(ctx, group, key, state, callback.Message.Message.ID)
		}

		details, detailError := runtime.visibleSession(ctx, group, state.SessionID)
		if detailError != nil {
			runtime.invalidateFailedFlow(key, state, detailError)

			return runtime.errorResponse(group, flowConfirm, operationError, detailError)
		}

		refreshedTitle = details.Title
	}

	err = runtime.inputs.UpdateData(key, state.FlowID, func(data InputFlowData) (InputFlowData, error) {
		flow, ok := data.(*confirmationFlow)
		if !ok || flow.revision != revision {
			return data, ErrInputOutdated
		}

		err := changeConfirmation(flow, action, argument, selected, refreshed)
		if err != nil {
			return data, err
		}

		if refreshedTitle != "" {
			flow.title = refreshedTitle
		}

		flow.revision++
		return flow, nil
	})
	if err != nil {
		return runtime.errorResponse(group, flowConfirm, operationError, err)
	}

	updated, err := runtime.confirmationSnapshot(key, state.FlowID)
	if err != nil {
		return message(group.Language, msgFlowUnavailable)
	}

	view := renderConfirmation(group, state.FlowID, updated)
	if err := runtime.editScreen(ctx, group, callback.Message.Message.ID, view); err != nil {
		return runtime.errorResponse(group, "confirmation_screen", operationError, err) + " " +
			message(group.Language, msgConfirmResume)
	}

	return ""
}

func confirmationContained(common scheduling.CommonAvailabilityDTO, selected scheduling.TimeRangeDTO) bool {
	if selected.End.Sub(selected.Start) < 30*time.Minute {
		return false
	}

	for _, available := range common.Ranges {
		if !selected.Start.Before(available.Start) && !selected.End.After(available.End) {
			return true
		}
	}

	return false
}

func (runtime *Runtime) rejectConfirmation(
	ctx context.Context,
	group ChatGroup,
	key InputKey,
	state InputState,
	messageID int,
) string {
	_ = runtime.inputs.Remove(key, state.FlowID)
	view := screen{
		text: message(group.Language, msgConfirmOutdated),
		keyboard: [][]models.InlineKeyboardButton{
			{
				button(message(group.Language, msgViewCommon), availabilityViewCallback("common", state.SessionID, -1, 0)),
			},
		},
	}

	if err := runtime.editScreen(ctx, group, messageID, view); err != nil {
		logFailure(runtime.logger, "telegram outdated confirmation screen failed", err, true, "group_id", group.GroupID)
	}

	return message(group.Language, msgConfirmOutdated)
}

func (runtime *Runtime) approveConfirmation(
	ctx context.Context,
	group ChatGroup,
	key InputKey,
	state InputState,
	snapshot confirmationSnapshot,
	messageID int,
) string {
	selected, err := scheduling.NewTimeRange(snapshot.selected.Start, snapshot.selected.End)
	if err != nil || snapshot.selected.End.Sub(snapshot.selected.Start) < 30*time.Minute {
		return runtime.rejectConfirmation(ctx, group, key, state, messageID)
	}

	err = runtime.scheduling.ConfirmSession(ctx, state.SessionID, group.GroupID, selected)
	if err != nil {
		var classified *scheduling.Error
		if errors.As(err, &classified) && classified.Kind == scheduling.InvalidInput {
			return runtime.rejectConfirmation(ctx, group, key, state, messageID)
		}

		runtime.invalidateFailedFlow(key, state, err)

		return runtime.errorResponse(group, flowConfirm, operationError, err)
	}

	runtime.inputs.InvalidateSessionOperations(
		group.GroupID,
		state.SessionID,
		flowAvailability,
		flowRename,
		flowWithdraw,
		flowConfirm,
	)
	runtime.showConfirmationResult(ctx, group, state.SessionID, messageID)

	return message(group.Language, msgConfirmCompletedShort)
}

func (runtime *Runtime) showConfirmationResult(ctx context.Context, group ChatGroup, sessionID string, messageID int) {
	view := screen{
		text: message(group.Language, msgConfirmCompletedShort),
		keyboard: [][]models.InlineKeyboardButton{
			{
				button(message(group.Language, msgCurrentSession), detailCallback(sessionID, -1, 0)),
			},
		},
	}

	details, err := runtime.scheduling.GetSession(ctx, sessionID, group.GroupID)
	if err != nil {
		logFailure(runtime.logger, "telegram confirmed session refresh failed", err, false, "group_id", group.GroupID)
	} else {
		view = renderSessionDetail(group, details, -1, 0)
		view.text = message(group.Language, msgConfirmCompleted, details.Title) + "\n\n" + view.text
	}

	if group.NotificationMode == NotificationOff {
		if err := runtime.editScreen(ctx, group, messageID, view); err != nil {
			logFailure(runtime.logger, "telegram confirmation result update failed", err, true, "group_id", group.GroupID)
		}
		return
	}

	runtime.sendMutationResponse(ctx, group, view.text, view.keyboard, false)
}
