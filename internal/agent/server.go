package agent

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
)

// maxServerResponseBytes bounds the cast proxy response body.
const maxServerResponseBytes = 1 << 20

// castServerStatusError maps a non-2xx cast proxy response to an error. The
// token is redacted from any server detail included in the message.
func castServerStatusError(status int, body []byte, token string) error {
	detail := sanitizeSecret(castServerErrorDetail(body), token)
	withDetail := func(base string) error {
		if detail != "" {
			return fmt.Errorf("%s: %s", base, detail)
		}
		return errors.New(base)
	}
	switch status {
	case http.StatusUnauthorized:
		return withDetail("cast server rejected the token")
	case http.StatusForbidden:
		return withDetail("cast server refused the request")
	case http.StatusTooManyRequests:
		return withDetail("cast server rate limited the request")
	default:
		return withDetail(fmt.Sprintf("cast server returned HTTP %d", status))
	}
}

// castServerErrorDetail extracts a short error message from a cast proxy error
// body. It accepts {"error": "message"}, {"error": {"message": "..."}}, and
// {"message": "..."}; anything else yields an empty string.
func castServerErrorDetail(body []byte) string {
	var parsed struct {
		Error   json.RawMessage `json:"error"`
		Message string          `json:"message"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return ""
	}
	detail := ""
	if len(parsed.Error) > 0 {
		var text string
		if err := json.Unmarshal(parsed.Error, &text); err == nil {
			detail = text
		} else {
			var obj struct {
				Message string `json:"message"`
			}
			if err := json.Unmarshal(parsed.Error, &obj); err == nil {
				detail = obj.Message
			}
		}
	}
	if detail == "" {
		detail = parsed.Message
	}
	return truncateText(strings.TrimSpace(detail), 300)
}

// sanitizeSecret replaces any occurrence of secret in msg with "[redacted]".
func sanitizeSecret(msg, secret string) string {
	if secret == "" || msg == "" {
		return msg
	}
	return strings.ReplaceAll(msg, secret, "[redacted]")
}
