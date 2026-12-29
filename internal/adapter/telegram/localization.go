package telegram

import (
	"fmt"
	"log/slog"
)

type messageKey string

const (
	msgInvalidInput                messageKey = "invalid_input"
	msgConfirmStart                messageKey = "confirm_start"
	msgConfirmRanges               messageKey = "confirm_ranges"
	msgConfirmChooseRange          messageKey = "confirm_choose_range"
	msgConfirmChooseWhole          messageKey = "confirm_choose_whole"
	msgConfirmChoosePart           messageKey = "confirm_choose_part"
	msgConfirmChooseStart          messageKey = "confirm_choose_start"
	msgConfirmChooseEnd            messageKey = "confirm_choose_end"
	msgConfirmReview               messageKey = "confirm_review"
	msgConfirmWarning              messageKey = "confirm_warning"
	msgConfirmApprove              messageKey = "confirm_approve"
	msgConfirmOutdated             messageKey = "confirm_outdated"
	msgConfirmCompleted            messageKey = "confirm_completed"
	msgConfirmCompletedShort       messageKey = "confirm_completed_short"
	msgConfirmResume               messageKey = "confirm_resume"
	msgConfirmCancel               messageKey = "confirm_cancel"
	msgConfirmCancelled            messageKey = "confirm_cancelled"
	msgViewSubmissions             messageKey = "view_submissions"
	msgViewCommon                  messageKey = "view_common"
	msgSubmissionsTitle            messageKey = "submissions_title"
	msgNoSubmissions               messageKey = "no_submissions"
	msgNoFutureSubmission          messageKey = "no_future_submission"
	msgCommonTitle                 messageKey = "common_title"
	msgCommonCount                 messageKey = "common_count"
	msgNoCommon                    messageKey = "no_common"
	msgNoQualifyingCommon          messageKey = "no_qualifying_common"
	msgCommonDuration              messageKey = "common_duration"
	msgBackToDetail                messageKey = "back_to_detail"
	msgAvailabilityWeekdays        messageKey = "availability_weekdays"
	msgAvailabilitySavedShort      messageKey = "availability_saved_short"
	msgAvailabilityUpdatedShort    messageKey = "availability_updated_short"
	msgEditAvailability            messageKey = "edit_availability"
	msgAvailabilityZone            messageKey = "availability_zone"
	msgAvailabilityEmpty           messageKey = "availability_empty"
	msgAvailabilitySearch          messageKey = "availability_search"
	msgAvailabilityDatePrompt      messageKey = "availability_date_prompt"
	msgAvailabilityDateInvalid     messageKey = "availability_date_invalid"
	msgAvailabilityNoSlots         messageKey = "availability_no_slots"
	msgAvailabilityCalendar        messageKey = "availability_calendar"
	msgAvailabilitySlots           messageKey = "availability_slots"
	msgAvailabilitySummary         messageKey = "availability_summary"
	msgAvailabilityZoneSearch      messageKey = "availability_zone_search"
	msgAvailabilityAddDate         messageKey = "availability_add_date"
	msgAvailabilityTypeDate        messageKey = "availability_type_date"
	msgAvailabilityReview          messageKey = "availability_review"
	msgAvailabilitySubmit          messageKey = "availability_submit"
	msgAvailabilityRemove          messageKey = "availability_remove"
	msgAvailabilityEmptySubmit     messageKey = "availability_empty_submit"
	msgAvailabilityNoResults       messageKey = "availability_no_results"
	msgAvailabilityResults         messageKey = "availability_results"
	msgAvailabilitySaved           messageKey = "availability_saved"
	msgAvailabilityUpdated         messageKey = "availability_updated"
	msgAvailabilityResumeHint      messageKey = "availability_resume_hint"
	msgAvailabilityNoResume        messageKey = "availability_no_resume"
	msgAvailabilitySearchAgain     messageKey = "availability_search_again"
	msgAvailabilityBack            messageKey = "availability_back"
	msgAvailabilityPast            messageKey = "availability_past"
	msgAvailabilityUnavailableDate messageKey = "availability_unavailable_date"
	msgAvailabilityZoneRequired    messageKey = "availability_zone_required"
	msgWithdrawAvailability        messageKey = "withdraw_availability"
	msgWithdrawPrompt              messageKey = "withdraw_prompt"
	msgConfirmWithdraw             messageKey = "confirm_withdraw"
	msgNoAvailability              messageKey = "no_availability"
	msgWithdrawalDone              messageKey = "withdrawal_done"
	msgWithdrawalResult            messageKey = "withdrawal_result"
	msgUserFallback                messageKey = "user_fallback"
	msgDeletionDone                messageKey = "deletion_done"
	msgCreateSession               messageKey = "create_session"
	msgRenameSession               messageKey = "rename_session"
	msgDeleteSession               messageKey = "delete_session"
	msgTitlePrompt                 messageKey = "title_prompt"
	msgRenamePrompt                messageKey = "rename_prompt"
	msgTitleInvalid                messageKey = "title_invalid"
	msgDeletePrompt                messageKey = "delete_prompt"
	msgConfirmDelete               messageKey = "confirm_delete"
	msgCancelFlow                  messageKey = "cancel_flow"
	msgReplacePrompt               messageKey = "replace_prompt"
	msgReplaceYes                  messageKey = "replace_yes"
	msgReplaceNo                   messageKey = "replace_no"
	msgFlowUnavailable             messageKey = "flow_unavailable"
	msgFlowKept                    messageKey = "flow_kept"
	msgSessionCreated              messageKey = "session_created"
	msgSessionRenamed              messageKey = "session_renamed"
	msgSessionDeleted              messageKey = "session_deleted"
	msgSessionConflict             messageKey = "session_conflict"
	msgSessionClosed               messageKey = "session_closed"
	msgSettingsSavedRefreshFailed  messageKey = "settings_saved_refresh_failed"
	msgMenuSession                 messageKey = "menu_session"
	msgSessionSummary              messageKey = "session_summary"
	msgGroupNotReady               messageKey = "group_not_ready"
	msgBotAdminRequired            messageKey = "bot_admin_required"
	msgIdentityUnavailable         messageKey = "identity_unavailable"
	msgMembershipRequired          messageKey = "membership_required"
	msgAdminRequired               messageKey = "admin_required"
	msgAccessUnavailable           messageKey = "access_unavailable"
	msgNoActiveInput               messageKey = "no_active_input"
	msgInputCancelled              messageKey = "input_cancelled"
	msgWelcome                     messageKey = "welcome"
	msgActionUnavailable           messageKey = "action_unavailable"
	msgSessionUnavailable          messageKey = "session_unavailable"
	msgActionFailed                messageKey = "action_failed"
	msgMenuTitle                   messageKey = "menu_title"
	msgNoOpenSession               messageKey = "no_open_session"
	msgCurrentSession              messageKey = "current_session"
	msgViewSessions                messageKey = "view_sessions"
	msgStatusOpen                  messageKey = "status_open"
	msgStatusConfirmed             messageKey = "status_confirmed"
	msgSessionsTitle               messageKey = "sessions_title"
	msgNoSessions                  messageKey = "no_sessions"
	msgPrevious                    messageKey = "previous"
	msgNext                        messageKey = "next"
	msgMainMenu                    messageKey = "main_menu"
	msgConfirmedTime               messageKey = "confirmed_time"
	msgBackToSessions              messageKey = "back_to_sessions"
	msgDepartureNotice             messageKey = "departure_notice"
	msgGroupWelcome                messageKey = "group_welcome"
	msgGroupRecovering             messageKey = "group_recovering"
	msgAdminSetup                  messageKey = "admin_setup"
	msgPrivateGuidance             messageKey = "private_guidance"
	msgLanguageTitle               messageKey = "language_title"
	msgNotificationsTitle          messageKey = "notifications_title"
	msgCurrentSetting              messageKey = "current_setting"
	msgLanguageButton              messageKey = "language_button"
	msgNotificationsButton         messageKey = "notifications_button"
	msgNotificationDefault         messageKey = "notification_default"
	msgNotificationSilent          messageKey = "notification_silent"
	msgNotificationOff             messageKey = "notification_off"
	msgSettingsSaved               messageKey = "settings_saved"
)

// messageResources keeps translations independent from interaction logic.
var messageResources = map[Language]map[messageKey]string{
	LanguageEnglish: {
		msgInvalidInput:                "The input is invalid. Please review it and try again.",
		msgConfirmStart:                "Confirm session",
		msgConfirmRanges:               "Choose a common availability range — %s",
		msgConfirmChooseRange:          "Choose this range",
		msgConfirmChooseWhole:          "Use entire range",
		msgConfirmChoosePart:           "Choose part of range",
		msgConfirmChooseStart:          "Choose a start time",
		msgConfirmChooseEnd:            "Choose an end time",
		msgConfirmReview:               "Confirm session — %s",
		msgConfirmWarning:              "Confirmation is irreversible. The session can no longer be modified.",
		msgConfirmApprove:              "Confirm session",
		msgConfirmOutdated:             "Availability has changed or the start has passed. Review common availability and choose a future start.",
		msgConfirmCompleted:            "Session confirmed: %s",
		msgConfirmCompletedShort:       "Session confirmed.",
		msgConfirmResume:               "/resume: continue\n/back: choose a range\n/cancel: cancel confirmation",
		msgConfirmCancel:               "Cancel confirmation process",
		msgConfirmCancelled:            "Confirmation process cancelled. No confirmation was submitted by this action.",
		msgViewSubmissions:             "Submitted availability",
		msgViewCommon:                  "Common availability",
		msgSubmissionsTitle:            "Submitted availability — %s",
		msgNoSubmissions:               "No availability has been submitted.",
		msgNoFutureSubmission:          "Submitted; no current or future availability remains.",
		msgCommonTitle:                 "Common availability — %s",
		msgCommonCount:                 "Submissions included: %d",
		msgNoCommon:                    "No current or future common availability exists.",
		msgNoQualifyingCommon:          "No current or future common range is at least 30 minutes.",
		msgCommonDuration:              "Duration: %s",
		msgBackToDetail:                "Back to session",
		msgAvailabilityWeekdays:        "Mon Tue Wed Thu Fri Sat Sun",
		msgAvailabilitySavedShort:      "Availability submitted.",
		msgAvailabilityUpdatedShort:    "Availability updated.",
		msgEditAvailability:            "Submit / edit availability",
		msgAvailabilityZone:            "Time zone: %s",
		msgAvailabilityEmpty:           "No ranges selected.",
		msgAvailabilitySearch:          "Reply with a city name, such as Seoul, Toronto, or London.\nCity data: GeoNames (modified), CC BY 4.0: https://www.geonames.org/ • https://creativecommons.org/licenses/by/4.0/",
		msgAvailabilityDatePrompt:      "Reply with a date as YYYY.MM.DD.",
		msgAvailabilityDateInvalid:     "Enter a valid date as YYYY.MM.DD.",
		msgAvailabilityNoSlots:         "No selectable slots for this date.",
		msgAvailabilityCalendar:        "Select a date",
		msgAvailabilitySlots:           "Select time slots for %s\n○ empty  ◐ partial  ● selected",
		msgAvailabilitySummary:         "Selected ranges",
		msgAvailabilityZoneSearch:      "Change time zone",
		msgAvailabilityAddDate:         "Select dates",
		msgAvailabilityTypeDate:        "Enter date",
		msgAvailabilityReview:          "Review ranges",
		msgAvailabilitySubmit:          "Submit",
		msgAvailabilityRemove:          "Remove %d",
		msgAvailabilityEmptySubmit:     "Select at least one slot. Use withdrawal to remove an existing submission.",
		msgAvailabilityNoResults:       "No matching cities. Reply to the search prompt to try again.",
		msgAvailabilityResults:         "Choose a city",
		msgAvailabilitySaved:           "Availability submitted for %s.",
		msgAvailabilityUpdated:         "Availability updated for %s.",
		msgAvailabilityResumeHint:      "/resume: continue editing\n/back: review selection\n/cancel: cancel editing",
		msgAvailabilityNoResume:        "You have no active availability editor.",
		msgAvailabilitySearchAgain:     "Search again",
		msgAvailabilityBack:            "Back",
		msgAvailabilityPast:            "A new selection cannot start in the past.",
		msgAvailabilityUnavailableDate: "This date is unavailable in the selected time zone.",
		msgAvailabilityZoneRequired:    "Choose a time zone first.",
		msgWithdrawAvailability:        "Withdraw availability",
		msgWithdrawPrompt:              "Your time zone and all submitted ranges will be removed.\nWithdraw availability from “%s”?",
		msgConfirmWithdraw:             "Withdraw",
		msgNoAvailability:              "You have no availability to withdraw from this session.",
		msgWithdrawalDone:              "Your availability was withdrawn.",
		msgWithdrawalResult:            "Availability withdrawn from: %s",
		msgUserFallback:                "User",
		msgDeletionDone:                "Session deleted.",
		msgCreateSession:               "Create session",
		msgRenameSession:               "Rename",
		msgDeleteSession:               "Delete",
		msgTitlePrompt:                 "Reply to this message with a title (1–50 characters).",
		msgRenamePrompt:                "Reply with a new title (1–50 characters).\nCurrent title: %s",
		msgTitleInvalid:                "Enter a nonempty title of at most 50 characters.",
		msgDeletePrompt:                "Deletion cannot be undone.\nDelete “%s”?",
		msgConfirmDelete:               "Delete permanently",
		msgCancelFlow:                  "Cancel",
		msgReplacePrompt:               "You already have an active input. Discard it and start the new action?",
		msgReplaceYes:                  "Discard and continue",
		msgReplaceNo:                   "Keep current input",
		msgFlowUnavailable:             "This input is unavailable or has expired.",
		msgFlowKept:                    "Your existing input is still active.",
		msgSessionCreated:              "Session created: %s",
		msgSessionRenamed:              "Session renamed: %s",
		msgSessionDeleted:              "Session deleted: %s",
		msgSessionConflict:             "An open session already exists.",
		msgSessionClosed:               "This session is no longer open.",
		msgSettingsSavedRefreshFailed:  "Settings updated, but this screen could not be refreshed.",
		msgMenuSession:                 "\n%s\nSubmissions: %d",
		msgSessionSummary:              "%s\nStatus: %s\nSubmissions: %d",
		msgGroupNotReady:               "This group is not ready yet. Please try again later.",
		msgBotAdminRequired:            "A group administrator must grant the bot administrator access.",
		msgIdentityUnavailable:         "Your Telegram user identity could not be verified.",
		msgMembershipRequired:          "You must be a current group member to use this action.",
		msgAdminRequired:               "Only group administrators can change this setting.",
		msgAccessUnavailable:           "Unable to verify access. Please try again.",
		msgNoActiveInput:               "You have no active input.",
		msgInputCancelled:              "Your input was cancelled.",
		msgWelcome:                     "Welcome to SyncUp!\n\n",
		msgActionUnavailable:           "This action is unavailable.",
		msgSessionUnavailable:          "This session is unavailable.",
		msgActionFailed:                "Unable to complete this action. Please try again.",
		msgMenuTitle:                   "SyncUp — Main menu",
		msgNoOpenSession:               "\nNo open session.",
		msgCurrentSession:              "Current session",
		msgViewSessions:                "View sessions",
		msgStatusOpen:                  "Open",
		msgStatusConfirmed:             "Confirmed",
		msgSessionsTitle:               "Sessions",
		msgNoSessions:                  "\nNo sessions yet.",
		msgPrevious:                    "Previous",
		msgNext:                        "Next",
		msgMainMenu:                    "Main menu",
		msgConfirmedTime:               "Confirmed time",
		msgBackToSessions:              "Back to sessions",
		msgDepartureNotice:             "A departing member's availability was removed.",
		msgGroupWelcome:                "Thanks for adding SyncUp. A group administrator must make the bot an administrator. Use the button if available and select this group, or open the group settings and add the bot under Administrators. Then use /menu.",
		msgGroupRecovering:             "Administrator access is enabled. SyncUp is preparing the group; try /menu shortly.",
		msgAdminSetup:                  "Set up administrator access",
		msgPrivateGuidance:             "Add SyncUp to a Telegram group and use /menu there to view sessions.",
		msgLanguageTitle:               "Group language",
		msgNotificationsTitle:          "Group notifications",
		msgCurrentSetting:              "Current: %s",
		msgLanguageButton:              "Language",
		msgNotificationsButton:         "Notifications",
		msgNotificationDefault:         "Default",
		msgNotificationSilent:          "Silent",
		msgNotificationOff:             "Off",
		msgSettingsSaved:               "Settings updated.",
	},
	LanguageKorean: {
		msgInvalidInput:                "입력이 올바르지 않습니다. 확인한 후 다시 시도하세요.",
		msgConfirmStart:                "세션 확정",
		msgConfirmRanges:               "공통 가능 시간 선택 — %s",
		msgConfirmChooseRange:          "이 시간 선택",
		msgConfirmChooseWhole:          "전체 시간 선택",
		msgConfirmChoosePart:           "일부 시간 선택",
		msgConfirmChooseStart:          "시작 시간 선택",
		msgConfirmChooseEnd:            "종료 시간 선택",
		msgConfirmReview:               "세션 확정 — %s",
		msgConfirmWarning:              "확정은 되돌릴 수 없으며 이후 세션을 수정할 수 없습니다.",
		msgConfirmApprove:              "세션 확정",
		msgConfirmOutdated:             "가능 시간이 변경되었거나 시작 시간이 지났습니다. 공통 가능 시간을 다시 확인하고 미래의 시작 시간을 선택하세요.",
		msgConfirmCompleted:            "세션 확정: %s",
		msgConfirmCompletedShort:       "세션이 확정되었습니다.",
		msgConfirmResume:               "/resume: 이어서 진행하기\n/back: 시간 범위 다시 선택\n/cancel: 확정 진행 취소",
		msgConfirmCancel:               "확정 진행 취소",
		msgConfirmCancelled:            "확정 진행을 취소했습니다. 이 동작으로 세션을 확정하지 않았습니다.",
		msgViewSubmissions:             "제출된 가능 시간",
		msgViewCommon:                  "공통 가능 시간",
		msgSubmissionsTitle:            "제출된 가능 시간 — %s",
		msgNoSubmissions:               "제출된 가능 시간이 없습니다.",
		msgNoFutureSubmission:          "제출했지만 현재 또는 미래의 가능 시간이 없습니다.",
		msgCommonTitle:                 "공통 가능 시간 — %s",
		msgCommonCount:                 "포함된 제출: %d",
		msgNoCommon:                    "현재 또는 미래의 공통 가능 시간이 없습니다.",
		msgNoQualifyingCommon:          "현재 또는 미래의 공통 가능 시간 중 30분 이상인 구간이 없습니다.",
		msgCommonDuration:              "기간: %s",
		msgBackToDetail:                "세션으로 돌아가기",
		msgAvailabilityWeekdays:        "월 화 수 목 금 토 일",
		msgAvailabilitySavedShort:      "가능 시간을 제출했습니다.",
		msgAvailabilityUpdatedShort:    "가능 시간을 수정했습니다.",
		msgEditAvailability:            "가능 시간 제출 / 수정",
		msgAvailabilityZone:            "시간대: %s",
		msgAvailabilityEmpty:           "선택한 시간이 없습니다.",
		msgAvailabilitySearch:          "도시 이름을 답장하세요. 예: 서울, 토론토, 런던\n도시 데이터: GeoNames (수정됨), CC BY 4.0: https://www.geonames.org/ • https://creativecommons.org/licenses/by/4.0/",
		msgAvailabilityDatePrompt:      "날짜를 YYYY.MM.DD 형식으로 답장하세요.",
		msgAvailabilityDateInvalid:     "올바른 날짜를 YYYY.MM.DD 형식으로 입력하세요.",
		msgAvailabilityNoSlots:         "이 날짜에 선택할 수 있는 시간이 없습니다.",
		msgAvailabilityCalendar:        "날짜 선택",
		msgAvailabilitySlots:           "%s 시간 선택\n○ 미선택  ◐ 일부 선택  ● 선택됨",
		msgAvailabilitySummary:         "선택한 시간",
		msgAvailabilityZoneSearch:      "시간대 변경",
		msgAvailabilityAddDate:         "날짜 선택",
		msgAvailabilityTypeDate:        "날짜 입력",
		msgAvailabilityReview:          "선택 시간 확인",
		msgAvailabilitySubmit:          "제출",
		msgAvailabilityRemove:          "%d번 삭제",
		msgAvailabilityEmptySubmit:     "최소 한 시간대를 선택하세요. 기존 제출을 없애려면 철회를 사용하세요.",
		msgAvailabilityNoResults:       "일치하는 도시가 없습니다. 검색 메시지에 다시 답장하세요.",
		msgAvailabilityResults:         "도시 선택",
		msgAvailabilitySaved:           "%s 가능 시간을 제출했습니다.",
		msgAvailabilityUpdated:         "%s 가능 시간을 수정했습니다.",
		msgAvailabilityResumeHint:      "/resume: 이어서 입력하기\n/back: 선택 내용 확인\n/cancel: 편집 취소",
		msgAvailabilityNoResume:        "진행 중인 가능 시간 편집이 없습니다.",
		msgAvailabilitySearchAgain:     "다시 검색",
		msgAvailabilityBack:            "뒤로",
		msgAvailabilityPast:            "과거에 시작하는 시간은 새로 선택할 수 없습니다.",
		msgAvailabilityUnavailableDate: "선택한 시간대에서 사용할 수 없는 날짜입니다.",
		msgAvailabilityZoneRequired:    "먼저 시간대를 선택하세요.",
		msgWithdrawAvailability:        "가능 시간 철회",
		msgWithdrawPrompt:              "시간대와 제출한 모든 시간이 삭제됩니다.\n“%s”의 가능 시간을 철회할까요?",
		msgConfirmWithdraw:             "철회",
		msgNoAvailability:              "이 세션에서 철회할 가능 시간이 없습니다.",
		msgWithdrawalDone:              "가능 시간을 철회했습니다.",
		msgWithdrawalResult:            "가능 시간 철회: %s",
		msgUserFallback:                "사용자",
		msgDeletionDone:                "세션이 삭제되었습니다.",
		msgCreateSession:               "세션 만들기",
		msgRenameSession:               "이름 변경",
		msgDeleteSession:               "삭제",
		msgTitlePrompt:                 "세션 제목을 입력하세요.",
		msgRenamePrompt:                "새 제목을 답장하세요 (1–50자).\n현재 제목: %s",
		msgTitleInvalid:                "공백이 아닌 50자 이하의 제목을 입력하세요.",
		msgDeletePrompt:                "삭제는 되돌릴 수 없습니다.\n“%s” 세션을 삭제할까요?",
		msgConfirmDelete:               "영구 삭제",
		msgCancelFlow:                  "취소",
		msgReplacePrompt:               "이미 진행 중인 입력이 있습니다. 버리고 새 작업을 시작할까요?",
		msgReplaceYes:                  "버리고 계속",
		msgReplaceNo:                   "기존 입력 유지",
		msgFlowUnavailable:             "입력을 사용할 수 없거나 만료되었습니다.",
		msgFlowKept:                    "기존 입력을 계속할 수 있습니다.",
		msgSessionCreated:              "세션 생성: %s",
		msgSessionRenamed:              "세션 이름 변경: %s",
		msgSessionDeleted:              "세션 삭제: %s",
		msgSessionConflict:             "이미 열린 세션이 있습니다.",
		msgSessionClosed:               "이 세션은 더 이상 열려 있지 않습니다.",
		msgSettingsSavedRefreshFailed:  "설정은 변경되었지만 화면을 새로 고칠 수 없습니다.",
		msgMenuSession:                 "\n%s\n제출: %d",
		msgSessionSummary:              "%s\n상태: %s\n제출: %d",
		msgGroupNotReady:               "그룹을 준비 중입니다. 잠시 후 다시 시도해 주세요.",
		msgBotAdminRequired:            "그룹 관리자가 봇에 관리자 권한을 부여해야 합니다.",
		msgIdentityUnavailable:         "텔레그램 사용자 신원을 확인할 수 없습니다.",
		msgMembershipRequired:          "현재 그룹 멤버만 사용할 수 있습니다.",
		msgAdminRequired:               "그룹 관리자만 설정을 변경할 수 있습니다.",
		msgAccessUnavailable:           "접근 권한을 확인할 수 없습니다. 다시 시도해 주세요.",
		msgNoActiveInput:               "진행 중인 입력이 없습니다.",
		msgInputCancelled:              "입력을 취소했습니다.",
		msgWelcome:                     "SyncUp에 오신 것을 환영합니다!\n\n",
		msgActionUnavailable:           "이 동작을 사용할 수 없습니다.",
		msgSessionUnavailable:          "이 세션을 사용할 수 없습니다.",
		msgActionFailed:                "요청을 처리할 수 없습니다. 다시 시도해 주세요.",
		msgMenuTitle:                   "SyncUp — 메인 메뉴",
		msgNoOpenSession:               "\n열린 세션이 없습니다.",
		msgCurrentSession:              "현재 세션",
		msgViewSessions:                "세션 목록",
		msgStatusOpen:                  "열림",
		msgStatusConfirmed:             "확정",
		msgSessionsTitle:               "세션 목록",
		msgNoSessions:                  "\n세션이 없습니다.",
		msgPrevious:                    "이전",
		msgNext:                        "다음",
		msgMainMenu:                    "메인 메뉴",
		msgConfirmedTime:               "확정 시간",
		msgBackToSessions:              "세션 목록으로",
		msgDepartureNotice:             "그룹을 떠난 멤버의 가능 시간이 삭제되었습니다.",
		msgGroupWelcome:                "SyncUp을 추가해 주셔서 감사합니다. 그룹 관리자가 봇에 관리자 권한을 부여해야 합니다. 버튼이 있으면 눌러 이 그룹을 선택하거나 그룹 설정의 관리자 목록에 봇을 추가하세요. 완료 후 /menu를 입력하세요.",
		msgGroupRecovering:             "관리자 권한이 설정되었습니다. 그룹을 준비 중이니 잠시 후 /menu를 입력하세요.",
		msgAdminSetup:                  "관리자 권한 설정",
		msgPrivateGuidance:             "SyncUp을 텔레그램 그룹에 추가한 다음 그룹에서 /menu로 세션을 확인하세요.",
		msgLanguageTitle:               "그룹 언어",
		msgNotificationsTitle:          "그룹 알림",
		msgCurrentSetting:              "현재 설정: %s",
		msgLanguageButton:              "언어",
		msgNotificationsButton:         "알림",
		msgNotificationDefault:         "기본",
		msgNotificationSilent:          "무음",
		msgNotificationOff:             "끄기",
		msgSettingsSaved:               "설정이 변경되었습니다.",
	},
}

func message(language Language, key messageKey, values ...any) string {
	translations, exists := messageResources[language]
	if !exists {
		if language.IsSupported() {
			slog.Error("missing language resources", "language", language)
		}

		translations = messageResources[LanguageEnglish]
	}

	text, exists := translations[key]
	if !exists {
		if language.IsSupported() && language != LanguageEnglish {
			slog.Error("missing translation", "language", language, "key", key)
		}

		text, exists = messageResources[LanguageEnglish][key]
		if !exists {
			slog.Error("missing default translation", "key", key)
			return fmt.Sprintf("[missing translation: %s]", key)
		}
	}

	if len(values) == 0 {
		return text
	}

	return fmt.Sprintf(text, values...)
}
