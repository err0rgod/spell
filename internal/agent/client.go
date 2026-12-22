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

	"spell/internal/config"
)

// Message is one chat message sent to an OpenAI-compatible endpoint.
type Message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// Completer is the pluggable LLM backend used by the cast agent. Complete
// sends the chat messages and returns the assistant content. Implementations
// must bound network calls by ctx and must not leak credentials in errors.
//
// *Client implements Completer for direct provider access and *ServerClient
// implements it for a server-hosted cast proxy.
type Completer interface {
	Complete(ctx context.Context, messages []Message) (string, error)
}

// ModelNamer is an optional interface implemented by a Completer that can
// report which model it uses. When a Completer implements it, Agent.Propose
// records the name in Result.Model.
type ModelNamer interface {
	ModelName() string
}

// GoalCompleter is an optional interface implemented by a Completer that wants
// the goal passed separately from the rendered prompt. The server cast proxy
// needs the bare goal for its request body. When a Completer implements both
// Completer and GoalCompleter, Agent.Propose calls CompleteGoal.
type GoalCompleter interface {
	CompleteGoal(ctx context.Context, goal string, messages []Message) (string, error)
}

// Client calls an OpenAI-compatible chat completions endpoint. It is the only
// network client in the cast path when using direct mode.
type Client struct {
	provider config.Provider
	http     *http.Client
}

// ModelName returns the configured provider model. It satisfies ModelNamer.
func (c *Client) ModelName() string {
	if c == nil {
		return ""
	}
	return c.provider.Model
}

// NewClient creates a provider client from resolved configuration.
func NewClient(p config.Provider) *Client {
	return &Client{
		provider: p,
		http:     &http.Client{Timeout: p.Timeout()},
	}
}

// NewClientWithHTTP creates a client with a custom HTTP client. It is used by
// tests to point at a local server.
func NewClientWithHTTP(p config.Provider, hc *http.Client) *Client {
	if hc == nil {
		hc = &http.Client{Timeout: p.Timeout()}
	}
	return &Client{provider: p, http: hc}
}

type chatRequest struct {
	Model       string    `json:"model"`
	Messages    []Message `json:"messages"`
	Temperature float64   `json:"temperature"`
	MaxTokens   int       `json:"max_tokens,omitempty"`
}

type chatResponse struct {
	Choices []struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Error *struct {
		Message string `json:"message"`
		Type    string `json:"type"`
	} `json:"error"`
}

const maxResponseBytes = 4 << 20

// Complete sends the messages and returns the assistant content. The request
// is bounded by the provider timeout and by ctx. Credentials are never
// included in returned errors.
func (c *Client) Complete(ctx context.Context, messages []Message) (string, error) {
	if c == nil || c.http == nil {
		return "", errors.New("agent: nil client")
	}
	if len(messages) == 0 {
		return "", errors.New("agent: no messages")
	}
	reqBody := chatRequest{
		Model:       c.provider.Model,
		Messages:    messages,
		Temperature: c.provider.Temperature,
		MaxTokens:   c.provider.MaxTokens,
	}
	payload, err := json.Marshal(reqBody)
	if err != nil {
		return "", fmt.Errorf("encode provider request: %w", err)
	}
	timeout := c.provider.Timeout()
	if timeout <= 0 {
		timeout = config.DefaultTimeout
	}
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	endpoint := strings.TrimRight(c.provider.BaseURL, "/") + "/chat/completions"
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return "", fmt.Errorf("build provider request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.provider.APIKey)
	req.Header.Set("User-Agent", "spell-cast/1")

	resp, err := c.http.Do(req)
	if err != nil {
		if errors.Is(reqCtx.Err(), context.DeadlineExceeded) {
			return "", fmt.Errorf("provider request timed out after %s", timeout)
		}
		return "", fmt.Errorf("provider request failed: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		return "", fmt.Errorf("read provider response: %w", err)
	}
	if len(body) > maxResponseBytes {
		return "", errors.New("provider response is too large")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", providerStatusError(resp.StatusCode, body)
	}
	var parsed chatResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		return "", fmt.Errorf("decode provider response: %w", err)
	}
	if parsed.Error != nil && parsed.Error.Message != "" {
		return "", fmt.Errorf("provider error: %s", truncateText(parsed.Error.Message, 300))
	}
	if len(parsed.Choices) == 0 {
		return "", errors.New("provider returned no choices")
	}
	content := strings.TrimSpace(parsed.Choices[0].Message.Content)
	if content == "" {
		return "", errors.New("provider returned an empty response")
	}
	return content, nil
}

func providerStatusError(status int, body []byte) error {
	detail := ""
	var parsed struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
		Message string `json:"message"`
	}
	if json.Unmarshal(body, &parsed) == nil {
		if parsed.Error.Message != "" {
			detail = parsed.Error.Message
		} else if parsed.Message != "" {
			detail = parsed.Message
		}
	}
	detail = truncateText(strings.TrimSpace(detail), 300)
	switch status {
	case http.StatusUnauthorized, http.StatusForbidden:
		if detail != "" {
			return fmt.Errorf("provider rejected the credentials (HTTP %d): %s", status, detail)
		}
		return fmt.Errorf("provider rejected the credentials (HTTP %d); check the API key", status)
	case http.StatusTooManyRequests:
		if detail != "" {
			return fmt.Errorf("provider rate limited the request (HTTP 429): %s", detail)
		}
		return errors.New("provider rate limited the request (HTTP 429)")
	default:
		if detail != "" {
			return fmt.Errorf("provider returned HTTP %d: %s", status, detail)
		}
		return fmt.Errorf("provider returned HTTP %d", status)
	}
}
