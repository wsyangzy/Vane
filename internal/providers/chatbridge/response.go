package chatbridge

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
)

type completion struct {
	id, model, text, refusal, finish string
	created                          any
	calls                            []toolCall
	usage                            object
}

type toolCall struct {
	id, name, arguments string
}

// Adapt leaves upstream HTTP failures available to Vane's existing recovery
// and error handling. Decode a successful response before exposing any SSE.
func (b *Bridge) Adapt(resp *http.Response) error {
	if b == nil || resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil
	}
	defer resp.Body.Close()
	var reader io.Reader = resp.Body
	switch strings.ToLower(resp.Header.Get("Content-Encoding")) {
	case "", "identity":
	case "gzip":
		decoded, err := gzip.NewReader(reader)
		if err != nil {
			return errors.New("chat completions bridge: invalid compressed completion")
		}
		defer decoded.Close()
		reader = decoded
	default:
		return errors.New("chat completions bridge: unsupported completion encoding")
	}
	raw, err := io.ReadAll(io.LimitReader(reader, maxResponseBytes+1))
	if err != nil {
		return fmt.Errorf("chat completions bridge: read completion: %w", err)
	}
	if len(raw) > maxResponseBytes {
		return errors.New("chat completions bridge: completion exceeds response size limit")
	}
	answer, err := b.parseCompletion(raw)
	if err != nil {
		return err
	}
	var wire []byte
	if b.messages {
		wire, err = b.claudeResponse(answer)
	} else {
		wire, err = b.codexResponse(answer)
	}
	if err != nil {
		return err
	}
	resp.Body = io.NopCloser(bytes.NewReader(wire))
	for _, header := range []string{"Content-Length", "Content-Encoding", "Content-Range", "Content-MD5", "Digest", "ETag", "Transfer-Encoding", "Trailer"} {
		resp.Header.Del(header)
	}
	resp.TransferEncoding, resp.Trailer = nil, nil
	resp.ContentLength = -1
	resp.Header.Set("Content-Type", "application/json")
	if b.stream {
		resp.Header.Set("Content-Type", "text/event-stream")
	}
	return nil
}

func (b *Bridge) parseCompletion(raw []byte) (completion, error) {
	doc, err := decodeObject(raw)
	if err != nil || doc["error"] != nil || len(array(doc["choices"])) != 1 {
		return completion{}, errors.New("chat completions bridge: invalid Chat Completions response")
	}
	choice := fields(array(doc["choices"])[0])
	message := fields(choice["message"])
	answer := completion{
		id: stringValue(doc["id"]), model: b.model, created: doc["created"],
		text: stringValue(message["content"]), refusal: stringValue(message["refusal"]),
		finish: stringValue(choice["finish_reason"]), usage: fields(doc["usage"]),
	}
	if actual := stringValue(doc["model"]); actual != "" {
		answer.model = actual
	}
	if answer.created == nil {
		answer.created = 0
	}
	switch answer.finish {
	case "stop", "length", "tool_calls", "content_filter":
	default:
		return completion{}, errors.New("chat completions bridge: missing or unsupported completion finish reason")
	}
	if answer.id == "" || message == nil {
		return completion{}, errors.New("chat completions bridge: missing completion ID or message")
	}
	for _, value := range array(message["tool_calls"]) {
		call := fields(value)
		function := fields(call["function"])
		id, name, args := stringValue(call["id"]), stringValue(function["name"]), stringValue(function["arguments"])
		if id == "" || name == "" || !json.Valid([]byte(args)) {
			return completion{}, errors.New("chat completions bridge: invalid tool call in completion")
		}
		answer.calls = append(answer.calls, toolCall{id: id, name: name, arguments: args})
	}
	if answer.finish == "tool_calls" && len(answer.calls) == 0 {
		return completion{}, errors.New("chat completions bridge: completion omitted its tool calls")
	}
	return answer, nil
}

func tokens(usage object, key string) int64 {
	value, _ := usage[key].(json.Number)
	count, _ := value.Int64()
	return max(0, count)
}

type eventStream struct {
	body     bytes.Buffer
	sequence int
	numbered bool
	err      error
}

func (s *eventStream) write(event string, data object) {
	if s.err != nil {
		return
	}
	data["type"] = event
	if s.numbered {
		data["sequence_number"] = s.sequence
		s.sequence++
	}
	wire, err := json.Marshal(data)
	if err != nil {
		s.err = err
		return
	}
	fmt.Fprintf(&s.body, "event: %s\ndata: %s\n\n", event, wire)
}

// Split large deltas at rune boundaries so each SSE event can be consumed by
// the same bounded parser Vane uses for native upstream streams.
func textDeltas(text string, write func(string)) {
	const maxRunes = 1024
	start, count := 0, 0
	for offset := range text {
		if count == maxRunes {
			write(text[start:offset])
			start, count = offset, 0
		}
		count++
	}
	if start < len(text) {
		write(text[start:])
	}
}
