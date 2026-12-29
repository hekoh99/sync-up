package telegram

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/go-telegram/bot/models"
)

func renderAvailability(group ChatGroup, flowID string, snapshot availabilitySnapshot) screen {
	view := screen{}
	callback := func(action, argument string) string {
		return availabilityCallback(flowID, snapshot.revision, action, argument)
	}

	switch snapshot.view {
	case "zones":
		view.text = message(group.Language, msgAvailabilityResults) +
			"\nGeoNames (modified), CC BY 4.0: https://www.geonames.org/ • https://creativecommons.org/licenses/by/4.0/"

		start, end, page := availabilityPage(snapshot.page, len(snapshot.results))

		for index := start; index < end; index++ {
			result := snapshot.results[index]
			label := result.Name

			if result.Region != "" {
				label += ", " + result.Region
			}

			if result.Country != "" {
				label += ", " + result.Country
			}

			label += " — " + result.TimeZone
			view.keyboard = append(view.keyboard, []models.InlineKeyboardButton{
				button(label, callback("pick", strconv.Itoa(index))),
			})
		}

		view.keyboard = appendAvailabilityPages(view.keyboard, group.Language, page, len(snapshot.results), callback)
		view.keyboard = append(view.keyboard, []models.InlineKeyboardButton{
			button(message(group.Language, msgAvailabilitySearchAgain), callback("zone", "")),
			button(message(group.Language, msgAvailabilityBack), callback("summary", "")),
		})
	case "calendar":
		view.text = message(group.Language, msgAvailabilityCalendar) + "\n\n" +
			message(group.Language, msgAvailabilityResumeHint)

		view.keyboard = append(view.keyboard, []models.InlineKeyboardButton{
			button("‹", callback("month", "-1")),
			button(snapshot.month.Format("2006.01"), callback("noop", "")),
			button("›", callback("month", "1")),
		})

		var weekdays []models.InlineKeyboardButton
		for _, day := range strings.Fields(message(group.Language, msgAvailabilityWeekdays)) {
			weekdays = append(weekdays, button(day, callback("noop", "")))
		}
		view.keyboard = append(view.keyboard, weekdays)

		lastDay := time.Date(snapshot.month.Year(), snapshot.month.Month()+1, 0, 0, 0, 0, 0, time.UTC)
		count := lastDay.Day()
		var row []models.InlineKeyboardButton
		weekday := (int(snapshot.month.Weekday()) + 6) % 7

		for index := 0; index < weekday; index++ {
			row = append(row, button("·", callback("noop", "")))
		}

		for day := 1; day <= count; day++ {
			date := time.Date(snapshot.month.Year(), snapshot.month.Month(), day, 0, 0, 0, 0, time.UTC)
			row = append(row, button(strconv.Itoa(day), callback("day", date.Format("20060102"))))

			if len(row) == 7 || day == count {
				view.keyboard = append(view.keyboard, row)
				row = nil
			}
		}

		view.keyboard = append(view.keyboard, []models.InlineKeyboardButton{
			button(message(group.Language, msgAvailabilityTypeDate), callback("dateinput", "")),
			button(message(group.Language, msgAvailabilityBack), callback("summary", "")),
		})
	case "slots":
		date := fmt.Sprintf("%04d.%02d.%02d", snapshot.date.Year, snapshot.date.Month, snapshot.date.Day)
		view.text = message(group.Language, msgAvailabilitySlots, date)

		if len(snapshot.visibleSlots) == 0 {
			view.text += "\n" + message(group.Language, msgAvailabilityNoSlots)
		}

		start, end, page := availabilityPage(snapshot.page, len(snapshot.visibleSlots))

		for position := start; position < end; position++ {
			index := snapshot.visibleSlots[position]
			marker := "○"

			switch snapshot.selections[index] {
			case SlotPartiallySelected:
				marker = "◐"
			case SlotFullySelected:
				marker = "●"
			}

			slot := snapshot.slots[index]
			label := marker + " " + formatSlot(slot)
			view.keyboard = append(view.keyboard, []models.InlineKeyboardButton{
				button(label, callback("slot", strconv.Itoa(index))),
			})
		}

		view.keyboard = appendAvailabilityPages(view.keyboard, group.Language, page, len(snapshot.visibleSlots), callback)
		view.keyboard = append(view.keyboard, []models.InlineKeyboardButton{
			button(message(group.Language, msgAvailabilityAddDate), callback("calendar", "")),
			button(message(group.Language, msgAvailabilityReview), callback("summary", "")),
		})
	default:
		view.text = message(group.Language, msgAvailabilitySummary)

		if snapshot.zone != "" {
			view.text += "\n" + message(group.Language, msgAvailabilityZone, snapshot.zone)
		}

		if len(snapshot.visibleRanges) == 0 {
			view.text += "\n" + message(group.Language, msgAvailabilityEmpty)
		}

		start, end, page := availabilityPage(snapshot.page, len(snapshot.visibleRanges))
		location, err := time.LoadLocation(snapshot.zone)
		if err != nil {
			location = time.UTC
		}

		for position := start; position < end; position++ {
			index := snapshot.visibleRanges[position]
			selected := snapshot.ranges[index]
			startUTC := selected.Start()
			if startUTC.Before(snapshot.observedAt) {
				startUTC = snapshot.observedAt
			}

			endUTC := selected.End()
			view.text += fmt.Sprintf("\n%d. %s", position+1, formatLocalRange(startUTC, endUTC, location))

			view.keyboard = append(view.keyboard, []models.InlineKeyboardButton{
				button(message(group.Language, msgAvailabilityRemove, position+1), callback("remove", strconv.Itoa(index))),
			})
		}

		view.keyboard = appendAvailabilityPages(view.keyboard, group.Language, page, len(snapshot.visibleRanges), callback)
		view.keyboard = append(view.keyboard, []models.InlineKeyboardButton{
			button(message(group.Language, msgAvailabilityZoneSearch), callback("zone", "")),
			button(message(group.Language, msgAvailabilityAddDate), callback("calendar", "")),
		})
		view.keyboard = append(view.keyboard, []models.InlineKeyboardButton{
			button(message(group.Language, msgAvailabilitySubmit), callback("save", "")),
		})

		if snapshot.hadSubmission {
			view.keyboard = append(view.keyboard, []models.InlineKeyboardButton{
				button(message(group.Language, msgWithdrawAvailability), callback("withdraw", "")),
			})
		}
	}

	if snapshot.view != "calendar" {
		view.text += "\n\n" + message(group.Language, msgAvailabilityResumeHint)
	}
	view.keyboard = append(view.keyboard, []models.InlineKeyboardButton{
		button(message(group.Language, msgCancelFlow), callback("cancel", "")),
	})

	return view
}

func availabilityPage(page, length int) (int, int, int) {
	lastPage := 0

	if length > 0 {
		lastPage = (length - 1) / availabilityPageSize
	}

	if page < 0 {
		page = 0
	}

	if page > lastPage {
		page = lastPage
	}

	start := page * availabilityPageSize
	end := start + availabilityPageSize

	if end > length {
		end = length
	}

	return start, end, page
}

func appendAvailabilityPages(
	keyboard [][]models.InlineKeyboardButton,
	language Language,
	page, length int,
	callback func(string, string) string,
) [][]models.InlineKeyboardButton {
	var row []models.InlineKeyboardButton

	if page > 0 {
		row = append(row, button(message(language, msgPrevious), callback("page", strconv.Itoa(page-1))))
	}

	if (page+1)*availabilityPageSize < length {
		row = append(row, button(message(language, msgNext), callback("page", strconv.Itoa(page+1))))
	}

	if len(row) > 0 {
		keyboard = append(keyboard, row)
	}

	return keyboard
}
