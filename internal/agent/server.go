package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"spell/internal/config"
)

// maxServerResponseBytes bounds the cast proxy response body. Anything larger
// is rejected before decoding.
const maxServerResponseBytes = 1 << 20

// ServerClient calls a server-hosted cast proxy (POST <ServerURL>/v1/cast).
// It implements Completer for cast mode "server" and ModelNamer so the model
// reported by the server is recorded in the cast result. The proxy owns the
// provider credentials; this client only carries the optional spellweb token.
type ServerClient struct {
	baseURL string
	token   string
	timeout time.Duration
	http    *http.Client

	mu    sync.Mutex
	model string
}

// NewServerClient creates a cast proxy client from resolved configuration.
// baseURL is the server base URL without a trailing slash, token is the
// optional bearer token (an empty token sends no Authorization header), and
// timeout bounds each request; values below one second use
// config.DefaultTimeout.
func NewServerClient(baseURL, token string, timeout time.Duration) *ServerClient {
	return NewServerClientWithHTTP(baseURL, token, timeout, nil)
}

// NewServerClientWithHTTP creates a cast proxy client with a custom HTTP
// client. It is used by tests to point at a local server; a nil hc is replaced
// with a client bounded by timeout.
func NewServerClientWithHTTP(baseURL, token string, timeout time.Duration, hc *http.Client) *ServerClient {
	if timeout <= 0 {
		timeout = config.DefaultTimeout
	}
	if hc == nil {
		hc = &http.Client{Timeout: timeout}
	}
	return &ServerClient{
		baseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		token:   strings.TrimSpace(token),
		timeout: timeout,
		http:    hc,
	}
}

// ModelName returns the model reported by the most recent successful cast
// proxy response, or an empty string before the first response. It satisfies
// ModelNamer.
func (c *ServerClient) ModelName() string {
	if c == nil {
		return ""
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.model
}

// serverCastRequest is the JSON body sent to POST /v1/cast.
type serverCastRequest struct {
	Goal     string    `json:"goal"`
	Messages []Message `json:"messages"`
}

// serverCastResponse is the JSON body returned by POST /v1/cast.
type serverCastResponse struct {
	Content string `json:"content"`
	Model   string `json:"model"`
}

// Complete sends the chat messages to the cast proxy and returns the
// assistant content. The goal field is extracted from the user message built
// by the agent ("Goal: ..."). The request is bounded by the configured timeout
// and by ctx. Token values are never included in returned errors.
func (c *ServerClient) Complete(ctx context.Context, messages []Message) (string, error) {
	if c == nil || c.http == nil {
		return "", errors.New("agent: nil server client")
	}
	if len(messages) == 0 {
		return "", errors.New("agent: no messages")
	}
	return c.CompleteGoal(ctx, goalFromMessages(messages), messages)
}

// CompleteGoal sends goal and messages to the cast proxy and returns the
// assistant content. It satisfies GoalCompleter so the agent can pass the
// trimmed goal verbatim.
func (c *ServerClient) CompleteGoal(ctx context.Context, goal string, messages []Message) (string, error) {
	if c == nil || c.http == nil {
		return "", errors.New("agent: nil server client")
	}
	if len(messages) == 0 {
		return "", errors.New("agent: no messages")
	}
	if c.baseURL == "" {
		return "", errors.New("cast server URL is empty")
	}
	payload, err := json.Marshal(serverCastRequest{Goal: goal, Messages: messages})
	if err != nil {
		return "", fmt.Errorf("encode cast server request: %w", err)
	}
	timeout := c.timeout
	if timeout <= 0 {
		timeout = config.DefaultTimeout
	}
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	endpoint := c.baseURL + "/v1/cast"
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return "", fmt.Errorf("build cast server request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "spell-cast/1")
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}

	resp, err := c.http.Do(req)
	if err != nil {
		if errors.Is(reqCtx.Err(), context.DeadlineExceeded) {
			return "", fmt.Errorf("cast server request timed out after %s", timeout)
		}
		return "", fmt.Errorf("cast server request failed: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxServerResponseBytes+1))
	if err != nil {
		return "", fmt.Errorf("read cast server response: %w", err)
	}
	if len(body) > maxServerResponseBytes {
		return "", errors.New("cast server response is too large")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", castServerStatusError(resp.StatusCode, body, c.token)
	}
	var parsed serverCastResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		return "", fmt.Errorf("decode cast server response: %w", err)
	}
	content := strings.TrimSpace(parsed.Content)
	if content == "" {
		return "", errors.New("cast server returned an empty response")
	}
	c.mu.Lock()
	c.model = strings.TrimSpace(parsed.Model)
	c.mu.Unlock()
	return content, nil
}

// goalFromMessages extracts the goal from the last user message. The agent
// prompt starts with "Goal: <goal>" on its first line.
func goalFromMessages(messages []Message) string {
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i].Role != "user" {
			continue
		}
		return extractGoal(messages[i].Content)
	}
	return ""
}

// extractGoal returns the text after a leading "Goal: " line in content.
func extractGoal(content string) string {
	content = strings.TrimSpace(content)
	line := content
	if i := strings.IndexByte(content, '\n'); i >= 0 {
		line = content[:i]
	}
	line = strings.TrimSpace(line)
	if len(line) >= len("Goal:") && strings.EqualFold(line[:len("Goal:")], "Goal:") {
		return strings.TrimSpace(line[len("Goal:"):])
	}
	return ""
}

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
