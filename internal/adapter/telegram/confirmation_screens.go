package telegram

import (
	"fmt"
	"strconv"
	"time"

	"github.com/go-telegram/bot/models"
)

func renderConfirmation(group ChatGroup, flowID string, snapshot confirmationSnapshot) screen {
	callback := func(action, argument string) string {
		return confirmationCallback(flowID, snapshot.revision, action, argument)
	}

	view := screen{}
	title := limitDisplayText(snapshot.title, 200)
	total := confirmationPages(snapshot.view, snapshot.common, snapshot.rangeIndex, snapshot.startIndex)
	page := int64(snapshot.page)
	if page >= total {
		page = total - 1
	}

	switch snapshot.view {
	case "ranges":
		selected := snapshot.common.Ranges[page]
		view.text = message(group.Language, msgConfirmRanges, title)
		view.text += "\n" + message(group.Language, msgCommonCount, snapshot.common.SubmissionCount)
		view.text += fmt.Sprintf("\n\n%d. %s", page+1,
			message(group.Language, msgCommonDuration, formatRangeDuration(selected.Start, selected.End)))
		view.text += "\nUTC: " + formatLocalRange(selected.Start, selected.End, time.UTC)
		view.keyboard = append(view.keyboard, []models.InlineKeyboardButton{
			button(message(group.Language, msgConfirmChooseRange), callback("range", "")),
		})
	case "choice":
		selected := snapshot.common.Ranges[snapshot.rangeIndex]
		view.text = message(group.Language, msgConfirmRanges, title)
		view.text += "\nUTC: " + formatLocalRange(selected.Start, selected.End, time.UTC)
		view.keyboard = append(view.keyboard, []models.InlineKeyboardButton{
			button(message(group.Language, msgConfirmChooseWhole), callback("whole", "")),
		})
		view.keyboard = append(view.keyboard, []models.InlineKeyboardButton{
			button(message(group.Language, msgConfirmChoosePart), callback("part", "")),
		})
	case "start", "end":
		selected := snapshot.common.Ranges[snapshot.rangeIndex]
		view.text = message(group.Language, msgConfirmChooseStart) + " (UTC)"
		first := page * confirmationPageSize
		last := lastConfirmationStart(selected)
		if snapshot.view == "end" {
			view.text = message(group.Language, msgConfirmChooseEnd) + " (UTC)"
			view.text += "\n" + formatLocalInstant(boundaryAt(selected, snapshot.startIndex), time.UTC)
			first += snapshot.startIndex + 1
			last = boundaryLast(selected)
		}

		for index := first; index <= last && index < first+confirmationPageSize; index++ {
			label := formatLocalInstant(boundaryAt(selected, index), time.UTC)
			view.keyboard = append(view.keyboard, []models.InlineKeyboardButton{
				button(label, callback(snapshot.view, strconv.FormatInt(index, 10))),
			})
		}
	case "review":
		view.text = message(group.Language, msgConfirmReview, title)
		view.text += "\n" + message(group.Language, msgCommonCount, snapshot.common.SubmissionCount)
		view.text += "\n" + message(group.Language, msgCommonDuration,
			formatRangeDuration(snapshot.selected.Start, snapshot.selected.End))
		view.text += "\nUTC: " + formatLocalRange(snapshot.selected.Start, snapshot.selected.End, time.UTC)

		start := int(page) * confirmationPageSize
		end := start + confirmationPageSize
		if end > len(snapshot.common.TimeZones) {
			end = len(snapshot.common.TimeZones)
		}

		for _, zoneName := range snapshot.common.TimeZones[start:end] {
			location, zone := displayLocation(zoneName)
			if zone != "UTC" {
				view.text += "\n" + zone + ": " + formatLocalRange(snapshot.selected.Start, snapshot.selected.End, location)
			}
		}

		view.text += "\n\n" + message(group.Language, msgConfirmWarning)
		view.keyboard = append(view.keyboard, []models.InlineKeyboardButton{
			button(message(group.Language, msgConfirmApprove), callback("approve", "")),
		})
	}

	var navigation []models.InlineKeyboardButton
	if page > 0 {
		navigation = append(navigation, button(message(group.Language, msgPrevious),
			callback("page", strconv.FormatInt(page-1, 10))))
	}

	if page+1 < total {
		navigation = append(navigation, button(message(group.Language, msgNext),
			callback("page", strconv.FormatInt(page+1, 10))))
	}

	if len(navigation) > 0 {
		view.keyboard = append(view.keyboard, navigation)
	}

	if snapshot.view != "ranges" {
		view.keyboard = append(view.keyboard, []models.InlineKeyboardButton{
			button(message(group.Language, msgAvailabilityBack), callback("ranges", "")),
		})
	}

	view.keyboard = append(view.keyboard, []models.InlineKeyboardButton{
		button(message(group.Language, msgConfirmCancel), callback("cancel", "")),
	})
	view.text += "\n\n" + message(group.Language, msgConfirmResume)

	return view
}
