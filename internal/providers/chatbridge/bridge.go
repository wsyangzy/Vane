// Package chatbridge adapts non-streaming Chat Completions to Vane's client protocols.
package chatbridge

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
)

const maxResponseBytes = 32 << 20

type object = map[string]any

type Bridge struct {
	messages bool
	stream   bool
	model    string
	tools    map[string]toolName
}

// Prepare adapts a request whose selected route target explicitly opted in.
func Prepare(req *http.Request, body []byte, clientPath string) (*Bridge, error) {
	if req.Method != http.MethodPost {
		return nil, nil
	}
	path := strings.TrimSuffix(clientPath, "/")
	path = strings.TrimPrefix(path, "/v1")
	if path != "/messages" && path != "/responses" {
		return nil, nil
	}
	doc, err := decodeObject(body)
	if err != nil {
		return nil, errors.New("chat completions bridge: invalid client request")
	}
	model := stringValue(doc["model"])
	if model == "" {
		return nil, errors.New("chat completions bridge: missing upstream model")
	}
	b := &Bridge{
		messages: path == "/messages", stream: doc["stream"] == true, model: model,
		tools: make(map[string]toolName),
	}
	payload, err := b.chatRequest(doc)
	if err != nil {
		return nil, err
	}
	wire, err := json.Marshal(payload)
	if err != nil {
		return nil, errors.New("chat completions bridge: cannot encode chat request")
	}
	target := strings.TrimSuffix(req.URL.Path, "/")
	// Preserve endpoint prefixes, including an already configured /v1.
	for _, suffix := range []string{"/responses", "/messages"} {
		target = strings.TrimSuffix(target, suffix)
	}
	if strings.HasSuffix(target, "/v1/v1") {
		target = strings.TrimSuffix(target, "/v1")
	}
	if !strings.HasSuffix(target, "/v1") {
		target += "/v1"
	}
	req.URL.Path = target + "/chat/completions"
	req.URL.RawPath = ""
	query := req.URL.Query()
	query.Del("beta")
	req.URL.RawQuery = query.Encode()
	if req.Body != nil {
		req.Body.Close()
	}
	req.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(wire)), nil }
	req.Body, _ = req.GetBody()
	req.ContentLength = int64(len(wire))
	req.Header.Del("Content-Length")
	req.Header.Del("Content-Encoding")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Accept-Encoding", "identity")
	if req.Header.Get("Authorization") == "" && req.Header.Get("X-Api-Key") != "" {
		req.Header.Set("Authorization", "Bearer "+req.Header.Get("X-Api-Key"))
	}
	req.Header.Del("X-Api-Key")
	return b, nil
}

func decodeObject(raw []byte) (object, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var doc object
	if err := decoder.Decode(&doc); err != nil || doc == nil || decoder.Decode(new(any)) != io.EOF {
		return nil, errors.New("invalid JSON object")
	}
	return doc, nil
}

func stringValue(value any) string {
	text, _ := value.(string)
	return text
}

func array(value any) []any {
	items, _ := value.([]any)
	return items
}

func fields(value any) object {
	doc, _ := value.(object)
	return doc
}
