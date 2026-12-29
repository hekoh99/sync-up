package telegram

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/go-telegram/bot/models"
	"github.com/hekoh99/sync-up/internal/scheduling"
)

const availabilityViewPageSize = 6

type submissionPage struct {
	submission scheduling.AvailabilitySubmissionDTO
	ranges     []scheduling.TimeRangeDTO
}

type commonPage struct {
	index    int
	selected scheduling.TimeRangeDTO
	zones    []string
}

func availabilityViewCallback(kind, sessionID string, sessionPage, page int) string {
	return fmt.Sprintf("%s:%s:%d:%d", kind, sessionID, sessionPage, page)
}

func (runtime *Runtime) submittedAvailability(
	ctx context.Context,
	group ChatGroup,
	sessionID string,
	sessionPage, page int,
) (screen, error) {
	details, err := runtime.visibleSession(ctx, group, sessionID)
	if err != nil {
		return screen{}, err
	}

	pages := submissionPages(details.Submissions, time.Now())
	page = clampViewPage(page, len(pages))
	title := limitDisplayText(details.Title, 200)
	text := message(group.Language, msgSubmissionsTitle, title)

	if len(pages) == 0 {
		text += "\n\n" + message(group.Language, msgNoSubmissions)
	} else {
		current := pages[page]
		name := current.submission.UserID
		if runtime.displayNames != nil {
			name = runtime.displayNames.resolve(ctx, group, current.submission.UserID)
		}

		location, zone := displayLocation(current.submission.TimeZone)
		text += fmt.Sprintf("\n\n%s — %s", limitDisplayText(name, 160), zone)

		if len(current.ranges) == 0 {
			text += "\n" + message(group.Language, msgNoFutureSubmission)
		}

		for _, selected := range current.ranges {
			text += "\n" + formatLocalRange(selected.Start, selected.End, location)
		}
	}

	return renderAvailabilityView(group, "sub", sessionID, sessionPage, page, len(pages), text), nil
}

func submissionPages(submissions []scheduling.AvailabilitySubmissionDTO, now time.Time) []submissionPage {
	var pages []submissionPage
	for _, submission := range submissions {
		var ranges []scheduling.TimeRangeDTO
		for _, selected := range submission.Ranges {
			if !selected.End.After(now) {
				continue
			}

			if selected.Start.Before(now) {
				selected.Start = now
			}

			ranges = append(ranges, selected)
		}

		if len(ranges) == 0 {
			pages = append(pages, submissionPage{
				submission: submission,
			})
			continue
		}

		for start := 0; start < len(ranges); start += availabilityViewPageSize {
			end := start + availabilityViewPageSize
			if end > len(ranges) {
				end = len(ranges)
			}

			pages = append(pages, submissionPage{
				submission: submission,
				ranges:     ranges[start:end],
			})
		}
	}

	return pages
}

func (runtime *Runtime) commonAvailability(
	ctx context.Context,
	group ChatGroup,
	sessionID string,
	sessionPage, page int,
) (screen, error) {
	details, err := runtime.visibleSession(ctx, group, sessionID)
	if err != nil {
		return screen{}, err
	}

	minimum := 30 * time.Minute
	common, err := runtime.scheduling.GetCommonAvailability(ctx, sessionID, group.GroupID, &minimum)
	if err != nil {
		var classified *scheduling.Error
		if errors.As(err, &classified) &&
			(classified.Kind == scheduling.NotFound || classified.Kind == scheduling.Forbidden) {
			return screen{}, errSessionNotAvailable
		}

		return screen{}, err
	}

	pages := commonPages(common)
	page = clampViewPage(page, len(pages))
	title := limitDisplayText(details.Title, 200)
	text := message(group.Language, msgCommonTitle, title)
	text += "\n" + message(group.Language, msgCommonCount, common.SubmissionCount)

	switch {
	case common.SubmissionCount == 0:
		text += "\n\n" + message(group.Language, msgNoSubmissions)
	case !common.HasCommonAvailability:
		text += "\n\n" + message(group.Language, msgNoCommon)
	case len(common.Ranges) == 0:
		text += "\n\n" + message(group.Language, msgNoQualifyingCommon)
	default:
		current := pages[page]
		duration := formatRangeDuration(current.selected.Start, current.selected.End)
		text += fmt.Sprintf("\n\n%d. %s", current.index+1,
			message(group.Language, msgCommonDuration, duration))
		text += "\nUTC: " + formatLocalRange(current.selected.Start, current.selected.End, time.UTC)

		for _, zoneName := range current.zones {
			location, zone := displayLocation(zoneName)
			if zone == "UTC" {
				continue
			}

			text += "\n" + zone + ": " + formatLocalRange(current.selected.Start, current.selected.End, location)
		}
	}

	view := renderAvailabilityView(group, "common", sessionID, sessionPage, page, len(pages), text)
	if len(common.Ranges) > 0 && details.Status == string(scheduling.SessionOpen) {
		view.keyboard = append([][]models.InlineKeyboardButton{
			{
				button(message(group.Language, msgConfirmStart), "confirm:"+sessionID),
			},
		}, view.keyboard...)
	}

	return view, nil
}

func commonPages(common scheduling.CommonAvailabilityDTO) []commonPage {
	var pages []commonPage
	for index, selected := range common.Ranges {
		if len(common.TimeZones) == 0 {
			pages = append(pages, commonPage{
				index:    index,
				selected: selected,
			})
			continue
		}

		for start := 0; start < len(common.TimeZones); start += availabilityViewPageSize {
			end := start + availabilityViewPageSize
			if end > len(common.TimeZones) {
				end = len(common.TimeZones)
			}

			pages = append(pages, commonPage{
				index:    index,
				selected: selected,
				zones:    common.TimeZones[start:end],
			})
		}
	}

	return pages
}

func clampViewPage(page, total int) int {
	if page < 0 || total == 0 {
		return 0
	}
	if page >= total {
		return total - 1
	}

	return page
}

func renderAvailabilityView(
	group ChatGroup,
	kind, sessionID string,
	sessionPage, page, total int,
	text string,
) screen {
	view := screen{
		text: text,
	}

	var navigation []models.InlineKeyboardButton
	if page > 0 {
		navigation = append(navigation, button(message(group.Language, msgPrevious),
			availabilityViewCallback(kind, sessionID, sessionPage, page-1)))
	}

	if page+1 < total {
		navigation = append(navigation, button(message(group.Language, msgNext),
			availabilityViewCallback(kind, sessionID, sessionPage, page+1)))
	}

	if len(navigation) > 0 {
		view.keyboard = append(view.keyboard, navigation)
	}

	view.keyboard = append(view.keyboard, []models.InlineKeyboardButton{
		button(message(group.Language, msgBackToDetail), detailCallback(sessionID, sessionPage, 0)),
	})

	return view
}
