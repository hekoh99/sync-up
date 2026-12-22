package telegram

import (
	"strconv"
	"time"

	"github.com/hekoh99/sync-up/internal/scheduling"
)

const confirmationPageSize = 6

func boundaryLast(selected scheduling.TimeRangeDTO) int64 {
	seconds := selected.End.Unix() - selected.Start.Unix()
	if selected.End.Nanosecond() < selected.Start.Nanosecond() {
		seconds--
	}

	steps := seconds / int64((30 * time.Minute).Seconds())
	boundary := time.Unix(selected.Start.Unix()+steps*1800, int64(selected.Start.Nanosecond())).UTC()
	if boundary.Before(selected.End) {
		steps++
	}

	return steps
}

func boundaryAt(selected scheduling.TimeRangeDTO, index int64) time.Time {
	if index == boundaryLast(selected) {
		return selected.End
	}

	return time.Unix(selected.Start.Unix()+index*1800, int64(selected.Start.Nanosecond())).UTC()
}

func lastConfirmationStart(selected scheduling.TimeRangeDTO) int64 {
	latest := selected.End.Add(-30 * time.Minute)
	seconds := latest.Unix() - selected.Start.Unix()
	if latest.Nanosecond() < selected.Start.Nanosecond() {
		seconds--
	}

	return seconds / 1800
}

func confirmationSelection(snapshot confirmationSnapshot, action, argument string) (scheduling.TimeRangeDTO, error) {
	if snapshot.rangeIndex < 0 || snapshot.rangeIndex >= len(snapshot.common.Ranges) {
		return scheduling.TimeRangeDTO{}, ErrInputOutdated
	}

	selected := snapshot.common.Ranges[snapshot.rangeIndex]
	if action == "whole" {
		return selected, nil
	}

	index, err := strconv.ParseInt(argument, 10, 64)
	first := snapshot.startIndex + 1 + int64(snapshot.page)*confirmationPageSize
	last := first + confirmationPageSize
	if err != nil || index < first || index >= last || index > boundaryLast(selected) {
		return scheduling.TimeRangeDTO{}, ErrInputOutdated
	}

	return scheduling.TimeRangeDTO{
		Start: boundaryAt(selected, snapshot.startIndex),
		End:   boundaryAt(selected, index),
	}, nil
}

func confirmationPages(view string, common scheduling.CommonAvailabilityDTO, rangeIndex int, startIndex int64) int64 {
	switch view {
	case "ranges":
		return int64(len(common.Ranges))
	case "start":
		selected := common.Ranges[rangeIndex]

		return (lastConfirmationStart(selected) + confirmationPageSize) / confirmationPageSize
	case "end":
		selected := common.Ranges[rangeIndex]
		count := boundaryLast(selected) - startIndex

		return (count + confirmationPageSize - 1) / confirmationPageSize
	case "review":
		count := len(common.TimeZones)
		if count == 0 {
			return 1
		}

		return int64((count + confirmationPageSize - 1) / confirmationPageSize)
	default:
		return 1
	}
}

func changeConfirmation(
	flow *confirmationFlow,
	action, argument string,
	selected scheduling.TimeRangeDTO,
	refreshed scheduling.CommonAvailabilityDTO,
) error {
	switch action {
	case "page":
		page, err := strconv.ParseInt(argument, 10, 64)
		pages := confirmationPages(flow.view, flow.common, flow.rangeIndex, flow.startIndex)
		if err != nil || page < 0 || page >= pages ||
			(flow.view != "ranges" && flow.view != "start" && flow.view != "end" && flow.view != "review") {
			return ErrInputOutdated
		}

		flow.page = int(page)
	case "range":
		if flow.view != "ranges" || argument != "" || flow.page < 0 || flow.page >= len(flow.common.Ranges) {
			return ErrInputOutdated
		}

		flow.rangeIndex = flow.page
		flow.view = "choice"
		flow.page = 0
	case "ranges":
		if argument != "" || flow.view == "ranges" {
			return ErrInputOutdated
		}

		flow.view = "ranges"
		flow.page = 0
	case "part":
		if flow.view != "choice" || argument != "" {
			return ErrInputOutdated
		}

		flow.view = "start"
		flow.page = 0
	case "start":
		index, err := strconv.ParseInt(argument, 10, 64)
		first := int64(flow.page) * confirmationPageSize
		if err != nil || flow.view != "start" || index < first || index >= first+confirmationPageSize ||
			index > lastConfirmationStart(flow.common.Ranges[flow.rangeIndex]) {
			return ErrInputOutdated
		}

		flow.startIndex = index
		flow.view = "end"
		flow.page = 0
	case "whole", "end":
		if (action == "whole" && (flow.view != "choice" || argument != "")) ||
			(action == "end" && flow.view != "end") {
			return ErrInputOutdated
		}

		flow.selected = selected
		flow.common = refreshed
		flow.view = "review"
		flow.page = 0
	default:
		return ErrInputOutdated
	}

	return nil
}
