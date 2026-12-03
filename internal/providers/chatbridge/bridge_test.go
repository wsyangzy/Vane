package chatbridge

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const toolCompletion = `{"id":"chatcmpl-abc","model":"gemini-4-neon","created":123,"choices":[{"finish_reason":"tool_calls","message":{"content":"先检查","tool_calls":[{"id":"call_1","type":"function","function":{"name":"read","arguments":"{\"path\":\"a.txt\"}"}},{"id":"call_2","type":"function","function":{"name":"editor__apply_patch","arguments":"{\"input\":\"patch text\"}"}}]}}],"usage":{"prompt_tokens":100,"completion_tokens":24,"prompt_tokens_details":{"cached_tokens":32},"completion_tokens_details":{"reasoning_tokens":10}}}`

func TestBridgeConvertsNativeRequestsAndCompletion(t *testing.T) {
	tests := []struct {
		name, host, path, body, limit, tool, finish string
		events                                      []string
	}{
		{
			name: "Claude", host: "messages.example", path: "/v1/messages",
			body:  `{"model":"gemini-4-neon","stream":true,"max_tokens":1024,"system":[{"type":"text","text":"rules"}],"messages":[{"role":"user","content":"inspect"},{"role":"assistant","content":[{"type":"tool_use","id":"call_prev","name":"read","input":{"path":"previous"}}]},{"role":"user","content":[{"type":"tool_result","tool_use_id":"call_prev","content":"result"}]}],"tools":[{"name":"read","input_schema":{"type":"object"}}]}`,
			limit: "1024", tool: "read", finish: "message_stop",
			events: []string{"message_start", "content_block_start", "content_block_delta", "content_block_stop", "message_delta", "message_stop"},
		},
		{
			name: "Codex", host: "responses.example", path: "/v1/responses",
			body:  `{"model":"gemini-4-neon","stream":true,"max_output_tokens":2048,"instructions":"rules","input":[{"role":"user","content":[{"type":"input_text","text":"inspect"}]},{"type":"reasoning","encrypted_content":"other-provider-only"},{"type":"function_call","call_id":"call_prev","name":"read","arguments":"{\"path\":\"previous\"}"},{"type":"function_call_output","call_id":"call_prev","output":"result"}],"tools":[{"type":"function","name":"read","parameters":{"type":"object"}},{"type":"namespace","name":"editor","tools":[{"type":"custom","name":"apply_patch"}]}]}`,
			limit: "2048", tool: "editor__apply_patch", finish: "response.completed",
			events: []string{"response.created", "response.in_progress", "response.output_text.delta", "response.function_call_arguments.delta", "response.custom_tool_call_input.delta", "response.completed"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "https://"+tt.host+tt.path+"?beta=true&keep=1", strings.NewReader(tt.body))
			req.Header.Set("X-Api-Key", "selected-key")
			bridge, err := Prepare(req, []byte(tt.body), tt.path)
			if err != nil || bridge == nil {
				t.Fatalf("prepare: %v", err)
			}
			wire, _ := io.ReadAll(req.Body)
			doc, err := decodeObject(wire)
			if err != nil || req.URL.RequestURI() != "/v1/chat/completions?keep=1" || doc["stream"] != false ||
				doc["max_tokens"] != json.Number(tt.limit) || req.Header.Get("Authorization") != "Bearer selected-key" ||
				req.Header.Get("X-Api-Key") != "" || strings.Contains(string(wire), "other-provider-only") {
				t.Fatalf("incorrect upstream request: %s %s", req.URL.RequestURI(), wire)
			}
			messages := array(doc["messages"])
			if len(messages) != 4 || fields(messages[0])["content"] != "rules" || fields(messages[3])["tool_call_id"] != "call_prev" {
				t.Fatalf("conversation history did not survive: %s", wire)
			}
			tools := array(doc["tools"])
			if fields(fields(tools[len(tools)-1])["function"])["name"] != tt.tool {
				t.Fatalf("unexpected tool definitions: %s", wire)
			}
			resp := &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Length": {"1"}}, Body: io.NopCloser(strings.NewReader(toolCompletion))}
			if err := bridge.Adapt(resp); err != nil {
				t.Fatal(err)
			}
			if resp.Header.Get("Content-Type") != "text/event-stream" || resp.Header.Get("Content-Length") != "" {
				t.Fatal("invalid converted response headers")
			}
			out, _ := io.ReadAll(resp.Body)
			frames := strings.Split(strings.TrimSpace(string(out)), "\n\n")
			next := 0
			for i, frame := range frames {
				lines := strings.Split(frame, "\n")
				event := strings.TrimPrefix(lines[0], "event: ")
				data, err := decodeObject([]byte(strings.TrimPrefix(lines[1], "data: ")))
				if err != nil || data["type"] != event {
					t.Fatalf("invalid event %s: %v", event, err)
				}
				if tt.name == "Codex" && tokens(data, "sequence_number") != int64(i) {
					t.Fatalf("incorrect event sequence: %s", frame)
				}
				if next < len(tt.events) && event == tt.events[next] {
					next++
				}
				if event == "message_delta" {
					usage := fields(data["usage"])
					if tokens(usage, "input_tokens") != 68 || tokens(usage, "cache_read_input_tokens") != 32 || tokens(usage, "output_tokens") != 24 ||
						fields(data["delta"])["stop_reason"] != "tool_use" {
						t.Fatalf("incorrect Claude totals or stop reason: %s", frame)
					}
				}
				if event == "response.completed" {
					response := fields(data["response"])
					usage := fields(response["usage"])
					items := array(response["output"])
					custom := fields(items[2])
					if tokens(usage, "input_tokens") != 100 || tokens(fields(usage["output_tokens_details"]), "reasoning_tokens") != 10 ||
						custom["namespace"] != "editor" || custom["name"] != "apply_patch" || custom["call_id"] != "call_2" || custom["input"] != "patch text" {
						t.Fatalf("incorrect Codex totals or tool call: %s", frame)
					}
				}
			}
			if next != len(tt.events) || !strings.HasPrefix(frames[len(frames)-1], "event: "+tt.finish+"\n") {
				t.Fatalf("unexpected SSE sequence: %s", out)
			}
		})
	}
}

func TestBridgeKeepsHTTPFailuresAndNativeTraffic(t *testing.T) {
	const body = `{"model":"gemini-4-neon","stream":false,"input":"test"}`
	for _, url := range []string{"https://other.example/v1/messages/count_tokens", "https://other.example/v1/responses/compact"} {
		req := httptest.NewRequest(http.MethodPost, url, strings.NewReader(body))
		bridge, err := Prepare(req, []byte(body), req.URL.Path)
		if err != nil || bridge != nil || req.URL.String() != url {
			t.Fatalf("unexpected adaptation for %s: %v", url, err)
		}
	}
	req := httptest.NewRequest(http.MethodPost, "https://anyrouter.top/v1/responses", strings.NewReader(body))
	bridge, err := Prepare(req, []byte(body), req.URL.Path)
	if err != nil || bridge == nil {
		t.Fatalf("prepare: %v", err)
	}
	const throttled = `{"error":{"code":"rate_limit"}}`
	resp := &http.Response{StatusCode: 429, Header: http.Header{"Retry-After": {"15"}}, Body: io.NopCloser(strings.NewReader(throttled))}
	if err := bridge.Adapt(resp); err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(resp.Body)
	if string(got) != throttled || resp.Header.Get("Retry-After") != "15" {
		t.Fatal("upstream throttle did not survive")
	}
	resp.StatusCode = 200
	resp.Body = io.NopCloser(strings.NewReader(toolCompletion))
	if err := bridge.Adapt(resp); err != nil {
		t.Fatal(err)
	}
	got, _ = io.ReadAll(resp.Body)
	native, err := decodeObject(got)
	if err != nil || native["object"] != "response" || resp.Header.Get("Content-Type") != "application/json" {
		t.Fatalf("invalid non-streaming Responses result: %s", got)
	}
	resp.Body = io.NopCloser(strings.NewReader(`{"choices":[`))
	if err := bridge.Adapt(resp); err == nil {
		t.Fatal("partial upstream JSON was accepted")
	}
}

func TestCodexBridgePreservesToolDiscoveryHistory(t *testing.T) {
	const body = `{
		"model":"gemini-4-neon","stream":true,
		"tools":[{"type":"tool_search","execution":"client","parameters":{"type":"object"}}],
		"input":[
			{"role":"user","content":"inspect"},
			{"type":"tool_search_call","call_id":"search_1","execution":"client","arguments":{"query":"read"}},
			{"type":"tool_search_output","call_id":"search_1","tools":[
				{"type":"namespace","name":"files","tools":[{"type":"function","name":"read","parameters":{"type":"object"}}]}
			]}
		]
	}`
	req := httptest.NewRequest(http.MethodPost, "https://anyrouter.top/v1/responses", strings.NewReader(body))
	bridge, err := Prepare(req, []byte(body), "/v1/responses")
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(req.Body)
	doc, err := decodeObject(raw)
	if err != nil || len(array(doc["tools"])) != 2 || len(array(doc["messages"])) != 3 ||
		fields(array(doc["messages"])[2])["tool_call_id"] != "search_1" {
		t.Fatalf("tool discovery history did not survive: %s", raw)
	}
	const returnedSearch = `{"id":"chatcmpl-search","choices":[{"finish_reason":"tool_calls","message":{"tool_calls":[{"id":"search_2","function":{"name":"tool_search","arguments":"{\"query\":\"write\"}"}}]}}]}`
	resp := &http.Response{
		StatusCode: http.StatusOK, Header: make(http.Header),
		Body: io.NopCloser(strings.NewReader(returnedSearch)),
	}
	if err := bridge.Adapt(resp); err != nil {
		t.Fatal(err)
	}
	raw, _ = io.ReadAll(resp.Body)
	wire := string(raw)
	if !strings.Contains(wire, `"type":"tool_search_call"`) ||
		!strings.Contains(wire, `"arguments":{"query":"write"}`) ||
		!strings.Contains(wire, `"call_id":"search_2"`) || strings.Contains(wire, "response.function_call_arguments") {
		t.Fatalf("tool discovery result has incorrect protocol: %s", wire)
	}
}
