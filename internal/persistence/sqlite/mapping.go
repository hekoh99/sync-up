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

type availabilitySubmissionModel struct {
	SessionID string `gorm:"primaryKey"`
	UserID    string `gorm:"primaryKey"`
	TimeZone  string
}

func (availabilitySubmissionModel) TableName() string {
	return "availability_submissions"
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

func insertSubmissions(tx *gorm.DB, session *scheduling.Session) error {
	submissions := session.Submissions()
	rows := make([]availabilitySubmissionModel, 0, len(submissions))
	var ranges []availabilityRangeModel

	for _, submission := range submissions {
		row, entries := submissionRecords(session.ID(), submission)
		rows = append(rows, row)
		ranges = append(ranges, entries...)
	}

	return insertSubmissionRecords(tx, rows, ranges)
}

func submissionRecords(sessionID string, submission scheduling.AvailabilitySubmission) (availabilitySubmissionModel, []availabilityRangeModel) {
	availability := submission.Availability()
	row := availabilitySubmissionModel{
		SessionID: sessionID,
		UserID:    submission.UserID(),
		TimeZone:  submission.TimeZone(),
	}

	ranges := availability.Ranges()
	entries := make([]availabilityRangeModel, 0, len(ranges))

	for _, r := range ranges {
		entries = append(entries, availabilityRangeModel{
			SessionID: sessionID,
			UserID:    submission.UserID(),
			Start:     r.Start().UTC(),
			End:       r.End().UTC(),
		})
	}

	return row, entries
}

func insertSubmissionRecords(tx *gorm.DB, submissions []availabilitySubmissionModel, ranges []availabilityRangeModel) error {
	if len(submissions) > 0 {
		if err := tx.CreateInBatches(&submissions, insertBatchSize).Error; err != nil {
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
		var submissionRows []availabilitySubmissionModel
		var ranges []availabilityRangeModel

		if err := tx.Where("id IN ?", batch).Find(&rows).Error; err != nil {
			return nil, err
		}

		if err := tx.Where("session_id IN ?", batch).Order("user_id").Find(&submissionRows).Error; err != nil {
			return nil, err
		}

		if err := tx.Where("session_id IN ?", batch).Order("user_id, start").Find(&ranges).Error; err != nil {
			return nil, err
		}

		submissionsBySession := make(map[string][]availabilitySubmissionModel)
		rangesBySession := make(map[string][]availabilityRangeModel)

		for _, submission := range submissionRows {
			submissionsBySession[submission.SessionID] = append(submissionsBySession[submission.SessionID], submission)
		}

		for _, entry := range ranges {
			rangesBySession[entry.SessionID] = append(rangesBySession[entry.SessionID], entry)
		}

		for _, row := range rows {
			session, err := reconstituteSession(row, submissionsBySession[row.ID], rangesBySession[row.ID])
			if err != nil {
				return nil, err
			}

			result = append(result, session)
		}
	}

	return result, nil
}

func reconstituteSession(row sessionModel, submissionRows []availabilitySubmissionModel, rangeRows []availabilityRangeModel) (*scheduling.Session, error) {
	rangesByUser := make(map[string][]scheduling.TimeRange, len(submissionRows))
	for _, submission := range submissionRows {
		rangesByUser[submission.UserID] = nil
	}

	for _, entry := range rangeRows {
		if _, ok := rangesByUser[entry.UserID]; !ok {
			return nil, fmt.Errorf("availability range has no submission")
		}

		r, err := scheduling.NewTimeRange(entry.Start, entry.End)
		if err != nil {
			return nil, err
		}
		rangesByUser[entry.UserID] = append(rangesByUser[entry.UserID], r)
	}

	submissions := make([]scheduling.AvailabilitySubmission, 0, len(submissionRows))
	for _, submission := range submissionRows {
		availability, err := scheduling.NewAvailability(rangesByUser[submission.UserID])
		if err != nil {
			return nil, err
		}

		restored, err := scheduling.ReconstituteAvailabilitySubmission(scheduling.AvailabilitySubmissionState{
			UserID:       submission.UserID,
			TimeZone:     submission.TimeZone,
			Availability: availability,
		})
		if err != nil {
			return nil, err
		}
		submissions = append(submissions, restored)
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
		ID:          row.ID,
		GroupID:     row.GroupID,
		CreatorID:   row.CreatorID,
		Title:       row.Title,
		Status:      scheduling.SessionStatus(row.Status),
		Submissions: submissions,
		Confirmed:   confirmed,
	})
}
