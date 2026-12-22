package telegram

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/go-telegram/bot/models"
	"github.com/hekoh99/sync-up/internal/scheduling"
	"github.com/hekoh99/sync-up/internal/timezone"
)

const (
	availabilityScreen    = "availability"
	availabilityZoneInput = "availability_zone"
	availabilityDateInput = "availability_date"
	availabilityPageSize  = 6
)

type availabilityFlow struct {
	editor   *AvailabilityEditor
	revision uint64
	// Visibility stays fixed for one revision, so its buttons match the rendered page.
	observedAt time.Time
	view       string
	month      time.Time
	monthSet   bool
	date       LocalDate
	page       int
	results    []timezone.Result
	slots      []TimeSlot
}

func (*availabilityFlow) inputFlowData() {}

type availabilitySnapshot struct {
	revision      uint64
	view          string
	zone          string
	month         time.Time
	date          LocalDate
	page          int
	results       []timezone.Result
	slots         []TimeSlot
	visibleSlots  []int
	selections    []SlotSelection
	ranges        []scheduling.TimeRange
	visibleRanges []int
	observedAt    time.Time
	hadSubmission bool
}

func (runtime *Runtime) startAvailability(
	ctx context.Context,
	group ChatGroup,
	key InputKey,
	state InputState,
	user *models.User,
) error {
	if err := runtime.validateInputFlow(ctx, group.GroupID, key.UserID, flowAvailability, state.SessionID); err != nil {
		return err
	}

	submission, err := runtime.scheduling.GetMyAvailability(ctx, state.SessionID, group.GroupID, key.UserID)
	if err != nil {
		return err
	}

	editor, err := NewAvailabilityEditor(submission)
	if err != nil {
		return err
	}

	flow := &availabilityFlow{
		editor:     editor,
		revision:   1,
		observedAt: time.Now(),
		view:       "summary",
	}

	if submission == nil {
		flow.view = availabilityZoneInput
	}

	err = runtime.inputs.UpdateData(key, state.FlowID, func(data InputFlowData) (InputFlowData, error) {
		return flow, nil
	})

	if err != nil {
		return err
	}

	return runtime.sendAvailabilityScreen(ctx, group, key, state, user)
}

func (runtime *Runtime) availabilitySnapshot(key InputKey, flowID string) (availabilitySnapshot, error) {
	var snapshot availabilitySnapshot
	err := runtime.inputs.ReadData(key, flowID, func(data InputFlowData) error {
		flow, ok := data.(*availabilityFlow)
		if !ok || flow.editor == nil {
			return ErrInputOutdated
		}

		snapshot = availabilitySnapshot{
			revision:      flow.revision,
			view:          flow.view,
			zone:          flow.editor.TimeZone(),
			month:         flow.month,
			date:          flow.date,
			page:          flow.page,
			results:       append([]timezone.Result(nil), flow.results...),
			slots:         append([]TimeSlot(nil), flow.slots...),
			ranges:        flow.editor.Ranges(),
			observedAt:    flow.observedAt,
			hadSubmission: flow.editor.HadSubmission(),
		}

		for index, selected := range snapshot.ranges {
			if selected.End().After(snapshot.observedAt) {
				snapshot.visibleRanges = append(snapshot.visibleRanges, index)
			}
		}

		for index, slot := range flow.slots {
			if !slot.StartUTC.Before(snapshot.observedAt) {
				snapshot.visibleSlots = append(snapshot.visibleSlots, index)
			}

			selection, err := flow.editor.Selection(slot)
			if err != nil {
				return err
			}

			snapshot.selections = append(snapshot.selections, selection)
		}

		return nil
	})

	return snapshot, err
}

func availabilityCallback(flowID string, revision uint64, action, argument string) string {
	data := fmt.Sprintf("a:%s:%d:%s", flowID, revision, action)

	if argument != "" {
		data += ":" + argument
	}

	return data
}

func (runtime *Runtime) sendAvailabilityScreen(
	ctx context.Context,
	group ChatGroup,
	key InputKey,
	state InputState,
	user *models.User,
) error {
	snapshot, err := runtime.availabilitySnapshot(key, state.FlowID)
	if err != nil {
		return err
	}

	var sent *models.Message

	if snapshot.view == availabilityZoneInput || snapshot.view == availabilityDateInput {
		prompt := message(group.Language, msgAvailabilitySearch)

		if snapshot.view == availabilityDateInput {
			prompt = message(group.Language, msgAvailabilityDatePrompt)
		}

		prompt += "\n\n" + message(group.Language, msgAvailabilityResumeHint)
		sent, err = runtime.sendInputMessage(ctx, group, prompt, nil, user)
	} else {
		view := renderAvailability(group, state.FlowID, snapshot)

		if !validKeyboard(view.keyboard) {
			return ErrInvalidInputState
		}

		sent, err = runtime.sendInputMessage(ctx, group, view.text, view.keyboard, nil)
	}

	if err != nil {
		return err
	}

	state.Step = availabilityScreen

	if snapshot.view == availabilityZoneInput || snapshot.view == availabilityDateInput {
		state.Step = snapshot.view
	}

	state.PromptMessageID = int64(sent.ID)
	_, err = runtime.inputs.Update(key, state.FlowID, state)

	return err
}

func (runtime *Runtime) resumeAvailability(
	ctx context.Context,
	group ChatGroup,
	member authorizedMember,
	user *models.User,
	back bool,
) {
	key := InputKey{
		GroupID: member.GroupID,
		UserID:  member.UserID,
	}

	state, err := runtime.inputs.Get(key)
	if err != nil || state.Operation != flowAvailability {
		runtime.sendRequested(ctx, group, member.ChatID, message(group.Language, msgAvailabilityNoResume), nil)
		return
	}

	if err := runtime.validateInputFlow(ctx, group.GroupID, member.UserID, flowAvailability, state.SessionID); err != nil {
		runtime.invalidateFailedFlow(key, state, err)

		response := runtime.errorResponse(group, flowAvailability, operationError, err)
		runtime.sendRequested(ctx, group, member.ChatID, response, nil)
		return
	}

	err = runtime.inputs.UpdateData(key, state.FlowID, func(data InputFlowData) (InputFlowData, error) {
		flow, ok := data.(*availabilityFlow)
		if !ok {
			return data, ErrInputOutdated
		}

		if back {
			flow.view = "summary"
			flow.page = 0
		}

		flow.revision++
		flow.observedAt = time.Now()
		return flow, nil
	})

	if err != nil {
		response := runtime.errorResponse(group, flowAvailability, operationError, err)
		runtime.sendRequested(ctx, group, member.ChatID, response, nil)
		return
	}

	if err := runtime.sendAvailabilityScreen(ctx, group, key, state, user); err != nil {
		runtime.sendRequested(ctx, group, member.ChatID, runtime.availabilityDeliveryError(group, err), nil)
	}
}

func (runtime *Runtime) handleAvailabilityReply(
	ctx context.Context,
	group ChatGroup,
	member authorizedMember,
	state InputState,
	update *models.Update,
) {
	key := InputKey{
		GroupID: member.GroupID,
		UserID:  member.UserID,
	}

	if err := runtime.validateInputFlow(ctx, group.GroupID, member.UserID, flowAvailability, state.SessionID); err != nil {
		runtime.invalidateFailedFlow(key, state, err)

		response := runtime.errorResponse(group, flowAvailability, operationError, err)
		runtime.sendRequested(ctx, group, member.ChatID, response, nil)
		return
	}

	var results []timezone.Result
	var date LocalDate
	var slots []TimeSlot
	snapshot, err := runtime.availabilitySnapshot(key, state.FlowID)
	if err != nil || snapshot.view != state.Step {
		return
	}

	switch state.Step {
	case availabilityZoneInput:
		if runtime.timeZones == nil {
			response := runtime.errorResponse(group, flowAvailability, operationError, ErrInvalidInputState)
			runtime.sendRequested(ctx, group, member.ChatID, response, nil)
			return
		}

		language := group.Language

		if !language.IsSupported() {
			language = LanguageEnglish
		}

		results, err = runtime.timeZones.Search(update.Message.Text, string(language))
		if err != nil {
			response := runtime.errorResponse(group, flowAvailability, operationError, err)
			runtime.sendRequested(ctx, group, member.ChatID, response, nil)
			return
		}

		var cities []timezone.Result
		for _, result := range results {
			if result.CityID != "" {
				cities = append(cities, result)
			}
		}

		if len(cities) > 0 {
			results = cities
		}

		if len(results) == 0 {
			runtime.sendRequested(ctx, group, member.ChatID, message(group.Language, msgAvailabilityNoResults), nil)
			return
		}
	case availabilityDateInput:
		var parsed time.Time
		dateText := strings.TrimSpace(update.Message.Text)
		parsed, err = time.Parse("2006.01.02", dateText)
		if err != nil {
			parsed, err = time.Parse("2006-01-02", dateText)
		}

		if err != nil {
			runtime.sendRequested(ctx, group, member.ChatID, message(group.Language, msgAvailabilityDateInvalid), nil)
			return
		}

		date = LocalDate{
			Year:  parsed.Year(),
			Month: parsed.Month(),
			Day:   parsed.Day(),
		}

		slots, err = GenerateTimeSlots(date, snapshot.zone, time.Now())
	default:
		return
	}

	if err != nil {
		response := runtime.errorResponse(group, flowAvailability, operationError, err)
		runtime.sendRequested(ctx, group, member.ChatID, response, nil)
		return
	}

	err = runtime.inputs.UpdateData(key, state.FlowID, func(data InputFlowData) (InputFlowData, error) {
		flow, ok := data.(*availabilityFlow)
		if !ok || flow.view != state.Step || flow.revision != snapshot.revision {
			return data, ErrInputOutdated
		}

		flow.page = 0
		flow.revision++
		flow.observedAt = time.Now()
		if state.Step == availabilityZoneInput {
			flow.results = results
			flow.view = "zones"
		} else {
			flow.date = date
			flow.slots = slots
			flow.month = time.Date(date.Year, date.Month, 1, 0, 0, 0, 0, time.UTC)
			flow.monthSet = true
			flow.view = "slots"
		}

		return flow, nil
	})

	if err != nil {
		response := runtime.errorResponse(group, flowAvailability, operationError, err)
		runtime.sendRequested(ctx, group, member.ChatID, response, nil)
		return
	}

	if err := runtime.sendAvailabilityScreen(ctx, group, key, state, update.Message.From); err != nil {
		runtime.sendRequested(ctx, group, member.ChatID, runtime.availabilityDeliveryError(group, err), nil)
	}
}

func (runtime *Runtime) handleAvailabilityCallback(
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
	if err != nil || state.Operation != flowAvailability || state.FlowID != parts[1] ||
		state.Step != availabilityScreen || state.PromptMessageID != int64(callback.Message.Message.ID) {
		return message(group.Language, msgFlowUnavailable)
	}

	revision, err := strconv.ParseUint(parts[2], 10, 64)
	if err != nil {
		return message(group.Language, msgFlowUnavailable)
	}

	snapshot, err := runtime.availabilitySnapshot(key, state.FlowID)
	if err != nil || snapshot.revision != revision {
		return message(group.Language, msgFlowUnavailable)
	}

	if err := runtime.validateInputFlow(ctx, group.GroupID, member.UserID, flowAvailability, state.SessionID); err != nil {
		runtime.invalidateFailedFlow(key, state, err)

		return runtime.errorResponse(group, flowAvailability, operationError, err)
	}

	action := parts[3]
	argument := ""

	if len(parts) == 5 {
		argument = parts[4]
	}

	if !validAvailabilityAction(snapshot.view, action, argument) {
		return message(group.Language, msgFlowUnavailable)
	}

	if action == "noop" {
		return ""
	}

	if action == "save" {
		if err := runtime.inputs.RecordActivity(key, state.FlowID); err != nil {
			return message(group.Language, msgFlowUnavailable)
		}

		return runtime.submitAvailability(ctx, group, member, state, snapshot, callback)
	}

	if action == "withdraw" {
		return runtime.beginInputFlow(ctx, group, member, &callback.From, flowWithdraw, state.SessionID)
	}

	if action == "cancel" {
		if err := runtime.inputs.Remove(key, state.FlowID); err != nil {
			return message(group.Language, msgFlowUnavailable)
		}

		return message(group.Language, msgInputCancelled)
	}

	var newDate LocalDate
	var newSlots []TimeSlot
	var selectedSlot scheduling.TimeRange

	if action == "day" {
		parsed, err := time.Parse("20060102", argument)
		if err != nil {
			return message(group.Language, msgAvailabilityDateInvalid)
		}

		newDate = LocalDate{
			Year:  parsed.Year(),
			Month: parsed.Month(),
			Day:   parsed.Day(),
		}

		newSlots, err = GenerateTimeSlots(newDate, snapshot.zone, time.Now())
		if err != nil {
			return message(group.Language, msgAvailabilityUnavailableDate)
		}
	}

	if action == "slot" {
		index, err := strconv.Atoi(argument)
		if err != nil || index < 0 || index >= len(snapshot.slots) ||
			!availabilityIndexOnPage(index, snapshot.visibleSlots, snapshot.page) {
			return message(group.Language, msgFlowUnavailable)
		}

		selectedSlot, err = availabilitySlotRange(snapshot.slots[index])
		if err != nil {
			return message(group.Language, msgFlowUnavailable)
		}
	}

	var currentMonth time.Time

	if action == "calendar" && snapshot.zone != "" {
		location, err := time.LoadLocation(snapshot.zone)
		if err != nil {
			return runtime.errorResponse(group, flowAvailability, operationError, err)
		}

		now := time.Now()
		localNow := now.In(location)
		currentMonth = time.Date(localNow.Year(), localNow.Month(), 1, 0, 0, 0, 0, time.UTC)
	}

	var selectedZone string

	if action == "pick" {
		index, err := strconv.Atoi(argument)
		if err != nil || index < 0 || index >= len(snapshot.results) ||
			index/availabilityPageSize != snapshot.page {
			return message(group.Language, msgFlowUnavailable)
		}

		selectedZone = snapshot.results[index].TimeZone

		if selectedZone == "" || selectedZone == "Local" {
			return runtime.errorResponse(group, flowAvailability, operationError, ErrInvalidInputState)
		}

		if _, err := time.LoadLocation(selectedZone); err != nil {
			return runtime.errorResponse(group, flowAvailability, operationError, err)
		}
	}

	if action == "remove" {
		index, err := strconv.Atoi(argument)
		if err != nil {
			return message(group.Language, msgFlowUnavailable)
		}

		if !availabilityIndexOnPage(index, snapshot.visibleRanges, snapshot.page) {
			return message(group.Language, msgFlowUnavailable)
		}
	}

	err = runtime.inputs.UpdateData(key, state.FlowID, func(data InputFlowData) (InputFlowData, error) {
		flow, ok := data.(*availabilityFlow)
		if !ok || flow.revision != revision {
			return data, ErrInputOutdated
		}

		switch action {
		case "zone":
			flow.view = availabilityZoneInput
		case "dateinput":
			if flow.editor.TimeZone() == "" {
				return data, ErrInvalidTimeZone
			}

			flow.view = availabilityDateInput
		case "summary":
			flow.view = "summary"
			flow.page = 0
		case "calendar":
			if flow.editor.TimeZone() == "" {
				return data, ErrInvalidTimeZone
			}

			if !flow.monthSet {
				flow.month = currentMonth
				flow.monthSet = true
			}

			flow.view = "calendar"
		case "month":
			if flow.view != "calendar" || (argument != "-1" && argument != "1") {
				return data, ErrInputOutdated
			}

			shift, _ := strconv.Atoi(argument)
			month := flow.month.AddDate(0, shift, 0)

			if month.Year() < 0 || month.Year() > 9999 {
				return data, ErrDateOutOfRange
			}

			flow.month = month
		case "day":
			if flow.view != "calendar" || newDate.Year != flow.month.Year() || newDate.Month != flow.month.Month() {
				return data, ErrInputOutdated
			}

			flow.date = newDate
			flow.slots = newSlots
			flow.view = "slots"
			flow.page = 0
		case "page":
			page, err := strconv.Atoi(argument)
			if err != nil || page < 0 {
				return data, ErrInputOutdated
			}

			length := 0

			switch flow.view {
			case "slots":
				length = len(snapshot.visibleSlots)
			case "zones":
				length = len(flow.results)
			case "summary":
				length = len(snapshot.visibleRanges)
			default:
				return data, ErrInputOutdated
			}

			if page > 0 && page > (length-1)/availabilityPageSize {
				return data, ErrInputOutdated
			}

			flow.page = page
		case "pick":
			index, err := strconv.Atoi(argument)
			if err != nil || flow.view != "zones" || index < 0 || index >= len(flow.results) ||
				index/availabilityPageSize != flow.page {
				return data, ErrInputOutdated
			}

			flow.editor.setValidatedTimeZone(selectedZone)
			flow.monthSet = false
			flow.results = nil
			flow.slots = nil
			flow.view = "summary"
			flow.page = 0
		case "slot":
			index, err := strconv.Atoi(argument)
			if err != nil || flow.view != "slots" || index < 0 || index >= len(flow.slots) {
				return data, ErrInputOutdated
			}

			now := time.Now()
			if selectedSlot.Start().Before(now) {
				return data, ErrPastAvailabilitySlot
			}

			if err := flow.editor.toggleRange(selectedSlot, now); err != nil {
				return data, err
			}
		case "remove":
			index, err := strconv.Atoi(argument)
			ranges := flow.editor.Ranges()

			if err != nil || flow.view != "summary" || index < 0 || index >= len(ranges) {
				return data, ErrInputOutdated
			}

			if err := flow.editor.RemoveRange(ranges[index]); err != nil {
				return data, err
			}

			flow.page = 0
		default:
			return data, ErrInputOutdated
		}

		flow.revision++
		flow.observedAt = time.Now()
		return flow, nil
	})

	if err != nil {
		if errors.Is(err, ErrPastAvailabilitySlot) {
			err := runtime.refreshAvailabilityScreen(ctx, group, key, state, revision, callback.Message.Message.ID)
			if err != nil {
				return runtime.availabilityDeliveryError(group, err)
			}

			return message(group.Language, msgAvailabilityPast)
		}

		return runtime.errorResponse(group, flowAvailability, operationError, err)
	}

	updated, err := runtime.availabilitySnapshot(key, state.FlowID)
	if err != nil {
		return message(group.Language, msgFlowUnavailable)
	}

	if updated.view == availabilityZoneInput || updated.view == availabilityDateInput {
		if err := runtime.sendAvailabilityScreen(ctx, group, key, state, &callback.From); err != nil {
			return runtime.availabilityDeliveryError(group, err)
		}

		return ""
	}

	view := renderAvailability(group, state.FlowID, updated)
	err = runtime.editScreen(ctx, group, callback.Message.Message.ID, view)
	if err != nil {
		return runtime.availabilityDeliveryError(group, err)
	}

	return ""
}

func (runtime *Runtime) availabilityDeliveryError(group ChatGroup, err error) string {
	response := runtime.errorResponse(group, "availability_screen", operationError, err)
	return response + " " + message(group.Language, msgAvailabilityResumeHint)
}

func (runtime *Runtime) refreshAvailabilityScreen(
	ctx context.Context,
	group ChatGroup,
	key InputKey,
	state InputState,
	revision uint64,
	messageID int,
) error {
	err := runtime.inputs.UpdateData(key, state.FlowID, func(data InputFlowData) (InputFlowData, error) {
		flow, ok := data.(*availabilityFlow)
		if !ok || flow.revision != revision {
			return data, ErrInputOutdated
		}

		flow.revision++
		flow.observedAt = time.Now()
		return flow, nil
	})
	if err != nil {
		return err
	}

	snapshot, err := runtime.availabilitySnapshot(key, state.FlowID)
	if err != nil {
		return err
	}

	view := renderAvailability(group, state.FlowID, snapshot)
	return runtime.editScreen(ctx, group, messageID, view)
}

func availabilityIndexOnPage(index int, indexes []int, page int) bool {
	start, end, _ := availabilityPage(page, len(indexes))
	for _, visibleIndex := range indexes[start:end] {
		if index == visibleIndex {
			return true
		}
	}

	return false
}

func validAvailabilityAction(view, action, argument string) bool {
	if action == "cancel" && argument == "" {
		return true
	}

	switch view {
	case "summary":
		switch action {
		case "zone", "calendar", "dateinput", "save", "withdraw":
			return argument == ""
		case "page", "remove":
			return argument != ""
		}
	case "calendar":
		switch action {
		case "summary", "dateinput", "noop":
			return argument == ""
		case "month", "day":
			return argument != ""
		}
	case "slots":
		switch action {
		case "calendar", "summary":
			return argument == ""
		case "slot", "page":
			return argument != ""
		}
	case "zones":
		switch action {
		case "zone", "summary":
			return argument == ""
		case "pick", "page":
			return argument != ""
		}
	}

	return false
}

func (runtime *Runtime) submitAvailability(
	ctx context.Context,
	group ChatGroup,
	member authorizedMember,
	state InputState,
	snapshot availabilitySnapshot,
	callback *models.CallbackQuery,
) string {
	if snapshot.zone == "" {
		return message(group.Language, msgAvailabilityZoneRequired)
	}

	if len(snapshot.ranges) == 0 {
		return message(group.Language, msgAvailabilityEmptySubmit)
	}

	availability, err := scheduling.NewAvailability(snapshot.ranges)
	if err != nil {
		return runtime.errorResponse(group, flowAvailability, operationError, err)
	}

	replaced, err := runtime.scheduling.SubmitAvailability(
		ctx,
		state.SessionID,
		group.GroupID,
		member.UserID,
		snapshot.zone,
		availability,
	)

	if err != nil {
		key := InputKey{
			GroupID: member.GroupID,
			UserID:  member.UserID,
		}

		runtime.invalidateFailedFlow(key, state, err)

		return runtime.errorResponse(group, flowAvailability, operationError, err)
	}

	key := InputKey{
		GroupID: member.GroupID,
		UserID:  member.UserID,
	}

	_ = runtime.inputs.Remove(key, state.FlowID)
	keyboard := [][]models.InlineKeyboardButton{
		{
			button(message(group.Language, msgEditAvailability), "availability:"+state.SessionID),
			button(message(group.Language, msgWithdrawAvailability), "withdraw:"+state.SessionID),
		},
		{
			button(message(group.Language, msgMainMenu), "menu"),
		},
	}

	details, err := runtime.scheduling.GetSession(ctx, state.SessionID, group.GroupID)
	if err != nil {
		logFailure(runtime.logger, "telegram availability refresh failed", err, false, "group_id", group.GroupID)
		text := textAvailabilityAcknowledgement(group.Language, replaced)

		runtime.showAvailabilityResult(ctx, group, callback.Message.Message.ID, text, keyboard, replaced)
		return text
	}

	text := message(group.Language, msgAvailabilitySaved, details.Title)

	if replaced {
		text = message(group.Language, msgAvailabilityUpdated, details.Title)
	}

	current, err := runtime.scheduling.GetMyAvailability(ctx, state.SessionID, group.GroupID, member.UserID)
	if err == nil && current != nil {
		text += formatAvailabilityRanges(current.TimeZone, current.Ranges)
	} else if err != nil {
		logFailure(runtime.logger, "telegram availability result lookup failed", err, false, "group_id", group.GroupID)
	} else {
		runtime.logger.Warn("telegram availability result missing", "group_id", group.GroupID)
	}

	runtime.showAvailabilityResult(ctx, group, callback.Message.Message.ID, text, keyboard, replaced)

	return textAvailabilityAcknowledgement(group.Language, replaced)
}

func (runtime *Runtime) showAvailabilityResult(
	ctx context.Context,
	group ChatGroup,
	messageID int,
	text string,
	keyboard [][]models.InlineKeyboardButton,
	replaced bool,
) {
	view := screen{
		text:     text,
		keyboard: keyboard,
	}

	if err := runtime.editScreen(ctx, group, messageID, view); err != nil {
		logFailure(runtime.logger, "telegram availability result update failed", err, true, "group_id", group.GroupID)
	}

	if !replaced && group.NotificationMode != NotificationOff {
		runtime.sendMutationResponse(ctx, group, text, keyboard, true)
	}
}

func textAvailabilityAcknowledgement(language Language, replaced bool) string {
	if replaced {
		return message(language, msgAvailabilityUpdatedShort)
	}

	return message(language, msgAvailabilitySavedShort)
}

func formatAvailabilityRanges(zone string, ranges []scheduling.TimeRangeDTO) string {
	location, zone := displayLocation(zone)

	text := "\n" + zone
	now := time.Now()

	for _, selected := range ranges {
		if !selected.End.After(now) {
			continue
		}

		start := selected.Start
		if start.Before(now) {
			start = now
		}

		text += "\n" + formatLocalRange(start, selected.End, location)
	}

	return text
}
