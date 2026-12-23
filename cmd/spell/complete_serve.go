package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"spell/internal/complete"
	"spell/internal/spellbook"
)

// completeServeRequest is one newline-delimited JSON request accepted by
// "spell complete --serve". Line is the command line to complete and Cursor
// is the byte offset of the cursor into Line; a negative cursor means the end
// of the line. Id is echoed back unchanged so a client can match responses to
// requests.
type completeServeRequest struct {
	ID     any    `json:"id,omitempty"`
	Line   string `json:"line"`
	Cursor *int   `json:"cursor,omitempty"`
}

// completeServeResponse is the JSON response written for each serve request.
// Suggestions is always an array, empty when nothing matches. Error is set
// only when the request itself is invalid or completion failed.
type completeServeResponse struct {
	ID          any              `json:"id,omitempty"`
	Suggestions []suggestionJSON `json:"suggestions"`
	Error       string           `json:"error,omitempty"`
}

// maxServeLineBytes bounds one request line so a malformed or hostile client
// cannot make the server allocate unbounded memory.
const maxServeLineBytes = 1 << 20

// runCompleteServe reads newline-delimited JSON completion requests from r
// and writes one JSON response per request to w, flushing after every
// response so interactive clients can read replies without closing stdin.
// The completion engine is created once and reused across requests, which
// caches tool metadata and entries for rapid keystroke-driven completion. A
// malformed request line produces an error response and the loop continues;
// EOF ends the session with a nil error. Requests with blank lines are
// ignored.
func runCompleteServe(ctx context.Context, lib *spellbook.Library, r io.Reader, w io.Writer) error {
	if lib == nil {
		return errors.New("spellbook is unavailable")
	}
	catalog := spellbook.Catalog(lib)
	eng := complete.New(catalog)
	reader := bufio.NewReaderSize(r, 64*1024)
	writer := bufio.NewWriterSize(w, 64*1024)
	enc := json.NewEncoder(writer)
	var writeErr error
	defer func() {
		if writeErr == nil {
			writeErr = writer.Flush()
		}
	}()
	for {
		line, err := readServeLine(reader)
		if err != nil {
			if errors.Is(err, io.EOF) {
				if flushErr := writer.Flush(); flushErr != nil {
					return flushErr
				}
				return nil
			}
			if errors.Is(err, errServeLineTooLong) {
				if werr := enc.Encode(completeServeResponse{Suggestions: []suggestionJSON{}, Error: "request line is too long"}); werr != nil {
					return werr
				}
				if werr := writer.Flush(); werr != nil {
					return werr
				}
				continue
			}
			return fmt.Errorf("read completion request: %w", err)
		}
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		req, reqErr := parseServeRequest([]byte(trimmed))
		resp := completeServeResponse{Suggestions: []suggestionJSON{}}
		if reqErr != nil {
			resp.Error = reqErr.Error()
		} else {
			resp.ID = req.ID
			cursor := len(req.Line)
			if req.Cursor != nil {
				cursor = *req.Cursor
			}
			if cursor < 0 || cursor > len(req.Line) {
				cursor = len(req.Line)
			}
			sugs, suErr := eng.Suggest(ctx, req.Line, cursor)
			if suErr != nil {
				resp.Error = "completion failed"
			} else {
				for _, s := range sugs {
					resp.Suggestions = append(resp.Suggestions, suggestionJSON{
						Text:        s.Text,
						Append:      s.Append,
						Display:     s.Display,
						Description: s.Description,
						Kind:        string(s.Kind),
						EntryID:     s.EntryID,
					})
				}
			}
		}
		if werr := enc.Encode(resp); werr != nil {
			return werr
		}
		if werr := writer.Flush(); werr != nil {
			return werr
		}
	}
}

// errServeLineTooLong reports that one request line exceeded
// maxServeLineBytes. The oversized line is drained up to its newline so the
// next request still parses.
var errServeLineTooLong = errors.New("completion request line is too long")

// readServeLine reads one newline-terminated request line without its line
// ending. A final line without a newline is returned on EOF together with
// that line. Lines longer than maxServeLineBytes are drained and reported as
// errServeLineTooLong.
func readServeLine(r *bufio.Reader) (string, error) {
	var b strings.Builder
	tooLong := false
	for {
		chunk, err := r.ReadSlice('\n')
		if !tooLong {
			if b.Len()+len(chunk) > maxServeLineBytes {
				tooLong = true
				b.Reset()
			} else {
				b.Write(chunk)
			}
		}
		if err == nil {
			if tooLong {
				return "", errServeLineTooLong
			}
			return strings.TrimRight(b.String(), "\r\n"), nil
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if errors.Is(err, io.EOF) {
			if tooLong {
				return "", errServeLineTooLong
			}
			if b.Len() == 0 {
				return "", io.EOF
			}
			return strings.TrimRight(b.String(), "\r\n"), nil
		}
		return "", err
	}
}

// parseServeRequest decodes one JSON request object. Unknown fields are
// ignored so clients can add metadata. A malformed object or wrong field type
// returns an error suitable for the response Error field.
func parseServeRequest(raw []byte) (completeServeRequest, error) {
	var req completeServeRequest
	if len(raw) == 0 || raw[0] != '{' {
		return req, errors.New("request must be a JSON object")
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		return req, errors.New("invalid request JSON")
	}
	return req, nil
}
