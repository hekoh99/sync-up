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
		text: message(group.Language, msgMenuTitle),
	}

	if open == nil {
		view.text += message(group.Language, msgNoOpenSession)
		view.keyboard = append(view.keyboard, []models.InlineKeyboardButton{
			button(message(group.Language, msgCreateSession), "create"),
		})
	} else {
		view.text += message(group.Language, msgMenuSession, open.Title, len(open.Submissions))
		view.keyboard = append(view.keyboard, []models.InlineKeyboardButton{
			button(message(group.Language, msgEditAvailability), "availability:"+open.SessionID),
		})
		view.keyboard = append(view.keyboard, []models.InlineKeyboardButton{
			button(message(group.Language, msgCurrentSession), detailCallback(open.SessionID, -1, -1)),
		})

		if len(open.Submissions) > 0 {
			view.keyboard = append(view.keyboard, []models.InlineKeyboardButton{
				button(message(group.Language, msgWithdrawAvailability), "withdraw:"+open.SessionID),
			})
		}
	}

	view.keyboard = append(view.keyboard, []models.InlineKeyboardButton{
		button(message(group.Language, msgViewSessions), "list:0"),
	})

	view.keyboard = append(view.keyboard, []models.InlineKeyboardButton{
		button(message(group.Language, msgLanguageButton), "settings:language"),
		button(message(group.Language, msgNotificationsButton), "settings:notifications"),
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
			status: message(group.Language, msgStatusOpen),
		})
	}

	for _, confirmed := range sessions.Confirmed {
		entries = append(entries, entry{
			id:     confirmed.SessionID,
			title:  confirmed.Title,
			status: message(group.Language, msgStatusConfirmed),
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
		text: message(group.Language, msgSessionsTitle),
	}

	if len(entries) == 0 {
		view.text += message(group.Language, msgNoSessions)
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
		navigation = append(navigation, button(message(group.Language, msgPrevious), fmt.Sprintf("list:%d", page-1)))
	}

	if page < lastPage {
		navigation = append(navigation, button(message(group.Language, msgNext), fmt.Sprintf("list:%d", page+1)))
	}

	if len(navigation) > 0 {
		view.keyboard = append(view.keyboard, navigation)
	}

	view.keyboard = append(view.keyboard, []models.InlineKeyboardButton{
		button(message(group.Language, msgMainMenu), "menu"),
	})

	return view
}

func renderSessionDetail(
	group ChatGroup,
	details scheduling.SessionDetailsDTO,
	page int,
	detailPage int,
) screen {
	status := message(group.Language, msgStatusOpen)
	if details.Status == string(scheduling.SessionConfirmed) {
		status = message(group.Language, msgStatusConfirmed)
	}

	view := screen{
		text: message(group.Language, msgSessionSummary, details.Title, status, len(details.Submissions)),
	}

	if details.ConfirmedTime != nil {
		view.text += "\n" + message(group.Language, msgConfirmedTime) + ":"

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
		navigation = append(navigation, button(message(group.Language, msgPrevious), data))
	}

	if detailPage+1 < len(pages) {
		data := detailCallback(details.SessionID, page, detailPage+1)
		navigation = append(navigation, button(message(group.Language, msgNext), data))
	}

	if len(navigation) > 0 {
		view.keyboard = append(view.keyboard, navigation)
	}

	if details.Status == string(scheduling.SessionOpen) {
		view.keyboard = append(view.keyboard, []models.InlineKeyboardButton{
			button(message(group.Language, msgEditAvailability), "availability:"+details.SessionID),
		})
		view.keyboard = append(view.keyboard, []models.InlineKeyboardButton{
			button(message(group.Language, msgRenameSession), "rename:"+details.SessionID),
		})

		if len(details.Submissions) > 0 {
			view.keyboard = append(view.keyboard, []models.InlineKeyboardButton{
				button(message(group.Language, msgWithdrawAvailability), "withdraw:"+details.SessionID),
			})
		}
	}

	view.keyboard = append(view.keyboard, []models.InlineKeyboardButton{
		button(message(group.Language, msgDeleteSession), "delete:"+details.SessionID),
	})

	if page >= 0 {
		view.keyboard = append(view.keyboard, []models.InlineKeyboardButton{
			button(message(group.Language, msgBackToSessions), fmt.Sprintf("list:%d", page)),
		})
	}

	view.keyboard = append(view.keyboard, []models.InlineKeyboardButton{
		button(message(group.Language, msgMainMenu), "menu"),
	})

	return view
}

func renderSettings(group ChatGroup, setting string) screen {
	view := screen{}

	if setting == "language" {
		current := supportedLanguages[0].nativeName
		var choices []models.InlineKeyboardButton

		for _, language := range supportedLanguages {
			if language.language == group.Language {
				current = language.nativeName
			}

			choices = append(choices, button(language.nativeName, "settings:language:"+string(language.language)))
		}

		view.text = message(group.Language, msgLanguageTitle) + "\n" +
			message(group.Language, msgCurrentSetting, current)
		view.keyboard = [][]models.InlineKeyboardButton{choices}
	} else {
		current := message(group.Language, msgNotificationDefault)
		switch group.NotificationMode {
		case NotificationSilent:
			current = message(group.Language, msgNotificationSilent)
		case NotificationOff:
			current = message(group.Language, msgNotificationOff)
		}

		view.text = message(group.Language, msgNotificationsTitle) + "\n" +
			message(group.Language, msgCurrentSetting, current)
		view.keyboard = [][]models.InlineKeyboardButton{
			{
				button(message(group.Language, msgNotificationDefault), "settings:notifications:default"),
				button(message(group.Language, msgNotificationSilent), "settings:notifications:silent"),
				button(message(group.Language, msgNotificationOff), "settings:notifications:off"),
			},
		}
	}

	view.keyboard = append(view.keyboard, []models.InlineKeyboardButton{
		button(message(group.Language, msgMainMenu), "menu"),
	})

	return view
}
