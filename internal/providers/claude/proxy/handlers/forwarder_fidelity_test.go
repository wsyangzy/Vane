package handlers

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/wsyangzy/Vane/internal/config"
	"github.com/wsyangzy/Vane/internal/providers/claude/proxy/endpoint"
	"github.com/wsyangzy/Vane/internal/routing"
)

type anyRouterTransport func(*http.Request) (*http.Response, error)

func (send anyRouterTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return send(req)
}

func TestClaudeSendReturnsMessagesSSEForConfiguredChatCompletions(t *testing.T) {
	cfg := config.NewDefaultConfig()
	cfg.Endpoints = []config.EndpointConfig{{Name: "chat", Channel: "A", CredentialGroupID: 1, URL: "https://chat.example/v1", ApiKey: "selected-key", SkipHealthCheck: true}}
	manager := endpoint.NewManager(cfg)
	manager.SetRouteConfig(&endpoint.RouteConfig{ChannelNames: map[int64]string{1: "A"}})
	forwarder := NewForwarder(cfg, manager)
	ep := manager.GetAllEndpoints()[0]
	profile := routing.DefaultProfile("claude")
	profile.ID, profile.IsDefault = 1, true
	profile.Members = []routing.RoutingMember{{ChannelID: 1, GroupID: 1, Enabled: true, ChatCompletionsNonStream: true}}
	profile.Rules = []routing.RoutingRule{{ID: 1, Enabled: true, Kind: "model", MatchModel: "*", Targets: []routing.RouteTarget{{ChannelID: 1, GroupID: 1}}}}
	runtime := routing.NewProfileRuntime(routing.RuntimeConfig{
		Provider: "claude", Profiles: []routing.RoutingProfile{profile},
		Candidates: []routing.DispatchCandidate{{Provider: "claude", ChannelID: 1, GroupID: 1, EndpointID: endpoint.EndpointKeyForConfig(ep.Config), Enabled: true, Protocol: "messages"}},
	})
	const body = `{"model":"custom-chat-model","stream":true,"max_tokens":12,"messages":[{"role":"user","content":"hello"}]}`
	src := httptest.NewRequest("POST", "/v1/messages?beta=true", nil)
	plan := runtime.Plan(src.Context(), 1, "custom-chat-model", true, routing.TurnInput{}, false)
	if len(plan.EligibleCandidates) == 0 {
		t.Fatalf("no candidates: %+v", plan)
	}
	attempt, err := runtime.Reserve(src.Context(), &plan, plan.EligibleCandidates[0])
	if err != nil {
		t.Fatal(err)
	}
	src = src.WithContext(context.WithValue(routing.WithProfileRequest(src.Context(), &plan), profileAttemptKey{}, attempt))
	src = src.WithContext(context.WithValue(src.Context(), profileHealthKey{}, &profileHealth{
		ctx: src.Context(), release: func(bool) {},
	}))
	dst, err := http.NewRequestWithContext(src.Context(), "POST", ep.Config.URL+src.URL.RequestURI(), strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	forwarder.CopyHeaders(src, dst, ep)
	client := &http.Client{Transport: anyRouterTransport(func(r *http.Request) (*http.Response, error) {
		raw, _ := io.ReadAll(r.Body)
		if r.URL.String() != "https://chat.example/v1/chat/completions" ||
			r.Header.Get("Authorization") != "Bearer selected-key" ||
			string(raw) != `{"max_tokens":12,"messages":[{"content":"hello","role":"user"}],"model":"custom-chat-model","stream":false}` {
			t.Errorf("unexpected wire request: %s %s", r.URL, raw)
		}
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(
			`{"id":"chatcmpl-1","choices":[{"message":{"content":"你好"},"finish_reason":"stop"}],"usage":{"prompt_tokens":5,"completion_tokens":3}}`))}, nil
	})}
	resp, err := forwarder.sendClaude(src.Context(), src, dst, ep, []byte(body), client)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	response := string(raw)
	if resp.Header.Get("Content-Type") != "text/event-stream" || !strings.Contains(response, "event: message_start") ||
		!strings.Contains(response, "event: message_stop") || !strings.Contains(response, "你好") {
		t.Fatalf("incorrect Messages stream: %s", response)
	}
}

func TestClaudeForwarderPreservesWireRequestWithoutRedirectReplay(t *testing.T) {
	const body = `{ "model":"unchanged", "stream":false, "messages":[], "tools":[], "thinking":{"type":"enabled","budget_tokens":1024}, "max_tokens":2048 }`
	for _, status := range []int{200, 307} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			sends := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				sends++
				raw, _ := io.ReadAll(r.Body)
				if string(raw) != body || r.URL.RequestURI() != "/v1/messages?keep=one%2Ftwo" || r.Header.Get("User-Agent") != "native-client" || r.Header.Get("X-Session-Id") != "native-session" || r.Header.Get("Anthropic-Beta") != "native-beta" {
					t.Error("wire request was changed")
				}
				for _, name := range []string{"X-Relay-Key", "Proxy-Authorization", "X-Connection-Secret", "Via", "Forwarded", "X-Forwarded-For"} {
					if r.Header.Get(name) != "" {
						t.Errorf("unexpected outbound header: %s", name)
					}
				}
				if r.Header.Get("X-Api-Key") != "selected-key" {
					t.Error("selected credential missing")
				}
				if status == 307 {
					w.Header().Set("Location", "/must-not-replay")
				}
				w.WriteHeader(status)
				io.WriteString(w, `{"type":"message","content":[],"stop_reason":"end_turn"}`)
			}))
			defer server.Close()
			cfg := &config.Config{}
			f := NewForwarder(cfg, endpoint.NewManager(cfg))
			r := httptest.NewRequest("POST", "/v1/messages?keep=one%2Ftwo", nil)
			for name, value := range map[string]string{"X-Api-Key": "local-key", "X-Relay-Key": "relay-key", "Proxy-Authorization": "proxy-key", "Connection": "X-Connection-Secret", "X-Connection-Secret": "do-not-forward", "User-Agent": "native-client", "X-Session-Id": "native-session", "Anthropic-Beta": "native-beta"} {
				r.Header.Set(name, value)
			}
			resp, err := f.ForwardRequestToEndpoint(context.Background(), r, []byte(body), &endpoint.Endpoint{Config: config.EndpointConfig{URL: server.URL, ApiKey: "selected-key", Timeout: time.Second}})
			if err != nil {
				t.Fatal(err)
			}
			io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			if sends != 1 || resp.StatusCode != status {
				t.Fatalf("unexpected replay/status: sends=%d status=%d", sends, resp.StatusCode)
			}
		})
	}
}

func TestClaudeChatBridgeConversionFailureIsSkippedBeforeUpstreamSend(t *testing.T) {
	cfg := config.NewDefaultConfig()
	cfg.Endpoints = []config.EndpointConfig{
		{Name: "bridge", Channel: "bridge", CredentialGroupID: 1, URL: "https://bridge.example/v1", SkipHealthCheck: true},
		{Name: "native", Channel: "native", CredentialGroupID: 2, URL: "https://native.example/v1", SkipHealthCheck: true},
	}
	manager := endpoint.NewManager(cfg)
	manager.SetRouteConfig(&endpoint.RouteConfig{ChannelNames: map[int64]string{1: "bridge", 2: "native"}})
	endpoints := manager.GetAllEndpoints()
	if len(endpoints) != 2 {
		t.Fatalf("got %d endpoints, want 2", len(endpoints))
	}
	byChannel := make(map[string]*endpoint.Endpoint, len(endpoints))
	for _, ep := range endpoints {
		byChannel[endpoint.ChannelKey(ep)] = ep
	}
	bridgeEndpoint, nativeEndpoint := byChannel["bridge"], byChannel["native"]
	if bridgeEndpoint == nil || nativeEndpoint == nil {
		t.Fatal("configured endpoints were not found by channel")
	}

	profile := routing.DefaultProfile("claude")
	profile.ID, profile.IsDefault = 1, true
	profile.Members = []routing.RoutingMember{
		{ChannelID: 1, GroupID: 1, Position: 0, Enabled: true, ChatCompletionsNonStream: true},
		{ChannelID: 2, GroupID: 2, Position: 1, Enabled: true},
	}
	runtime := routing.NewProfileRuntime(routing.RuntimeConfig{
		Provider: "claude",
		Profiles: []routing.RoutingProfile{profile},
		Candidates: []routing.DispatchCandidate{
			{Provider: "claude", ChannelID: 1, GroupID: 1, EndpointID: endpoint.EndpointKeyForConfig(bridgeEndpoint.Config), Model: "test-model", Protocol: "messages", Enabled: true},
			{Provider: "claude", ChannelID: 2, GroupID: 2, EndpointID: endpoint.EndpointKeyForConfig(nativeEndpoint.Config), Model: "test-model", Protocol: "messages", Enabled: true},
		},
	})
	baseCtx := context.Background()
	plan := runtime.Plan(baseCtx, 1, "test-model", false, routing.TurnInput{}, false)
	var bridgeCandidate, nativeCandidate routing.DispatchCandidate
	for _, candidate := range plan.EligibleCandidates {
		switch candidate.ChannelID {
		case 1:
			bridgeCandidate = candidate
		case 2:
			nativeCandidate = candidate
		}
	}
	if bridgeCandidate.EndpointID == "" || nativeCandidate.EndpointID == "" || !bridgeCandidate.ChatCompletionsNonStream {
		t.Fatalf("unexpected planned candidates: %+v", plan.EligibleCandidates)
	}
	reservation, err := runtime.Reserve(baseCtx, &plan, bridgeCandidate)
	if err != nil {
		t.Fatal(err)
	}
	ctx := routing.WithProfileRequest(baseCtx, &plan)
	ctx = context.WithValue(ctx, profileAttemptKey{}, reservation)
	ctx = context.WithValue(ctx, profileHealthKey{}, &profileHealth{ctx: ctx, release: func(bool) {}})
	body := []byte(`{"model":"test-model","stream":false,"max_tokens":1,"messages":[{"role":"user","content":[{"type":"audio","text":"hello"}]}]}`)
	src := httptest.NewRequest(http.MethodPost, "/v1/messages", nil).WithContext(ctx)
	dst, err := http.NewRequestWithContext(ctx, http.MethodPost, bridgeEndpoint.Config.URL+src.URL.Path, strings.NewReader(string(body)))
	if err != nil {
		t.Fatal(err)
	}
	forwarder := NewForwarder(cfg, manager)
	forwarder.CopyHeaders(src, dst, bridgeEndpoint)
	sends := 0
	client := &http.Client{Transport: anyRouterTransport(func(*http.Request) (*http.Response, error) {
		sends++
		return nil, errors.New("unexpected upstream send")
	})}
	if _, err := forwarder.sendClaude(ctx, src, dst, bridgeEndpoint, body, client); err == nil || !strings.Contains(err.Error(), "unsupported message content") {
		t.Fatalf("bridge error = %v, want unsupported content", err)
	}
	if sends != 0 {
		t.Fatalf("upstream sends = %d, want 0", sends)
	}
	trace := plan.Trace()
	if trace.Attempts != 0 || len(trace.Candidates) != 1 || trace.Candidates[0].Action != "skipped" || trace.Candidates[0].Reason != "protocol_incompatible" {
		t.Fatalf("pre-send failure was not recorded as a skipped candidate: %+v", trace)
	}
	fallback, err := runtime.Reserve(ctx, &plan, nativeCandidate)
	if err != nil {
		t.Fatalf("native fallback candidate was unavailable after local bridge failure: %v", err)
	}
	fallback.Finish(0, false, routing.Failure{})
}
