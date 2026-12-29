package proxy

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wsyangzy/Vane/internal/config"
	"github.com/wsyangzy/Vane/internal/platform/middleware"
	"github.com/wsyangzy/Vane/internal/providers/claude/proxy/endpoint"
	"github.com/wsyangzy/Vane/internal/routing"
)

func TestClaudeHandlerReleasesLocalAdmissionAfterRequestEnds(t *testing.T) {
	for _, streaming := range []bool{false, true} {
		for _, outcome := range []string{"success", "upstream_error", "cancelled"} {
			t.Run(fmt.Sprintf("stream=%t/%s", streaming, outcome), func(t *testing.T) {
				var sends atomic.Int32
				upstreamStarted := make(chan struct{})
				upstreamRelease := make(chan struct{})
				const upstreamError = `{"error":{"type":"invalid_request_error","message":"invalid test request"}}`
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					send := sends.Add(1)
					if send == 1 && outcome == "cancelled" {
						io.Copy(io.Discard, r.Body)
						if streaming {
							w.Header().Set("Content-Type", "text/event-stream")
							io.WriteString(w, "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"model\":\"test\",\"usage\":{\"input_tokens\":1}}}\n\n")
							w.(http.Flusher).Flush()
						}
						close(upstreamStarted)
						select {
						case <-r.Context().Done():
						case <-upstreamRelease:
						}
						return
					}
					if send == 1 && outcome == "upstream_error" {
						w.WriteHeader(http.StatusBadRequest)
						io.WriteString(w, upstreamError)
						return
					}
					if streaming {
						w.Header().Set("Content-Type", "text/event-stream")
						io.WriteString(w, "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"model\":\"test\",\"usage\":{\"input_tokens\":1}}}\n\nevent: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":1}}\n\nevent: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
						return
					}
					w.Header().Set("Content-Type", "application/json")
					io.WriteString(w, `{"type":"message","model":"test","content":[],"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1}}`)
				}))
				t.Cleanup(server.Close)
				t.Cleanup(func() { close(upstreamRelease) })
				cfg := &config.Config{
					Retry:     config.RetryConfig{MaxAttempts: 1, MaxTotalAttempts: 1, MaxTotalDuration: 10 * time.Second},
					Endpoints: []config.EndpointConfig{{Name: "a", Channel: "A", CredentialGroupID: 11, URL: server.URL, SkipHealthCheck: true}},
				}
				h, manager := profileClaudeHandler(t, cfg, 1, nil)
				h.SetUsageTracker(newLifecycleTestTracker(t))
				h.monitoringMiddleware = middleware.NewMonitoringMiddleware(manager)
				runtime := manager.PoolRuntime().ProfileRuntime()
				profile, _ := runtime.Profile(1)
				profile.Members = profile.Members[:1]
				profile.MaxDuration = 10 * time.Second
				ep := manager.GetAllEndpoints()[0]
				pool := manager.PoolRuntime()
				endpointID := endpoint.EndpointKeyForConfig(ep.Config)
				// Keep the provider recovery callback and PrepareCandidate on the same probe.
				if err := pool.Fail(1, 11, endpointID, "test", routing.Failure{Scope: routing.ScopeEndpoint, Reason: "test_endpoint_failure"}, time.Time{}); err != nil {
					t.Fatal(err)
				}
				if err := pool.RequestRetry(1, 11, endpointID, "test"); err != nil {
					t.Fatal(err)
				}
				finishProbe, err := pool.AcquireHealth(1, 11, endpointID, "test")
				if err != nil {
					t.Fatal(err)
				}
				var probeFinished sync.Once
				endProbe := func() { probeFinished.Do(func() { finishProbe(true) }) }
				t.Cleanup(endProbe)
				ctx, cancel := context.WithCancel(t.Context())
				budget := routing.NewBudget(1, 10*time.Second)
				waiting, resume := make(chan struct{}), make(chan struct{})
				var resumed sync.Once
				release := func() { resumed.Do(func() { close(resume) }) }
				var probing, paused atomic.Bool
				probing.Store(true)
				runtime.Replace(routing.RuntimeConfig{
					Provider: "claude", Profiles: []routing.RoutingProfile{profile},
					Candidates: []routing.DispatchCandidate{{Provider: "claude", ChannelID: 1, GroupID: 11, EndpointID: endpoint.EndpointKeyForConfig(ep.Config), Protocol: "messages", Enabled: true}},
					PrepareCandidate: func(c routing.DispatchCandidate, model, override string) routing.DispatchCandidate {
						// Pause only after the owning handler has entered recovery waiting.
						// Healthy requests never reserve a local route-unavailable admission.
						if _, waited := budget.Stats(); waited > 0 && paused.CompareAndSwap(false, true) {
							close(waiting)
							select {
							case <-resume:
							case <-ctx.Done():
							}
						}
						c = routing.CopyCandidateForModel(c, model, override)
						if probing.Load() {
							c.Health = routing.HealthState{CoolingDown: true, Reason: "account_probe_in_progress"}
						}
						return c
					},
				})
				request := func(prompt string) (*http.Request, string) {
					body := fmt.Sprintf(`{"model":"test","stream":%t,"max_tokens":16,"messages":[{"role":"user","content":%q}]}`, streaming, prompt)
					req := httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(body))
					req.Header.Set("X-Session-Id", "admission-lifecycle-session")
					return req, body
				}
				first, _ := request("first prompt")
				first = first.WithContext(routing.WithBudget(ctx, budget))
				firstResponse := httptest.NewRecorder()
				done := make(chan struct{})
				go func() {
					defer close(done)
					h.ServeHTTP(firstResponse, first)
				}()
				t.Cleanup(func() {
					cancel()
					release()
					select {
					case <-done:
					case <-time.After(5 * time.Second):
						t.Error("owning handler did not stop")
					}
				})
				select {
				case <-waiting:
				case <-done:
					t.Fatalf("handler ended before recovery waiting: %d %s", firstResponse.Code, firstResponse.Body.String())
				case <-time.After(5 * time.Second):
					t.Fatal("handler did not enter recovery waiting")
				}
				duplicate, duplicateBody := request("changed prompt while the first request is waiting")
				_, rejection := runtime.AdmitLocalRequest(duplicate, []byte(duplicateBody))
				if rejection == nil || !rejection.Pending || sends.Load() != 0 {
					t.Fatalf("fixture did not reserve the session admission: rejection=%+v sends=%d", rejection, sends.Load())
				}
				endProbe()
				probing.Store(false)
				release()
				if outcome == "cancelled" {
					select {
					case <-upstreamStarted:
						cancel()
					case <-done:
						t.Fatal("handler ended before the cancellation upstream was reached")
					case <-time.After(5 * time.Second):
						t.Fatal("request did not reach the cancellation upstream")
					}
				}
				select {
				case <-done:
				case <-time.After(5 * time.Second):
					t.Fatal("handler did not finish after recovery or cancellation")
				}
				wantSends := int32(1)
				if outcome == "success" && (firstResponse.Code != http.StatusOK || !strings.Contains(firstResponse.Body.String(), "end_turn")) {
					t.Fatalf("recovered request failed: %d %s", firstResponse.Code, firstResponse.Body.String())
				} else if outcome == "upstream_error" && !strings.Contains(firstResponse.Body.String(), "invalid test request") {
					t.Fatalf("upstream failure was lost: %d %s", firstResponse.Code, firstResponse.Body.String())
				}
				if sends.Load() != wantSends {
					t.Fatalf("unexpected upstream sends after %s: got %d want %d", outcome, sends.Load(), wantSends)
				}
				// Recreate the same unavailable route without replacing the runtime.
				// A leaked admission must remain observable even after a successful send.
				probing.Store(true)
				next, nextBody := request("next prompt after the first request ended")
				admitted, rejection := runtime.AdmitLocalRequest(next, []byte(nextBody))
				if rejection != nil {
					t.Fatalf("handler retained the session admission after %s: %+v", outcome, rejection)
				}
				// This ticket belongs to the explicit probe, after the handler-release assertion.
				runtime.ReleaseLocalRequest(admitted.Context())
				endProbe()
				probing.Store(false)
				retry, _ := request("next prompt after the first request ended")
				retryResponse := httptest.NewRecorder()
				h.ServeHTTP(retryResponse, retry)
				if retryResponse.Code != http.StatusOK || !strings.Contains(retryResponse.Body.String(), "end_turn") || sends.Load() != wantSends+1 {
					t.Fatalf("same-session retry failed: status=%d body=%s sends=%d", retryResponse.Code, retryResponse.Body.String(), sends.Load())
				}
			})
		}
	}
}
