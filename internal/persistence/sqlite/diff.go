package sqlite

import (
	"time"

	"github.com/hekoh99/sync-up/internal/scheduling"
	"gorm.io/gorm"
)

type aggregateRecords struct {
	session      sessionModel
	participants map[string]participantModel
	ranges       map[string][]availabilityRangeModel
}

func captureRecords(session *scheduling.Session) aggregateRecords {
	records := aggregateRecords{
		session:      sessionRecord(session),
		participants: make(map[string]participantModel),
		ranges:       make(map[string][]availabilityRangeModel),
	}

	for _, participant := range session.Participants() {
		row, entries := participantRecords(session.ID(), participant)
		records.participants[row.UserID] = row
		records.ranges[row.UserID] = entries
	}

	return records
}

func sameInstant(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}

	return a.Equal(*b)
}

func sameRanges(a, b []availabilityRangeModel) bool {
	if len(a) != len(b) {
		return false
	}

	for i := range a {
		if !a[i].Start.Equal(b[i].Start) || !a[i].End.Equal(b[i].End) {
			return false
		}
	}

	return true
}

func saveChanges(tx *gorm.DB, original aggregateRecords, updated *scheduling.Session) error {
	current := captureRecords(updated)
	before := original.session
	after := current.session

	var sessionColumns []string

	if before.CreatorID != after.CreatorID {
		sessionColumns = append(sessionColumns, "creator_id")
	}

	if before.Title != after.Title {
		sessionColumns = append(sessionColumns, "title")
	}

	if before.Status != after.Status {
		sessionColumns = append(sessionColumns, "status")
	}

	if !sameInstant(before.ConfirmedStart, after.ConfirmedStart) {
		sessionColumns = append(sessionColumns, "confirmed_start")
	}

	if !sameInstant(before.ConfirmedEnd, after.ConfirmedEnd) {
		sessionColumns = append(sessionColumns, "confirmed_end")
	}

	if len(sessionColumns) > 0 {
		if err := updateSession(tx, updated, sessionColumns); err != nil {
			return err
		}
	}

	for id := range original.participants {
		if _, exists := current.participants[id]; !exists {
			if err := tx.Where("session_id = ? AND user_id = ?", after.ID, id).Delete(&participantModel{}).Error; err != nil {
				return err
			}
		}
	}

	var addedParticipants []participantModel
	var addedRanges []availabilityRangeModel

	for id, row := range current.participants {
		previous, existed := original.participants[id]
		if !existed {
			addedParticipants = append(addedParticipants, row)

			for _, entry := range current.ranges[id] {
				addedRanges = append(addedRanges, entry)
			}

			continue
		}

		var columns []string

		if previous.TimeZone != row.TimeZone {
			columns = append(columns, "time_zone")
		}

		if previous.Submitted != row.Submitted {
			columns = append(columns, "submitted")
		}

		if len(columns) > 0 {
			if err := tx.Model(&participantModel{}).Where("session_id = ? AND user_id = ?", after.ID, id).
				Select(columns).Updates(&row).Error; err != nil {
				return err
			}
		}

		if !sameRanges(original.ranges[id], current.ranges[id]) {
			if err := tx.Where("session_id = ? AND user_id = ?", after.ID, id).
				Delete(&availabilityRangeModel{}).Error; err != nil {
				return err
			}

			addedRanges = append(addedRanges, current.ranges[id]...)
		}

	}

	return insertParticipantRecords(tx, addedParticipants, addedRanges)
}
