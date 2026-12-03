package routing

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const maxLocalFailures = 256

type localRequestKey struct{}
type localRequest struct {
	key             [32]byte
	scopeKey        [32]byte
	scopeGeneration uint64
	admissionID     uint64
}

type localAdmission struct {
	id         uint64
	generation uint64
	expires    time.Time
	rejection  LocalRejection
}

// LocalRejection contains only local scheduling evidence, never an upstream
// response. Repeated requests refer to the first recorded failure.
type LocalRejection struct {
	Reason        string
	Detail        string
	RequestID     string
	RetryAt       time.Time
	Repeated      bool
	ScopeRepeated bool
	Pending       bool
	Retryable     bool
}

func (f *LocalRejection) Write(w http.ResponseWriter) {
	seconds := max(1, int(time.Until(f.RetryAt).Seconds()+0.999))
	w.Header().Set("Retry-After", strconv.Itoa(seconds))
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	// A timed gate is a temporary service failure, not an invalid request.
	// Clients can retry it while the local gate still prevents upstream sends.
	status := http.StatusBadRequest
	if f.Retryable {
		status = http.StatusServiceUnavailable
	}
	w.WriteHeader(status)
	message := f.Reason
	if f.Detail != "" && f.Detail != f.Reason {
		message += ": " + f.Detail
	}
	if f.ScopeRepeated {
		message += fmt.Sprintf("；此会话的该模型路由冷却中，请在 %d 秒后重试（首次记录 %s）", seconds, f.RequestID)
	} else if f.Repeated {
		message += fmt.Sprintf("；相同请求冷却中，请在 %d 秒后重试（首次记录 %s）", seconds, f.RequestID)
	} else if f.Pending {
		message += fmt.Sprintf("；同一会话的调度失败请求正在处理中，请在 %d 秒后重试", seconds)
	}
	_, _ = io.WriteString(w, message)
}

type localFailure struct {
	rejection   LocalRejection
	generation  uint64
	evaluations []CandidateEvaluation
}

func (r *ProfileRuntime) updateLocalFailureConfigLocked(config *RuntimeConfig) {
	// Periodic quota/health observations must not reset a failure window. Those
	// gates are rechecked on lookup; only routing configuration invalidates it.
	candidates := append([]DispatchCandidate(nil), config.Candidates...)
	for i := range candidates {
		candidates[i].Balance = nil
		candidates[i].Health = HealthState{}
		candidates[i].Quota = QuotaView{}
		candidates[i].Load = LoadView{MaxConcurrent: candidates[i].Load.MaxConcurrent}
	}
	identity, _ := json.Marshal([]any{config.Profiles, candidates, config.Catalog, config.Provider, config.RuleDefaults, configurationFailureDetail(config.LoadError)})
	resourceHash := sha256.Sum256(identity)
	config.generation = r.config.generation
	if resourceHash != r.resourceHash {
		config.generation++
		r.localFailures = nil
		r.localScopeFailures = nil
		r.localAdmissions = nil
		r.resourceHash = resourceHash
	}
}

// Only recognizable database diagnostics cross into request history. Arbitrary
// store errors may contain values or credentials; those stay in application logs.
var schemaFailure = regexp.MustCompile(`(?i)\bno such (?:column|table): [a-z_][a-z0-9_.]*`)

func configurationFailureDetail(err error) string {
	if err == nil {
		return ""
	}
	if match := schemaFailure.FindString(err.Error()); match != "" {
		return "调度配置加载失败：" + match + "。应用版本与数据库结构不兼容，请使用与当前数据库匹配的版本。"
	}
	return "调度配置加载失败，请查看应用日志中的加载错误；修复配置后重试。"
}

// AdmitLocalRequest runs before tracking starts. Repeated identical requests
// and requests for an already unavailable route set are blocked before they
// create another request trace. Request content is used only to derive hashes.
func (r *ProfileRuntime) AdmitLocalRequest(request *http.Request, body []byte) (*http.Request, *LocalRejection) {
	if r == nil {
		return request, nil
	}
	identity := localRequestIdentity(request, true)
	// Normalize JSON formatting/key order without changing numbers or the
	// request bytes that will actually be forwarded.
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	var value any
	if decoder.Decode(&value) == nil {
		var extra any
		if decoder.Decode(&extra) == io.EOF {
			if canonical, err := json.Marshal(value); err == nil {
				body = canonical
			}
		}
	}
	hash := sha256.New()
	_ = json.NewEncoder(hash).Encode(identity)
	_, _ = hash.Write(body)
	var key [32]byte
	copy(key[:], hash.Sum(nil))
	now := r.now()
	if rejection := r.cachedLocalFailure(key, false, now); rejection != nil {
		return request, rejection
	}
	route, scopeKey, hasScope := r.localRequestScope(request, body)
	if hasScope {
		if rejection := r.cachedLocalFailure(scopeKey, true, now); rejection != nil {
			return request, rejection
		}
	}
	ticket := localRequest{key: key, scopeKey: scopeKey, scopeGeneration: route.generation}
	if hasScope && route.preflight {
		preview := r.Preview(request.Context(), 0, route.model, route.streaming, route.turn)
		if preview.state != nil && preview.state.generation == route.generation && preview.Error == "route_unavailable" {
			admissionID, rejection := r.reserveLocalRequestScope(scopeKey, preview, now)
			if rejection != nil {
				return request, rejection
			}
			ticket.admissionID = admissionID
		}
	}
	return request.WithContext(context.WithValue(request.Context(), localRequestKey{}, ticket)), nil
}

func localRequestIdentity(request *http.Request, includeTurnHeaders bool) []string {
	host, _, err := net.SplitHostPort(request.RemoteAddr)
	if err != nil {
		host = request.RemoteAddr
	}
	identity := []string{CallerScope(request.Context()), host, request.Method, request.URL.RequestURI()}
	headers := []string{"Authorization", "X-Api-Key", "ChatGPT-Account-ID", "OpenAI-Organization", "OpenAI-Project", "User-Agent", "Content-Type", "Anthropic-Version", "Anthropic-Beta", "OpenAI-Beta", "X-Session-Id", "X-Branch-Id", "X-Claude-Session-Id", "X-Codex-Session-Id", "Session_id", "Conversation_id"}
	if includeTurnHeaders {
		headers = append(headers, "X-Claude-Turn-Id", "X-Claude-Prompt-Id", "X-Codex-Turn-Id", "X-Codex-Prompt-Id", "X-Claude-User-Message-ID", "X-Codex-User-Message-ID")
	}
	for _, name := range headers {
		identity = append(identity, name, strings.Join(request.Header.Values(name), "\x00"))
	}
	return identity
}

type localRequestShape struct {
	Model  string `json:"model"`
	Stream *bool  `json:"stream"`
}

type localRequestRoute struct {
	model      string
	streaming  bool
	turn       TurnInput
	generation uint64
	preflight  bool
}

func (r *ProfileRuntime) localRequestScope(request *http.Request, body []byte) (localRequestRoute, [32]byte, bool) {
	var shape localRequestShape
	if request.URL.Path == "/v1/messages/count_tokens" || json.Unmarshal(body, &shape) != nil || strings.TrimSpace(shape.Model) == "" {
		return localRequestRoute{}, [32]byte{}, false
	}
	config := r.snapshot()
	if config.Provider != "claude" && config.Provider != "codex" {
		return localRequestRoute{}, [32]byte{}, false
	}
	profile, exists := runtimeProfile(config, 0)
	if !exists || profile.Provider != config.Provider || profile.ID == 0 {
		return localRequestRoute{}, [32]byte{}, false
	}
	streaming := false
	if shape.Stream != nil {
		streaming = *shape.Stream
	} else {
		streaming = strings.Contains(strings.ToLower(request.Header.Get("Accept")), "text/event-stream") || strings.EqualFold(request.Header.Get("stream"), "true")
		if config.Provider == "claude" {
			streaming = streaming || strings.Contains(strings.ToLower(request.Header.Get("Cache-Control")), "no-cache")
		}
	}
	turn := ResolveTurn(request.Context(), request.Header, body, config.Provider)
	decision := applyRuleDefaults(profile, ResolveDecision(profile, shape.Model, streaming), config.RuleDefaults)
	route, _ := json.Marshal(struct {
		Generation uint64
		Provider   string
		ProfileID  int64
		Model      string
		Streaming  bool
		Decision   DispatchDecision
	}{config.generation, config.Provider, profile.ID, shape.Model, streaming, decision})
	identity := localRequestIdentity(request, false)
	identity = append(identity, "routing_generation", strconv.FormatUint(config.generation, 10), "model", shape.Model, "stream", strconv.FormatBool(streaming), "conversation", turn.ConversationID, "branch", turn.BranchID)
	hash := sha256.New()
	_ = json.NewEncoder(hash).Encode(identity)
	_, _ = hash.Write(route)
	var key [32]byte
	copy(key[:], hash.Sum(nil))
	preflight := false
	for _, candidate := range config.Candidates {
		if candidate.Provider != config.Provider || !candidate.Enabled {
			continue
		}
		if config.PrepareCandidate != nil {
			candidate = config.PrepareCandidate(candidate, shape.Model, "")
		} else {
			candidate = CopyCandidateForModel(candidate, shape.Model, "")
		}
		if candidate.Health.RepairRequired || candidate.Health.CoolingDown && (candidate.Health.Until.IsZero() || r.now().Before(candidate.Health.Until)) {
			preflight = true
			break
		}
	}
	return localRequestRoute{model: shape.Model, streaming: streaming, turn: turn, generation: config.generation, preflight: preflight}, key, true
}

func (r *ProfileRuntime) cachedLocalFailure(key [32]byte, scoped bool, now time.Time) *LocalRejection {
	r.mu.Lock()
	config := r.config
	failures := r.localFailures
	if scoped {
		failures = r.localScopeFailures
	}
	entry, exists := failures[key]
	if exists && (entry.generation != config.generation || !scoped && !now.Before(entry.rejection.RetryAt)) {
		delete(failures, key)
		exists = false
	}
	r.mu.Unlock()
	if !exists {
		return nil
	}
	if !r.localFailureRecovered(config, entry, now) {
		r.mu.Lock()
		current := r.config.generation == entry.generation
		if current {
			if scoped {
				if active, ok := r.localScopeFailures[key]; ok && active.rejection.RequestID == entry.rejection.RequestID {
					rejection := active.rejection
					rejection.Repeated = true
					rejection.ScopeRepeated = true
					if !now.Before(rejection.RetryAt) {
						rejection.RetryAt = now.Add(config.CooldownPolicy.normalized().Initial)
					}
					r.mu.Unlock()
					return &rejection
				}
			} else if active, ok := r.localFailures[key]; ok && active.rejection.RequestID == entry.rejection.RequestID {
				rejection := active.rejection
				rejection.Repeated = true
				r.mu.Unlock()
				return &rejection
			}
		}
		r.mu.Unlock()
		return nil
	}
	r.mu.Lock()
	if scoped {
		if active, ok := r.localScopeFailures[key]; ok && active.rejection.RequestID == entry.rejection.RequestID {
			delete(r.localScopeFailures, key)
		}
	} else if active, ok := r.localFailures[key]; ok && active.rejection.RequestID == entry.rejection.RequestID {
		delete(r.localFailures, key)
	}
	r.mu.Unlock()
	return nil
}

func (r *ProfileRuntime) reserveLocalRequestScope(key [32]byte, plan DispatchPlan, now time.Time) (uint64, *LocalRejection) {
	rejection := localPlanRejection(plan, "route_unavailable")
	r.mu.Lock()
	defer r.mu.Unlock()
	if plan.state == nil || r.config.generation != plan.state.generation {
		return 0, nil
	}
	if r.localAdmissions == nil {
		r.localAdmissions = make(map[[32]byte]localAdmission)
	}
	if existing, exists := r.localScopeFailures[key]; exists {
		if existing.generation == r.config.generation {
			duplicate := existing.rejection
			duplicate.Repeated = true
			duplicate.ScopeRepeated = true
			if !now.Before(duplicate.RetryAt) {
				duplicate.RetryAt = now.Add(r.config.CooldownPolicy.normalized().Initial)
			}
			return 0, &duplicate
		}
		delete(r.localScopeFailures, key)
	}
	for admissionKey, active := range r.localAdmissions {
		if active.generation != r.config.generation || !now.Before(active.expires) {
			delete(r.localAdmissions, admissionKey)
		}
	}
	if len(r.localAdmissions) >= maxLocalFailures {
		var oldest [32]byte
		var expires time.Time
		for admissionKey, active := range r.localAdmissions {
			if expires.IsZero() || active.expires.Before(expires) {
				oldest, expires = admissionKey, active.expires
			}
		}
		delete(r.localAdmissions, oldest)
	}
	if active, exists := r.localAdmissions[key]; exists {
		if active.generation == r.config.generation && now.Before(active.expires) {
			pending := active.rejection
			pending.Pending = true
			return 0, &pending
		}
		delete(r.localAdmissions, key)
	}
	r.localAdmissionSeq++
	if r.localAdmissionSeq == 0 {
		r.localAdmissionSeq++
	}
	expires := now.Add(10 * time.Minute)
	r.localAdmissions[key] = localAdmission{id: r.localAdmissionSeq, generation: r.config.generation, expires: expires, rejection: rejection}
	return r.localAdmissionSeq, nil
}

// ReleaseLocalRequest clears a pending route-unavailable admission when the
// owning request completes without storing a local failure.
func (r *ProfileRuntime) ReleaseLocalRequest(ctx context.Context) {
	if r == nil {
		return
	}
	ticket, ok := ctx.Value(localRequestKey{}).(localRequest)
	if !ok || ticket.admissionID == 0 {
		return
	}
	r.mu.Lock()
	if active, exists := r.localAdmissions[ticket.scopeKey]; exists && active.id == ticket.admissionID {
		delete(r.localAdmissions, ticket.scopeKey)
	}
	r.mu.Unlock()
}

// Recheck dynamic health/admission without reserving candidates, advancing the
// scheduler, or sending a probe. A manual recovery can open the gate early.
func (r *ProfileRuntime) localFailureRecovered(config RuntimeConfig, entry localFailure, now time.Time) bool {
	for _, evaluation := range entry.evaluations {
		if evaluation.Reason == "candidate_duplicate" || strings.HasPrefix(evaluation.Reason, "state_") {
			continue
		}
		candidate, exists := recoveryResource(config, evaluation.Candidate)
		if !exists || config.Supports != nil && !config.Supports(candidate, candidate.Identity().Model) {
			continue
		}
		if candidateEligibility(candidate, r.scheduler.Load(candidate, now), applicableQuota(candidate, now), now) != "" {
			continue
		}
		if config.CheckAdmission == nil || config.CheckAdmission(candidate) == "" {
			return true
		}
	}
	return false
}

func (p *DispatchPlan) FailureDetail() string {
	if p.failureDetail != "" {
		return p.failureDetail
	}
	return p.Error
}

func localPlanRejection(plan DispatchPlan, reason string) LocalRejection {
	runtime := plan.state.runtime
	now := runtime.now()
	config := runtime.snapshot()
	until := now.Add(config.CooldownPolicy.normalized().Initial)
	var recovery time.Time
	for _, evaluation := range plan.Evaluations {
		candidate := evaluation.Candidate
		if !candidate.Enabled || candidate.Health.RepairRequired || evaluation.Reason == "candidate_duplicate" || strings.HasPrefix(evaluation.Reason, "state_") {
			continue
		}
		if blockage := evaluation.Blockage; blockage != nil && blockage.Recovery == "automatic" && blockage.RecoverAt != nil && blockage.RecoverAt.After(now) {
			if recovery.IsZero() || blockage.RecoverAt.Before(recovery) {
				recovery = *blockage.RecoverAt
			}
		}
		if at := candidate.Health.Until; candidate.Health.CoolingDown && (evaluation.Reason == "cooldown" || evaluation.Reason == "account_cooling_down") && at.After(now) && (recovery.IsZero() || at.Before(recovery)) {
			recovery = at
		}
	}
	if !recovery.IsZero() {
		until = recovery
	}
	return LocalRejection{
		Reason: reason, Detail: plan.FailureDetail(), RequestID: plan.RequestID,
		RetryAt: until, Retryable: !recovery.IsZero() && (reason == "route_unavailable" || reason == StopRecoveryOutsideBudget),
	}
}

// RejectLocal remembers only terminal pre-send scheduling failures. A real
// upstream attempt, cancellation, or successful response is never deduplicated.
func (p *DispatchPlan) RejectLocal(reason string) *LocalRejection {
	if p == nil || p.Preview || p.state == nil {
		return nil
	}
	attempts, _ := p.Budget.Stats()
	if attempts != 0 || reason == "client_cancelled" {
		return nil
	}
	switch reason {
	case "routing_config_unavailable", "routing_profile_missing", "route_unavailable", "recovery_outside_budget":
	default:
		return nil
	}
	r := p.state.runtime
	now := r.now()
	rejection := localPlanRejection(*p, reason)
	p.state.mu.Lock()
	if p.state.successful || p.state.responseStarted {
		p.state.mu.Unlock()
		return nil
	}
	ticket, generation := p.state.localRequest, p.state.generation
	p.state.mu.Unlock()
	if ticket == nil {
		return &rejection
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if generation != r.config.generation {
		return &rejection
	}
	if r.localFailures == nil {
		r.localFailures = make(map[[32]byte]localFailure)
	}
	for key, entry := range r.localFailures {
		if !now.Before(entry.rejection.RetryAt) {
			delete(r.localFailures, key)
		}
	}
	if old, exists := r.localFailures[ticket.key]; exists && old.generation == generation && now.Before(old.rejection.RetryAt) {
		// Concurrent completions must not move the original deadline forward.
		return &rejection
	}
	if len(r.localFailures) >= maxLocalFailures {
		var oldest [32]byte
		var at time.Time
		for key, entry := range r.localFailures {
			if at.IsZero() || entry.rejection.RetryAt.Before(at) {
				oldest, at = key, entry.rejection.RetryAt
			}
		}
		delete(r.localFailures, oldest)
	}
	r.localFailures[ticket.key] = localFailure{rejection: rejection, generation: generation, evaluations: append([]CandidateEvaluation(nil), p.Evaluations...)}
	if ticket.admissionID != 0 {
		if active, exists := r.localAdmissions[ticket.scopeKey]; exists && active.id == ticket.admissionID {
			delete(r.localAdmissions, ticket.scopeKey)
		}
	}
	if (reason == "route_unavailable" || reason == StopRecoveryOutsideBudget) && ticket.scopeKey != ([32]byte{}) && ticket.scopeGeneration == generation {
		if r.localScopeFailures == nil {
			r.localScopeFailures = make(map[[32]byte]localFailure)
		}
		for key, entry := range r.localScopeFailures {
			if !now.Before(entry.rejection.RetryAt) {
				delete(r.localScopeFailures, key)
			}
		}
		if len(r.localScopeFailures) >= maxLocalFailures {
			var oldest [32]byte
			var at time.Time
			for key, entry := range r.localScopeFailures {
				if at.IsZero() || entry.rejection.RetryAt.Before(at) {
					oldest, at = key, entry.rejection.RetryAt
				}
			}
			delete(r.localScopeFailures, oldest)
		}
		r.localScopeFailures[ticket.scopeKey] = localFailure{rejection: rejection, generation: generation, evaluations: append([]CandidateEvaluation(nil), p.Evaluations...)}
	}
	return &rejection
}
