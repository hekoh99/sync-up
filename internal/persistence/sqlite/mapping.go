package sqlite

import (
	"fmt"
	"time"

	"github.com/hekoh99/sync-up/internal/scheduling"
	"gorm.io/gorm"
)

type sessionModel struct {
	ID             string `gorm:"primaryKey"`
	GroupID        string
	CreatorID      string
	Title          string
	Status         string
	ConfirmedStart *time.Time
	ConfirmedEnd   *time.Time
}

func (sessionModel) TableName() string {
	return "sessions"
}

type participantModel struct {
	SessionID string `gorm:"primaryKey"`
	UserID    string `gorm:"primaryKey"`
	TimeZone  string
	Submitted bool
}

func (participantModel) TableName() string {
	return "participants"
}

type availabilityRangeModel struct {
	SessionID string    `gorm:"primaryKey"`
	UserID    string    `gorm:"primaryKey"`
	Start     time.Time `gorm:"primaryKey"`
	End       time.Time
}

func (availabilityRangeModel) TableName() string {
	return "availability_ranges"
}

type participantRow struct {
	id        string
	zone      string
	submitted bool
	ranges    []scheduling.TimeRange
}

func sessionRecord(session *scheduling.Session) sessionModel {
	row := sessionModel{
		ID:        session.ID(),
		GroupID:   session.GroupID(),
		CreatorID: session.CreatorID(),
		Title:     session.Title(),
		Status:    string(session.Status()),
	}

	if confirmed, ok := session.ConfirmedTime(); ok {
		start := confirmed.Start().UTC()
		end := confirmed.End().UTC()

		row.ConfirmedStart = &start
		row.ConfirmedEnd = &end
	}

	return row
}

func insertSession(tx *gorm.DB, session *scheduling.Session) error {
	row := sessionRecord(session)

	return tx.Create(&row).Error
}

func updateSession(tx *gorm.DB, session *scheduling.Session, columns []string) error {
	row := sessionRecord(session)

	return tx.Model(&sessionModel{}).Where("id = ?", row.ID).Select(columns).Updates(&row).Error
}

func insertParticipants(tx *gorm.DB, session *scheduling.Session) error {
	participants := make([]participantModel, 0, session.ParticipantCount())
	var ranges []availabilityRangeModel

	for _, participant := range session.Participants() {
		row, entries := participantRecords(session.ID(), participant)
		participants = append(participants, row)
		ranges = append(ranges, entries...)
	}

	return insertParticipantRecords(tx, participants, ranges)
}

func participantRecords(sessionID string, participant scheduling.Participant) (participantModel, []availabilityRangeModel) {
	availability, submitted := participant.Availability()
	row := participantModel{
		SessionID: sessionID,
		UserID:    participant.UserID(),
		TimeZone:  participant.TimeZone(),
		Submitted: submitted,
	}

	ranges := availability.Ranges()
	entries := make([]availabilityRangeModel, 0, len(ranges))

	for _, r := range ranges {
		entries = append(entries, availabilityRangeModel{
			SessionID: sessionID,
			UserID:    participant.UserID(),
			Start:     r.Start().UTC(),
			End:       r.End().UTC(),
		})
	}

	return row, entries
}

func insertParticipantRecords(tx *gorm.DB, participants []participantModel, ranges []availabilityRangeModel) error {
	if len(participants) > 0 {
		if err := tx.CreateInBatches(&participants, insertBatchSize).Error; err != nil {
			return err
		}
	}

	if len(ranges) > 0 {
		if err := tx.CreateInBatches(&ranges, insertBatchSize).Error; err != nil {
			return err
		}
	}

	return nil
}

// loadSession reconstructs an aggregate from one transaction snapshot.
func loadSession(tx *gorm.DB, id string) (*scheduling.Session, error) {
	sessions, err := loadSessions(tx, []string{id})
	if err != nil {
		return nil, err
	}

	if len(sessions) != 1 {
		return nil, gorm.ErrRecordNotFound
	}

	return sessions[0], nil
}

const queryBatchSize = 400
const insertBatchSize = 100

// loadSessions retrieves related records in bounded batches within the caller's transaction.
func loadSessions(tx *gorm.DB, ids []string) ([]*scheduling.Session, error) {
	result := make([]*scheduling.Session, 0, len(ids))

	for offset := 0; offset < len(ids); offset += queryBatchSize {
		end := offset + queryBatchSize
		if end > len(ids) {
			end = len(ids)
		}

		batch := ids[offset:end]
		var rows []sessionModel
		var members []participantModel
		var ranges []availabilityRangeModel

		if err := tx.Where("id IN ?", batch).Find(&rows).Error; err != nil {
			return nil, err
		}

		if err := tx.Where("session_id IN ?", batch).Order("user_id").Find(&members).Error; err != nil {
			return nil, err
		}

		if err := tx.Where("session_id IN ?", batch).Order("user_id, start").Find(&ranges).Error; err != nil {
			return nil, err
		}

		membersBySession := make(map[string][]participantModel)
		rangesBySession := make(map[string][]availabilityRangeModel)

		for _, member := range members {
			membersBySession[member.SessionID] = append(membersBySession[member.SessionID], member)
		}

		for _, entry := range ranges {
			rangesBySession[entry.SessionID] = append(rangesBySession[entry.SessionID], entry)
		}

		for _, row := range rows {
			session, err := reconstituteSession(row, membersBySession[row.ID], rangesBySession[row.ID])
			if err != nil {
				return nil, err
			}

			result = append(result, session)
		}
	}

	return result, nil
}

func reconstituteSession(row sessionModel, memberRows []participantModel, rangeRows []availabilityRangeModel) (*scheduling.Session, error) {
	participants := make([]participantRow, 0, len(memberRows))
	indexes := make(map[string]int, len(memberRows))

	for _, member := range memberRows {
		indexes[member.UserID] = len(participants)
		participants = append(participants, participantRow{
			id:        member.UserID,
			zone:      member.TimeZone,
			submitted: member.Submitted,
		})
	}

	for _, entry := range rangeRows {
		index, ok := indexes[entry.UserID]
		if !ok || !participants[index].submitted {
			return nil, fmt.Errorf("availability has no submitted participant")
		}

		r, err := scheduling.NewTimeRange(
			entry.Start,
			entry.End,
		)
		if err != nil {
			return nil, err
		}

		participants[index].ranges = append(participants[index].ranges, r)
	}

	resultParticipants := make([]scheduling.Participant, 0, len(participants))

	for _, participant := range participants {
		availability, err := scheduling.NewAvailability(participant.ranges)
		if err != nil {
			return nil, err
		}

		restored, err := scheduling.ReconstituteParticipant(scheduling.ParticipantState{
			UserID:       participant.id,
			TimeZone:     participant.zone,
			Availability: availability,
			Submitted:    participant.submitted,
		})
		if err != nil {
			return nil, err
		}

		resultParticipants = append(resultParticipants, restored)
	}

	var confirmed *scheduling.TimeRange

	if row.ConfirmedStart != nil && row.ConfirmedEnd != nil {
		r, err := scheduling.NewTimeRange(*row.ConfirmedStart, *row.ConfirmedEnd)
		if err != nil {
			return nil, err
		}

		confirmed = &r
	} else if row.ConfirmedStart != nil || row.ConfirmedEnd != nil {
		return nil, fmt.Errorf("incomplete confirmed time")
	}

	return scheduling.ReconstituteSession(scheduling.SessionState{
		ID:           row.ID,
		GroupID:      row.GroupID,
		CreatorID:    row.CreatorID,
		Title:        row.Title,
		Status:       scheduling.SessionStatus(row.Status),
		Participants: resultParticipants,
		Confirmed:    confirmed,
	})
}
