package assistant

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"slices"
	"strings"
	"time"
)

// openAIStep speaks the Chat Completions wire format, streamed: OpenAI, OpenAI-compatible servers
// (Ollama, vLLM, LM Studio…) and Gemini's OpenAI-compatible endpoint. A user-supplied endpoint is
// reached at the address that was checked (Host and SNI still name the host).
type openAIStep struct {
	http    *http.Client
	baseURL string
	apiKey  string
	model   string
}

const (
	maxErrorBody = 64 << 10
	maxLine      = 1 << 20
	maxResponse  = 32 << 20
)

// newOpenAIClient is an HTTP client that never follows redirects (a checked address can't be
// bounced elsewhere), ignores proxy settings, and, when pinned is set, dials exactly that address
// whatever the URL's host resolves to now.
func newOpenAIClient(pinned net.IP) *http.Client {
	dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	transport := &http.Transport{
		Proxy:               nil,
		DialContext:         dialer.DialContext,
		TLSHandshakeTimeout: 10 * time.Second,
		ForceAttemptHTTP2:   true,
		MaxIdleConns:        4,
		IdleConnTimeout:     90 * time.Second,
	}
	if pinned != nil {
		transport.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
			_, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			return dialer.DialContext(ctx, network, net.JoinHostPort(pinned.String(), port))
		}
	}
	return &http.Client{
		Transport: transport,
		Timeout:   10 * time.Minute,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

var _ providerStep = (*openAIStep)(nil)

func (s *openAIStep) close() { s.http.CloseIdleConnections() }

func (s *openAIStep) appendUser(h history, text string) history {
	return append(h, mustJSON(map[string]any{"role": "user", "content": text}))
}

func (s *openAIStep) appendAssistant(h history, text string) history {
	return append(h, mustJSON(map[string]any{"role": "assistant", "content": text}))
}

func (s *openAIStep) appendToolResults(h history, outputs []ToolOutput) history {
	for _, o := range outputs {
		content := o.Content
		if o.Error {
			content = "Error: " + content
		}
		h = append(h, mustJSON(map[string]any{"role": "tool", "tool_call_id": o.Call.ID, "content": content}))
	}
	return h
}

type oaToolCall struct {
	ID       string `json:"id,omitempty"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

type oaChunk struct {
	Choices []struct {
		Delta struct {
			Content   *string `json:"content"`
			ToolCalls []struct {
				Index    *int    `json:"index"`
				ID       *string `json:"id"`
				Function struct {
					Name      *string `json:"name"`
					Arguments *string `json:"arguments"`
				} `json:"function"`
			} `json:"tool_calls"`
		} `json:"delta"`
		FinishReason *string `json:"finish_reason"`
	} `json:"choices"`
}

func (s *openAIStep) step(ctx context.Context, h history, system string, tools []ToolSpec, sink Sink) (history, StepResult, error) {
	messages := make([]json.RawMessage, 0, len(h)+1)
	messages = append(messages, mustJSON(map[string]any{"role": "system", "content": system}))
	messages = append(messages, h...)
	ts := make([]any, 0, len(tools))
	for _, t := range tools {
		ts = append(ts, map[string]any{"type": "function", "function": map[string]any{
			"name": t.Name, "description": t.Description, "parameters": t.schema(),
		}})
	}
	body := mustJSON(map[string]any{"model": s.model, "stream": true, "messages": messages, "tools": ts})

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.baseURL+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return h, StepResult{}, err
	}
	req.Header.Set("Authorization", "Bearer "+s.apiKey)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	res, err := s.http.Do(req)
	if err != nil {
		return h, StepResult{}, err
	}
	defer res.Body.Close()
	if res.StatusCode/100 != 2 {
		b, _ := io.ReadAll(io.LimitReader(res.Body, maxErrorBody))
		msg := fmt.Sprintf("The provider answered %d", res.StatusCode)
		if m := errorMessage(b); m != "" {
			msg += ": " + m
		}
		return h, StepResult{}, errors.New(msg)
	}

	var text strings.Builder
	calls := map[int]*oaToolCall{}
	finish := ""
	sc := bufio.NewScanner(io.LimitReader(res.Body, maxResponse+1))
	sc.Buffer(make([]byte, 64<<10), maxLine)
	read := 0
	for sc.Scan() {
		if ctx.Err() != nil {
			return h, StepResult{}, ctx.Err()
		}
		read += len(sc.Bytes()) + 1
		line := strings.TrimSuffix(sc.Text(), "\r")
		if read > maxResponse {
			return h, StepResult{}, errors.New("The provider's response is too large") //nolint:staticcheck // shown to the user
		}
		data, ok := strings.CutPrefix(line, "data:")
		if !ok {
			continue
		}
		data = strings.TrimSpace(data)
		if data == "[DONE]" {
			break
		}
		var chunk oaChunk
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			return h, StepResult{}, fmt.Errorf("The provider sent an unreadable event: %w", err) //nolint:staticcheck // shown to the user
		}
		for _, choice := range chunk.Choices {
			if c := choice.Delta.Content; c != nil && *c != "" {
				text.WriteString(*c)
				sink.Text(*c)
			}
			for _, tc := range choice.Delta.ToolCalls {
				idx := len(calls)
				if tc.Index != nil {
					idx = *tc.Index
				}
				call, ok := calls[idx]
				if !ok {
					call = &oaToolCall{Type: "function"}
					calls[idx] = call
				}
				if tc.ID != nil {
					call.ID = *tc.ID
				}
				if tc.Function.Name != nil {
					call.Function.Name += *tc.Function.Name
				}
				if tc.Function.Arguments != nil {
					call.Function.Arguments += *tc.Function.Arguments
				}
			}
			if choice.FinishReason != nil {
				finish = *choice.FinishReason
			}
		}
	}
	if err := sc.Err(); err != nil {
		if errors.Is(err, bufio.ErrTooLong) {
			return h, StepResult{}, errors.New("The provider sent an overlong line") //nolint:staticcheck // shown to the user
		}
		return h, StepResult{}, err
	}

	assistant := map[string]any{"role": "assistant", "content": nil}
	if text.Len() > 0 {
		assistant["content"] = text.String()
	}
	var out []ToolCall
	if len(calls) > 0 {
		list := make([]oaToolCall, 0, len(calls))
		out = make([]ToolCall, 0, len(calls))
		n := 0
		for _, i := range slices.Sorted(maps.Keys(calls)) {
			c := calls[i]
			if c.ID == "" {
				c.ID = fmt.Sprintf("call_%d", n)
				n++
			}
			list = append(list, *c)
			out = append(out, ToolCall{ID: c.ID, Name: c.Function.Name, Input: objectOrNil(c.Function.Arguments)})
		}
		assistant["tool_calls"] = list
	}
	h = append(h, mustJSON(assistant))
	switch finish {
	case "length":
		sink.Notice("The answer was cut off (output limit reached).")
		return h, StepResult{Calls: out}, nil
	case "content_filter":
		sink.Notice("The provider's content filter stopped this answer.")
		return h, StepResult{Calls: out}, nil
	}
	return h, StepResult{Calls: out, Runnable: true}, nil
}

// objectOrNil is the arguments as a JSON object, or nil when they aren't one.
func objectOrNil(args string) map[string]any {
	if strings.TrimSpace(args) == "" {
		args = "{}"
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(args), &m); err != nil || m == nil {
		return nil
	}
	return m
}

// errorMessage is the provider's JSON error message, if any; other bodies aren't echoed (the URL may
// be anything).
func errorMessage(body []byte) string {
	type e struct {
		Error struct {
			Message *string `json:"message"`
		} `json:"error"`
	}
	var one e
	var many []e
	var m *string
	if json.Unmarshal(body, &one) == nil {
		m = one.Error.Message
	} else if json.Unmarshal(body, &many) == nil && len(many) > 0 {
		m = many[0].Error.Message
	}
	if m == nil {
		return ""
	}
	if r := []rune(*m); len(r) > 300 {
		return string(r[:300])
	}
	return *m
}
