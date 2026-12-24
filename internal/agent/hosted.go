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
	"time"

	"spell/internal/config"
)

// maxHostedProposals bounds how many proposals a hosted cast response may
// contain. The server caps a cast at 8 steps; the client accepts a little
// more headroom but still rejects runaway responses.
const maxHostedProposals = 32

// ServerCastClient calls the server-side cast endpoint (POST <url>/api/cast)
// implemented by spellweb. Unlike ServerClient, which proxies grounded prompt
// messages to /v1/cast, this client sends only the goal: the server performs
// retrieval and validation against its spellbook and returns a complete
// validated Result. It is the default backend for hosted cast.
type ServerCastClient struct {
	baseURL string
	token   string
	timeout time.Duration
	http    *http.Client
}

// NewServerCastClient creates a hosted cast client from resolved
// configuration. baseURL is the server base URL without a trailing slash,
// token is an optional spellweb bearer token (empty sends no Authorization
// header and uses the server's public cast limits), and timeout bounds each
// request; values below one second use config.DefaultTimeout.
func NewServerCastClient(baseURL, token string, timeout time.Duration) *ServerCastClient {
	return NewServerCastClientWithHTTP(baseURL, token, timeout, nil)
}

// NewServerCastClientWithHTTP creates a hosted cast client with a custom HTTP
// client. It is used by tests; a nil hc is replaced with a client bounded by
// timeout.
func NewServerCastClientWithHTTP(baseURL, token string, timeout time.Duration, hc *http.Client) *ServerCastClient {
	if timeout <= 0 {
		timeout = config.DefaultTimeout
	}
	if hc == nil {
		hc = &http.Client{Timeout: timeout}
	}
	return &ServerCastClient{
		baseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		token:   strings.TrimSpace(token),
		timeout: timeout,
		http:    hc,
	}
}

// Cast posts goal to POST <url>/api/cast and returns the validated result.
// Requests are bounded by the configured timeout and by ctx. Token values are
// never included in returned errors.
func (c *ServerCastClient) Cast(ctx context.Context, goal string) (Result, error) {
	goal = strings.TrimSpace(goal)
	if goal == "" {
		return Result{}, errors.New("cast: goal is empty")
	}
	if c == nil || c.http == nil {
		return Result{}, errors.New("agent: nil hosted cast client")
	}
	if c.baseURL == "" {
		return Result{}, errors.New("cast server URL is empty")
	}
	payload, err := json.Marshal(struct {
		Goal string `json:"goal"`
	}{Goal: goal})
	if err != nil {
		return Result{}, fmt.Errorf("encode cast server request: %w", err)
	}
	timeout := c.timeout
	if timeout <= 0 {
		timeout = config.DefaultTimeout
	}
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, c.baseURL+"/api/cast", bytes.NewReader(payload))
	if err != nil {
		return Result{}, fmt.Errorf("build cast server request: %w", err)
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
			return Result{}, fmt.Errorf("cast server request timed out after %s", timeout)
		}
		return Result{}, fmt.Errorf("cast server request failed: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxServerResponseBytes+1))
	if err != nil {
		return Result{}, fmt.Errorf("read cast server response: %w", err)
	}
	if len(body) > maxServerResponseBytes {
		return Result{}, errors.New("cast server response is too large")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return Result{}, castServerStatusError(resp.StatusCode, body, c.token)
	}
	var result Result
	if err := json.Unmarshal(body, &result); err != nil {
		return Result{}, fmt.Errorf("decode cast server response: %w", err)
	}
	if err := validateHostedResult(&result, goal); err != nil {
		return Result{}, err
	}
	return result, nil
}

// validateHostedResult sanitizes a decoded hosted result and rejects
// structurally invalid proposals before they reach display or execution.
func validateHostedResult(result *Result, goal string) error {
	if result.Goal == "" {
		result.Goal = goal
	}
	if result.Proposals == nil {
		result.Proposals = []Proposal{}
	}
	if len(result.Proposals) > maxHostedProposals {
		return fmt.Errorf("cast server returned too many proposals (%d)", len(result.Proposals))
	}
	for i := range result.Proposals {
		p := &result.Proposals[i]
		if len(p.Argv) == 0 {
			return fmt.Errorf("cast server returned an empty command at step %d", i+1)
		}
		for j, arg := range p.Argv {
			if strings.TrimSpace(arg) == "" {
				return fmt.Errorf("cast server returned an empty argument in step %d", i+1)
			}
			if strings.ContainsRune(arg, 0) {
				return fmt.Errorf("cast server returned a NUL byte in step %d argument %d", i+1, j)
			}
		}
		if p.RiskHints == nil {
			p.RiskHints = []string{}
		}
	}
	return nil
}
