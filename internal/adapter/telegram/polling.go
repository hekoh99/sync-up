package telegram

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"time"

	"github.com/go-telegram/bot/models"
)

type pollingError struct {
	status     int
	retryAfter time.Duration
}

func (err *pollingError) Error() string {
	return fmt.Sprintf("telegram getUpdates failed (status %d)", err.status)
}

type updatePoller struct {
	client   *http.Client
	endpoint string
}

func (poller *updatePoller) getUpdates(ctx context.Context, offset int64) ([]json.RawMessage, error) {
	payload := struct {
		Offset         int64    `json:"offset"`
		Timeout        int      `json:"timeout"`
		AllowedUpdates []string `json:"allowed_updates"`
	}{
		Offset:  offset,
		Timeout: 25,
		AllowedUpdates: []string{
			models.AllowedUpdateMessage,
			models.AllowedUpdateCallbackQuery,
			models.AllowedUpdateChatMember,
			models.AllowedUpdateMyChatMember,
		},
	}

	body, err := json.Marshal(payload)
	if err != nil {
		return nil, errors.New("encode telegram polling request")
	}

	request, err := http.NewRequestWithContext(ctx, http.MethodPost, poller.endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, errors.New("construct telegram polling request")
	}
	request.Header.Set("Content-Type", "application/json")

	response, err := poller.client.Do(request)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}

		var networkError net.Error
		if errors.As(err, &networkError) && networkError.Timeout() {
			return nil, fmt.Errorf("telegram polling timed out: %w", context.DeadlineExceeded)
		}

		// Transport errors can contain the token-bearing URL.
		return nil, errPollingTransport
	}
	defer response.Body.Close()

	var result struct {
		OK         bool `json:"ok"`
		ErrorCode  int  `json:"error_code"`
		Parameters struct {
			RetryAfter int `json:"retry_after"`
		} `json:"parameters"`
		Updates []json.RawMessage `json:"result"`
	}

	decoder := json.NewDecoder(response.Body)
	if err := decoder.Decode(&result); err != nil {
		if response.StatusCode >= 400 {
			return nil, &pollingError{status: response.StatusCode}
		}
		return nil, errors.New("decode telegram polling response")
	}

	if !result.OK || response.StatusCode < 200 || response.StatusCode >= 300 {
		status := result.ErrorCode
		if status == 0 {
			status = response.StatusCode
		}
		return nil, &pollingError{status: status, retryAfter: time.Duration(result.Parameters.RetryAfter) * time.Second}
	}

	return result.Updates, nil
}
