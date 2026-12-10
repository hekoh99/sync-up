package scheduling

import "time"

type Service struct {
	repository SessionRepository
	now        func() time.Time
	generateID func() string
}

func NewService(
	repository SessionRepository,
	now func() time.Time,
	generateID func() string,
) *Service {
	return &Service{
		repository: repository,
		now:        now,
		generateID: generateID,
	}
}
