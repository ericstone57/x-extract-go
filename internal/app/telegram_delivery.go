package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
)

func botFileLookupNotice(err error) string {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return "File storage did not respond in time. Reconnect the Eagle drive or network share, then Check available files again. Your file records are retained."
	}
	return "Original files are not accessible right now. Check that Eagle is open with the correct library and its drive is connected. Your file records are retained."
}

type botDeliveryError struct {
	Reason  string
	Certain bool // Telegram rejected the request, or no request was sent.
}

func (e *botDeliveryError) Error() string { return e.Reason }

func botDeliveryNotice(sent int, err error) string {
	var failure *botDeliveryError
	if errors.As(err, &failure) {
		if failure.Certain {
			return fmt.Sprintf("Sent %d files. %s", sent, failure.Reason)
		}
		return fmt.Sprintf("Confirmed %d files sent. %s Check received files before retrying; delivery of the last file is uncertain.", sent, failure.Reason)
	}
	return fmt.Sprintf("Confirmed %d files sent. Delivery could not be confirmed. Check received files before retrying.", sent)
}

func parseTelegramDeliveryResponse(resp *http.Response) error {
	var response struct {
		OK          bool   `json:"ok"`
		Code        int    `json:"error_code"`
		Description string `json:"description"`
		Parameters  struct {
			RetryAfter int `json:"retry_after"`
		} `json:"parameters"`
	}
	err := json.NewDecoder(io.LimitReader(resp.Body, 8192)).Decode(&response)
	if err == nil && response.OK && resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}
	code := response.Code
	if code == 0 {
		code = resp.StatusCode
	}
	failure := &botDeliveryError{Reason: "Telegram returned an unreadable response."}
	if err != nil && resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return failure
	}
	failure.Certain = code >= 400 && code < 500
	// Interpret known API errors; never echo arbitrary non-JSON proxy bodies.
	description := strings.ToLower(response.Description)
	switch {
	case code == 413 || strings.Contains(description, "file is too big") || strings.Contains(description, "request entity too large"):
		failure.Reason = "Telegram rejected the file because it is too large. Open the original in Eagle."
	case code == 429:
		failure.Reason = fmt.Sprintf("Telegram is rate limiting uploads. Wait %d seconds before trying again.", response.Parameters.RetryAfter)
	case code == 403:
		failure.Reason = "Telegram refused this upload. Check that the bot can send documents in this chat."
	case code == 401:
		failure.Reason = "Telegram rejected the bot credentials. The bot configuration needs attention."
	case strings.Contains(description, "reply message not found"):
		failure.Reason = "Telegram could not find the message being replied to. Open /tasks and try again."
	case strings.Contains(description, "file must be non-empty") || strings.Contains(description, "file is empty"):
		failure.Reason = "Telegram received an empty file. Check that the Eagle original is readable."
	case strings.Contains(description, "chat not found"):
		failure.Reason = "Telegram could not find this chat. Open the bot and send /start."
	default:
		failure.Reason = fmt.Sprintf("Telegram rejected the upload (error %d).", code)
		if response.Description != "" {
			failure.Reason += " " + truncateText(strings.Join(strings.Fields(response.Description), " "), 180)
		}
	}
	return failure
}
