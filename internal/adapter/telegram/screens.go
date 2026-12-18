package telegram

import (
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-telegram/bot/models"
	"github.com/hekoh99/sync-up/internal/scheduling"
)

const sessionsPerPage = 3

type screen struct {
	text     string
	keyboard [][]models.InlineKeyboardButton
}

func label(language Language, english, korean string) string {
	if language == LanguageKorean {
		return korean
	}

	return english
}

func button(text, data string) models.InlineKeyboardButton {
	if len([]rune(text)) > 100 {
		text = string([]rune(text)[:99]) + "…"
	}

	return models.InlineKeyboardButton{
		Text:         text,
		CallbackData: data,
	}
}

func screenText(text string) string {
	if len(text) <= 3500 {
		return text
	}

	text = text[:3490]
	for !utf8.ValidString(text) {
		text = text[:len(text)-1]
	}

	return text + "\n…"
}

func detailCallback(sessionID string, page, detailPage int) string {
	if sessionID == "" || strings.Contains(sessionID, ":") || !utf8.ValidString(sessionID) {
		return ""
	}

	data := fmt.Sprintf("detail:%s:%d", sessionID, page)
	if detailPage >= 0 {
		data += fmt.Sprintf(":%d", detailPage)
	}

	if len(data) > 64 {
		return ""
	}

	return data
}

func validKeyboard(keyboard [][]models.InlineKeyboardButton) bool {
	for _, row := range keyboard {
		for _, item := range row {
			if len(item.CallbackData) == 0 || len(item.CallbackData) > 64 ||
				!utf8.ValidString(item.CallbackData) {
				return false
			}
		}
	}

	return true
}

func renderMainMenu(group ChatGroup, open *scheduling.SessionDetailsDTO) screen {
	view := screen{
		text: label(group.Language, "SyncUp — Main menu", "SyncUp — 메인 메뉴"),
	}

	if open == nil {
		view.text += label(group.Language, "\nNo open session.", "\n열린 세션이 없습니다.")
	} else {
		view.text += fmt.Sprintf("\n%s\n%s: %d", open.Title,
			label(group.Language, "Submissions", "제출"), len(open.Submissions))
		view.keyboard = append(view.keyboard, []models.InlineKeyboardButton{
			button(label(group.Language, "Current session", "현재 세션"), detailCallback(open.SessionID, -1, -1)),
		})
	}

	view.keyboard = append(view.keyboard, []models.InlineKeyboardButton{
		button(label(group.Language, "View sessions", "세션 목록"), "list:0"),
	})
	return view
}

func renderSessionList(group ChatGroup, sessions scheduling.GroupSessionsDTO, page int) screen {
	type entry struct {
		id     string
		title  string
		status string
	}

	entries := make([]entry, 0, len(sessions.Confirmed)+1)
	if sessions.Open != nil {
		entries = append(entries, entry{
			id:     sessions.Open.SessionID,
			title:  sessions.Open.Title,
			status: label(group.Language, "Open", "열림"),
		})
	}

	for _, confirmed := range sessions.Confirmed {
		entries = append(entries, entry{
			id:     confirmed.SessionID,
			title:  confirmed.Title,
			status: label(group.Language, "Confirmed", "확정"),
		})
	}

	lastPage := 0
	if len(entries) > 0 {
		lastPage = (len(entries) - 1) / sessionsPerPage
	}

	if page > lastPage {
		page = lastPage
	}

	view := screen{
		text: label(group.Language, "Sessions", "세션 목록"),
	}

	if len(entries) == 0 {
		view.text += label(group.Language, "\nNo sessions yet.", "\n세션이 없습니다.")
	}

	start := page * sessionsPerPage
	end := start + sessionsPerPage
	if end > len(entries) {
		end = len(entries)
	}

	for _, item := range entries[start:end] {
		view.text += fmt.Sprintf("\n• %s — %s", item.title, item.status)
		view.keyboard = append(view.keyboard, []models.InlineKeyboardButton{
			button(item.title, detailCallback(item.id, page, -1)),
		})
	}

	var navigation []models.InlineKeyboardButton
	if page > 0 {
		navigation = append(navigation, button(label(group.Language, "Previous", "이전"), fmt.Sprintf("list:%d", page-1)))
	}

	if page < lastPage {
		navigation = append(navigation, button(label(group.Language, "Next", "다음"), fmt.Sprintf("list:%d", page+1)))
	}

	if len(navigation) > 0 {
		view.keyboard = append(view.keyboard, navigation)
	}

	view.keyboard = append(view.keyboard, []models.InlineKeyboardButton{
		button(label(group.Language, "Main menu", "메인 메뉴"), "menu"),
	})

	return view
}

func renderSessionDetail(
	group ChatGroup,
	details scheduling.SessionDetailsDTO,
	page int,
	detailPage int,
) screen {
	status := label(group.Language, "Open", "열림")
	if details.Status == string(scheduling.SessionConfirmed) {
		status = label(group.Language, "Confirmed", "확정")
	}

	view := screen{
		text: fmt.Sprintf("%s\n%s: %s\n%s: %d", details.Title,
			label(group.Language, "Status", "상태"), status,
			label(group.Language, "Submissions", "제출"), len(details.Submissions)),
	}

	if details.ConfirmedTime != nil {
		view.text += "\n" + label(group.Language, "Confirmed time", "확정 시간") + ":"

		zones := make(map[string]bool)

		for _, submission := range details.Submissions {
			zones[submission.TimeZone] = true
		}

		names := make([]string, 0, len(zones))

		for zone := range zones {
			names = append(names, zone)
		}

		sort.Strings(names)

		if len(names) == 0 {
			names = append(names, "UTC")
		}

		for _, zone := range names {
			location, err := time.LoadLocation(zone)
			displayZone := zone
			if err != nil {
				location = time.UTC
				displayZone = "UTC"
			}

			start := details.ConfirmedTime.Start.In(location)
			end := details.ConfirmedTime.End.In(location)

			view.text += fmt.Sprintf("\n%s: %s – %s", displayZone,
				start.Format("2006-01-02 15:04 MST"),
				end.Format("2006-01-02 15:04 MST"))
		}

	}

	var pages []string

	for len(view.text) > 3500 {
		end := 3500

		for !utf8.ValidString(view.text[:end]) {
			end--
		}

		pages = append(pages, view.text[:end])
		view.text = view.text[end:]
	}

	pages = append(pages, view.text)

	if detailPage >= len(pages) {
		detailPage = len(pages) - 1
	}

	view.text = pages[detailPage]

	var navigation []models.InlineKeyboardButton

	if detailPage > 0 {
		data := detailCallback(details.SessionID, page, detailPage-1)
		navigation = append(navigation, button(label(group.Language, "Previous", "이전"), data))
	}

	if detailPage+1 < len(pages) {
		data := detailCallback(details.SessionID, page, detailPage+1)
		navigation = append(navigation, button(label(group.Language, "Next", "다음"), data))
	}

	if len(navigation) > 0 {
		view.keyboard = append(view.keyboard, navigation)
	}

	if page >= 0 {
		view.keyboard = append(view.keyboard, []models.InlineKeyboardButton{
			button(label(group.Language, "Back to sessions", "세션 목록으로"), fmt.Sprintf("list:%d", page)),
		})
	}

	view.keyboard = append(view.keyboard, []models.InlineKeyboardButton{
		button(label(group.Language, "Main menu", "메인 메뉴"), "menu"),
	})

	return view
}
