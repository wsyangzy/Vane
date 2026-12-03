package handlers

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/wsyangzy/Vane/internal/config"
	"github.com/wsyangzy/Vane/internal/providers/claude/proxy/endpoint"
	"github.com/wsyangzy/Vane/internal/providers/claude/proxy/subscription"
	"github.com/wsyangzy/Vane/internal/routing"
	"github.com/wsyangzy/Vane/internal/tracking"
)

// RegularHandler 常规请求处理器
// 负责处理所有常规请求，包含错误恢复机制和生命周期管理
type RegularHandler struct {
	config                   *config.Config
	endpointManager          *endpoint.Manager
	forwarder                *Forwarder
	usageTracker             *tracking.UsageTracker
	responseProcessor        ResponseProcessor
	tokenAnalyzer            TokenAnalyzer
	retryHandler             RetryHandler
	errorRecovery            ErrorRecoveryManager
	retryManagerFactory      RetryManagerFactory
	suspensionManagerFactory SuspensionManagerFactory
	privacyFilter            PrivacyFilter
	// 🔧 [修复] 共享SuspensionManager实例，确保全局挂起限制生效
	sharedSuspensionManager SuspensionManager
}

// NewRegularHandler 创建新的RegularHandler实例
func NewRegularHandler(
	cfg *config.Config,
	endpointManager *endpoint.Manager,
	forwarder *Forwarder,
	usageTracker *tracking.UsageTracker,
	responseProcessor ResponseProcessor,
	tokenAnalyzer TokenAnalyzer,
	retryHandler RetryHandler,
	errorRecovery ErrorRecoveryManager,
	retryManagerFactory RetryManagerFactory,
	suspensionManagerFactory SuspensionManagerFactory,
	// 🔧 [Critical修复] 直接接受共享的SuspensionManager实例
	sharedSuspensionManager SuspensionManager,
) *RegularHandler {
	return &RegularHandler{
		config:                   cfg,
		endpointManager:          endpointManager,
		forwarder:                forwarder,
		usageTracker:             usageTracker,
		responseProcessor:        responseProcessor,
		tokenAnalyzer:            tokenAnalyzer,
		retryHandler:             retryHandler,
		errorRecovery:            errorRecovery,
		retryManagerFactory:      retryManagerFactory,
		suspensionManagerFactory: suspensionManagerFactory,
		// 🔧 [Critical修复] 使用传入的共享SuspensionManager实例
		// 确保常规请求与流式请求共享同一个全局挂起计数器
		sharedSuspensionManager: sharedSuspensionManager,
	}
}

func (rh *RegularHandler) SetPrivacyFilter(filter PrivacyFilter) {
	rh.privacyFilter = filter
}

// getDefaultStatusCodeForFinalStatus 上游没给出状态码时的兜底。
// 只有两种取值：客户端自己断开记 499（这是反代对客户端的直接观察，不是在替提供商发言），
// 其余一律 502——上游没响应过，网关拿不到响应就是 502 的字面语义。
//
// 不再按本地的错误分类反推 401/429/400。那是在伪造提供商从未返回过的响应码：
// 在请求追踪里和真实响应长得一模一样，会把人引去查根本不存在的密钥或限流问题。
func getDefaultStatusCodeForFinalStatus(finalStatus string) int {
	if finalStatus == "cancelled" {
		return 499 // nginx 风格的客户端取消码
	}
	return http.StatusBadGateway
}

// HandleRegularRequestUnified 统一常规请求处理
// 实现与StreamingHandler相同的重试循环模式，应用所有Critical修复
func (rh *RegularHandler) HandleRegularRequestUnified(ctx context.Context, w http.ResponseWriter, r *http.Request, bodyBytes []byte, lifecycleManager RequestLifecycleManager) {
	// 使用默认参数调用完整版本
	rh.HandleRegularRequestUnifiedWithRetry(ctx, w, r, bodyBytes, lifecycleManager, nil, nil, 0)
}

// HandleRegularRequestUnifiedWithRetry 带重试状态的统一常规请求处理
// triedChannels: 已尝试的渠道（用于跨渠道故障转移时避免回访）
// triedEndpoints: 已尝试的端点（用于渠道内故障转移时避免回访）
// loopCount: 当前循环重试轮数（用于限制最大循环次数）
func (rh *RegularHandler) HandleRegularRequestUnifiedWithRetry(ctx context.Context, w http.ResponseWriter, r *http.Request, bodyBytes []byte, lifecycleManager RequestLifecycleManager, triedChannels map[string]struct{}, triedEndpoints map[string]struct{}, loopCount int) {
	connID := lifecycleManager.GetRequestID()
	turnFailureKey := requestTurnFailureCacheKey(r, bodyBytes)
	ctx = endpoint.ContextWithTurnFailureKey(ctx, turnFailureKey)
	bodies, err := applyPrivacyFilter(ctx, rh.privacyFilter, r, "claude", bodyBytes, lifecycleManager)
	if err != nil {
		// 隐私策略拒绝：短路返回，不进入下面的重试与故障转移循环
		if policyErr := AsPrivacyPolicyError(err); policyErr != nil {
			lifecycleManager.FailRequest(PrivacyFailureReason(policyErr), policyErr.Message)
			WritePrivacyPolicyErrorResponse(w, policyErr)
			return
		}
		lifecycleManager.FailRequest("privacy_filter_failed", err.Error())
		WriteUpstreamErrorResponse(w, nil, err.Error(), http.StatusInternalServerError)
		return
	}
	// bodyBytes 只用于路由决策与模型能力判断（只读 model 等协议字段，不外发）；
	// 实际发送时使用本请求统一的隐私处理结果。
	// 处理器实例跨请求共享，按请求的正文集合经 ctx 传递
	ctx = contextWithPrivacyBodies(ctx, bodies)
	w, finishPrivacy := bodies.result.WrapResponse(w)
	defer finishPrivacy()
	bodyBytes = bodies.result.Body

	slog.Info(fmt.Sprintf("🔄 [常规架构] [%s] 使用unified v3架构", connID))

	// 🔧 [P5.3] 初始化全局重试预算
	// 避免三层重试结构导致的最坏 50+ 次重试 + 客户端 socket 失效
	lifecycleManager.InitRetryBudget(
		rh.config.Retry.MaxTotalAttempts,
		rh.config.Retry.MaxTotalDuration,
	)

	// 🔧 [P5.3] 全局重试预算检查 - 在每次进入重试循环前检查
	if exhausted, reason := lifecycleManager.CheckRetryBudget(); exhausted {
		slog.Warn(fmt.Sprintf("⏰ [全局重试预算耗尽] [%s] %s", connID, reason))
		lifecycleManager.FailRequest(reason, "")
		WriteUpstreamErrorResponse(w, nil, reason, http.StatusGatewayTimeout)
		return
	}

	// 追踪最后一次端点错误，用于最终失败时输出提供商原始响应
	var lastErr error
	var lastAdmissionErr error

	// 请求级路由（模型规则 > 非流改道）：命中后只按阶段尝试目标，不读写全局激活渠道
	route := planClaudeRoute(rh.endpointManager, r, bodyBytes, false, connID, rh.forwarder.states)
	if subRoute := planSubscriptionRoute(rh.endpointManager, r, bodyBytes); subRoute != nil {
		route = subRoute
	}
	ctx = profileRouteContext(ctx, route, r)
	defer route.endProfile()
	route.preferPool(rh.forwarder, bodyBytes)
	route.initBudget(rh.config.Retry)
	route.watchSubscription(ctx, rh.forwarder)
	if route != nil {
		route.onUpdate = lifecycleManager.SetRouteSnapshot
	}
	defer func() {
		if route != nil {
			lifecycleManager.SetRouteSnapshot(route.stageSnapshotJSON())
		}
	}()

	// 创建管理器 - 修复依赖注入
	retryMgr := rh.retryManagerFactory.NewRetryManager()
	errorRecovery := rh.errorRecovery

	// 方案B：本次请求链路内"渠道间故障转移"不回访已尝试渠道，避免冷却结束后循环
	// 支持从外部传入已尝试状态（递归调用时保持状态）
	if triedChannels == nil {
		triedChannels = make(map[string]struct{}, 4)
	}
	if triedEndpoints == nil {
		triedEndpoints = make(map[string]struct{}, 8)
	}

	// 外层循环处理组切换逻辑
	for {
		var candidates, rawEndpoints, endpoints []*endpoint.Endpoint
		var modelBlocked, quotaBlocked bool
		if route != nil {
			// 路由阶段：只在该阶段的渠道内选端点，目标声明了凭证分组时只取该分组
			endpoints, quotaBlocked = routeStageEndpoints(ctx, rh.forwarder, rh.usageTracker, rh.endpointManager, route, bodyBytes, triedEndpoints)
		} else {
			// 获取端点时排除已尝试的端点
			if len(triedEndpoints) == 0 {
				// 首次获取，不排除任何端点
				candidates = retryMgr.GetHealthyEndpoints(ctx)
			} else {
				// 后续获取，排除已尝试的端点
				candidates = retryMgr.GetHealthyEndpointsExcluding(ctx, stringSetKeys(triedEndpoints))
			}
			rawEndpoints = filterClaudeModelEndpoints(rh.forwarder, candidates, bodyBytes)
			modelBlocked = len(rawEndpoints) == 0 && len(candidates) > 0
			endpoints, quotaBlocked = filterCredentialGroupDailyCostLimits(ctx, rh.usageTracker, rawEndpoints)
		}

		if len(endpoints) == 0 {
			if route != nil {
				// 当前阶段没有可用端点：直接进入下一阶段
				route.quotaBlocked = route.quotaBlocked || quotaBlocked
				if route.advance() {
					continue
				}
				rh.writeRouteExhausted(w, r, lifecycleManager, stringSetKeys(triedEndpoints), lastErr, route, connID)
				return
			}
			if quotaBlocked && len(rawEndpoints) > 0 {
				currentChannel := endpointRouteName(rawEndpoints[0])
				if currentChannel != "" {
					triedChannels[currentChannel] = struct{}{}
				}
				newChannel, failoverErr := rh.endpointManager.TriggerChannelSwitchWithoutFailure(
					currentChannel,
					stringSetKeys(triedChannels),
				)
				if failoverErr == nil && newChannel != "" {
					slog.Info("[Claude 分组限额触发渠道间故障转移]",
						"request_id", connID,
						"from_channel", currentChannel,
						"to_channel", newChannel,
					)
					continue
				}
				lifecycleManager.FailRequest("daily_cost_limit_exceeded", "")
				WriteUpstreamErrorResponse(w, nil, "daily_cost_limit_exceeded", http.StatusTooManyRequests)
				return
			}
			if modelBlocked {
				currentChannel := endpointRouteName(candidates[0])
				if currentChannel != "" {
					triedChannels[currentChannel] = struct{}{}
				}
				// 模型能力是静态配置而非故障：只在本次请求内借用支持该模型的渠道，
				// 不切换全局激活渠道——后台请求用了别的模型，不应把主会话的渠道切走。
				if capabilityRoute := planModelCapabilityRoute(rh.forwarder, rh.endpointManager, bodyBytes, currentChannel, triedChannels, triedEndpoints); capabilityRoute != nil {
					slog.Info("[Claude 模型能力不匹配，本次请求改道]", "request_id", connID, "from_channel", currentChannel, "to_channel", capabilityRoute.current().channel)
					route = capabilityRoute
					continue
				}
				// 这是 Relay 自己的路由决策，不是上游响应：追踪里不记任何状态码，给客户端的码只是协议必需。
				// 选 400 而非 503：Claude Code 对 5xx 会按 CLAUDE_CODE_MAX_RETRIES（默认 10）自行重试，
				// 一次后台非流式调用会被放大成 11 条无效记录；400 在 SDK 与 Claude Code 里都是不可重试错误。
				// 模型能力是静态配置，重试永远不会改变结果。
				lifecycleManager.FailRequest("no_supported_model_endpoint", "")
				WriteUpstreamErrorResponse(w, nil, "no_supported_model_endpoint", http.StatusBadRequest)
				return
			}
			noHealthyErr := fmt.Errorf("no healthy endpoints available")
			lifecycleManager.HandleError(noHealthyErr)
			lifecycleManager.FailRequest("no_healthy_endpoints", "")
			WriteUpstreamErrorResponse(w, nil, "no_healthy_endpoints", http.StatusServiceUnavailable)
			return
		}

		// 记录当前尝试的渠道（用于方案B：后续跨渠道故障转移时不回访）
		currentChannel := endpointRouteName(endpoints[0])
		if currentChannel != "" {
			triedChannels[currentChannel] = struct{}{}
		}
		if route != nil {
			lifecycleManager.SetRouteSnapshot(route.stageSnapshotJSON())
			slog.Info("[Claude 路由阶段]", "request_id", connID, "kind", route.kind, "target", route.current().index, "channel", route.current().channel, "endpoints", len(endpoints))
		}

		// 内层循环处理端点重试
		groupSwitchNeeded := false
		for i, ep := range endpoints {
			// 记录已尝试的端点（确保严格优先级转移，不回退）
			epKey := endpoint.EndpointKeyForConfig(ep.Config)
			if _, alreadyTried := triedEndpoints[epKey]; alreadyTried && route == nil {
				continue
			}
			// 路由阶段之间共享全局重试预算：预算耗尽即停止，不再进入后续目标
			if exhausted, reason := checkRouteBudget(route, lifecycleManager); exhausted {
				slog.Warn(fmt.Sprintf("⏰ [全局重试预算耗尽] [%s] %s", connID, reason))
				rh.writeRegularTerminalFailure(w, r, lifecycleManager, stringSetKeys(triedEndpoints), lastErr, retryBudgetStopReason(route, lifecycleManager), http.StatusGatewayTimeout, route)
				return
			}
			triedEndpoints[epKey] = struct{}{}
			if route != nil {
				route.initBudget(rh.config.Retry)
				route.onUpdate = lifecycleManager.SetRouteSnapshot
			}

			routeGroup := endpointRouteName(ep)
			lifecycleManager.SetEndpoint(ep.Config.Name, endpointDisplayGroupName(ep), ep.Config.Channel)
			lifecycleManager.UpdateStatus("forwarding", i, 0)

			// 🔧 [端点上下文修复] 立即设置端点信息到请求上下文，确保所有分支（成功/失败/取消）的日志都能正确记录端点
			*r = *r.WithContext(context.WithValue(r.Context(), "selected_endpoint", ep.Config.Name))

		attemptLoop:
			for attempt := 1; attempt <= retryMgr.GetMaxAttempts(); attempt++ {
				// 检查取消
				select {
				case <-ctx.Done():
					lifecycleManager.CancelRequest("client disconnected", nil)

					// 🔧 [HTTP状态码修复] 设置最终状态码到请求上下文，而不是WriteHeader
					statusCode := getDefaultStatusCodeForFinalStatus("cancelled") // 返回499
					*r = *r.WithContext(context.WithValue(r.Context(), "final_status_code", statusCode))
					rh.endpointManager.ClearEndpointsRequestFailure(stringSetKeys(triedEndpoints))
					http.Error(w, "Client closed request", statusCode)
					return
				default:
				}

				if exhausted, reason := lifecycleManager.CheckRetryBudget(); exhausted {
					if route != nil {
						route.budget.Stop(reason)
						route.publishSnapshot()
					}
					rh.writeRegularTerminalFailure(w, r, lifecycleManager, stringSetKeys(triedEndpoints), lastErr, retryBudgetStopReason(route, lifecycleManager), http.StatusGatewayTimeout, route)
					return
				}
				attemptCtx, admission, admitErr := rh.forwarder.admitSubscription(route.profileStageContext(ctx), ep, route.candidate(rh.forwarder, ep, bodyBytes).Model)
				if admitErr != nil {
					lastAdmissionErr = admitErr
					recordAdmissionSkip(lifecycleManager, admitErr)
					if route != nil {
						route.ledger.Skip(route.candidate(rh.forwarder, ep, bodyBytes), admitErr.Error())
						route.publishSnapshot()
					}
					break
				}
				defer admission.Finish(0, nil, nil, false)
				defer routing.PoolAttemptFromContext(attemptCtx).Finish(false)
				defer finishProfileAttempt(attemptCtx, nil)
				if err := beginRouteAttempt(ctx, route); err != nil {
					rh.writeRegularTerminalFailure(w, r, lifecycleManager, stringSetKeys(triedEndpoints), lastErr, retryBudgetStopReason(route, lifecycleManager), http.StatusGatewayTimeout, route)
					return
				}
				var attemptCandidate routing.Candidate
				if route != nil {
					attemptCandidate = route.candidate(rh.forwarder, ep, bodyBytes)
					route.ledger.Begin(attemptCandidate)
					lifecycleManager.SetRouteSnapshot(route.stageSnapshotJSON())
				}
				// 🔢 [关键修复] 每次尝试开始时增加全局计数 - 确保生命周期和重试策略正确
				globalAttemptCount := lifecycleManager.IncrementAttempt()

				// 执行请求
				resp, err := rh.executeRequest(attemptCtx, r, bodyBytes, ep, lifecycleManager, route)
				if err != nil {
					finishProfileAttempt(attemptCtx, err)
				}
				if err != nil && ctx.Err() != nil {
					lifecycleManager.CancelRequest("client disconnected", nil)

					// 🔧 [HTTP状态码修复] 设置最终状态码到请求上下文，而不是WriteHeader
					statusCode := getDefaultStatusCodeForFinalStatus("cancelled") // 返回499
					*r = *r.WithContext(context.WithValue(r.Context(), "final_status_code", statusCode))
					rh.endpointManager.ClearEndpointsRequestFailure(stringSetKeys(triedEndpoints))
					http.Error(w, "Client closed request", statusCode)
					return
				}

				if err == nil && IsSuccessStatus(resp.StatusCode) {
					if route != nil && rh.forwarder.states != nil {
						resp.Body = routing.CaptureResponse(resp.Body, func(data []byte) {
							rh.forwarder.observeRoutedState(ctx, r, attemptCandidate, data)
						})
					}
					// ✅ [重试决策] 成功请求的决策日志 - 保持监控完整性
					slog.Info(fmt.Sprintf("✅ [重试决策] 请求成功完成 request_id=%s endpoint=%s attempt=%d reason=请求成功完成",
						connID, ep.Config.Name, attempt))

					lifecycleManager.UpdateStatus("processing", globalAttemptCount, resp.StatusCode)
					rh.processSuccessResponse(ctx, w, resp, lifecycleManager, ep, r)
					return
				}

				// 构造HTTP状态码错误：保留提供商原始响应体用于透传
				if err == nil && resp != nil && !IsSuccessStatus(resp.StatusCode) {
					// 先读取原始错误体一份给 Token 解析器，再统一构造可读的 EndpointError。
					respBodyBytes, readErr := io.ReadAll(io.LimitReader(resp.Body, maxUpstreamErrorBodyBytes))
					if readErr != nil {
						slog.Warn(fmt.Sprintf("⚠️ [错误响应体读取失败] [%s] 端点: %s, Read错误: %v",
							connID, ep.Config.Name, readErr))
					}
					if closeErr := resp.Body.Close(); closeErr != nil {
						slog.Warn(fmt.Sprintf("⚠️ [错误响应体关闭失败] [%s] 端点: %s, Close错误: %v",
							connID, ep.Config.Name, closeErr))
					}

					// 用已读取的字节替换 Body，让 tryExtractTokensFromHttpError 仍能解析。
					resp.Body = io.NopCloser(bytes.NewReader(respBodyBytes))
					rh.tryExtractTokensFromHttpError(resp, lifecycleManager, ep.Config.Name)

					targetURL := ep.Config.URL + r.URL.Path
					err = newEndpointErrorFromResponse(&http.Response{
						StatusCode: resp.StatusCode,
						Header:     resp.Header.Clone(),
						Body:       io.NopCloser(bytes.NewReader(respBodyBytes)),
					}, targetURL)
				} else if err != nil && resp != nil {
					closeErr := resp.Body.Close()
					if closeErr != nil {
						slog.Warn(fmt.Sprintf("⚠️ [错误响应体关闭失败] [%s] 端点: %s, Close错误: %v",
							connID, ep.Config.Name, closeErr))
					}
				}

				// 🔧 使用增强的RetryManager进行统一决策
				errorCtx := errorRecovery.ClassifyError(err, connID, ep.Config.Name, routeGroup, attempt-1)

				// 追踪最后的端点错误，用于最终失败时透传提供商原始响应
				lastErr = err

				// 🚀 [状态机重构] Phase 4: 分离状态转换与失败原因记录
				// 预设错误上下文（避免重复分类），由HandleError统一记录失败原因
				lifecycleManager.PrepareErrorContext(errorCtx)
				lifecycleManager.HandleError(err)

				// 🔢 [关键修复] 分离局部和全局计数语义
				// localAttempt: 当前端点内的尝试次数，用于退避计算
				// globalAttemptCount: 全局尝试次数，用于限流策略
				decision := retryMgr.ShouldRetryWithDecision(errorCtx, attempt, globalAttemptCount, false) // 常规请求: isStreaming=false
				decision = route.failureDecision(rh.forwarder, ep, bodyBytes, err, decision)
				if failure := claudeRouteFailure(err); failure.Reason == "auxiliary_endpoint_unsupported" {
					rh.writeRegularTerminalFailure(w, r, lifecycleManager, stringSetKeys(triedEndpoints), err, failure.Reason, http.StatusBadGateway, route)
					return
				}
				if (route == nil || route.pool == nil && route.profile == nil) && ep.Config.AuthMode == subscription.ClientPassthrough && GetStatusCodeFromError(err, nil) == http.StatusUnauthorized {
					rh.writeRegularTerminalFailure(w, r, lifecycleManager, stringSetKeys(triedEndpoints), err, "subscription_authentication_required", http.StatusUnauthorized, route)
					return
				}
				if decision.FinalStatus == "cancelled" {
					lifecycleManager.CancelRequest("client disconnected", nil)
					statusCode := getDefaultStatusCodeForFinalStatus("cancelled")
					*r = *r.WithContext(context.WithValue(r.Context(), "final_status_code", statusCode))
					rh.endpointManager.ClearEndpointsRequestFailure(stringSetKeys(triedEndpoints))
					http.Error(w, "Client closed request", statusCode)
					return
				}

				// 处理挂起决策（命中路由的请求不进入挂起等待：它不依赖全局激活渠道恢复）
				if decision.SuspendRequest && route == nil {
					if rh.sharedSuspensionManager.ShouldSuspend(ctx) {
						// 🚀 [状态机重构] Phase 4: 挂起时更新状态
						lifecycleManager.UpdateStatus("suspended", globalAttemptCount, 0)
						slog.Info(fmt.Sprintf("⏸️ [请求挂起] [%s] 原因: %s，失败端点: %s",
							connID, decision.Reason, ep.Config.Name))

						// 🚀 [端点自愈] 使用新的端点恢复等待方法，能区分成功/超时/取消
						failedEndpointKey := epKey
						result := rh.sharedSuspensionManager.WaitForEndpointRecoveryWithResult(ctx, connID, failedEndpointKey)
						switch result {
						case SuspensionSuccess:
							slog.Info(fmt.Sprintf("🎯 [恢复成功] [%s] 端点 %s 已恢复或组已切换，重新获取端点列表",
								connID, ep.Config.Name))
							groupSwitchNeeded = true
						case SuspensionCancelled:
							// 🎯 [挂起取消区分] 用户在挂起期间取消请求，应该记录为取消而非失败
							slog.Info(fmt.Sprintf("🚫 [挂起期间取消] [%s] 用户在挂起期间取消请求", connID))
							// 🔧 [状态码修复] 设置取消状态码到上下文用于日志记录
							*r = *r.WithContext(context.WithValue(r.Context(), "final_status_code", 499))
							lifecycleManager.CancelRequest("suspended then cancelled", nil)
							rh.endpointManager.ClearEndpointsRequestFailure(stringSetKeys(triedEndpoints))
							http.Error(w, "Request cancelled during suspension", 499)
							return
						case SuspensionTimeout:
							// 挂起等待超时，记录为失败。504 是网关等待上游超时的标准语义。
							slog.Warn(fmt.Sprintf("⏰ [挂起超时] [%s] 等待端点恢复或组切换超时", connID))
							lifecycleManager.UpdateStatus("error", globalAttemptCount, 0)
							rh.endpointManager.ClearEndpointsRequestFailure(stringSetKeys(triedEndpoints))
							http.Error(w, "Request suspended but recovery timeout", http.StatusGatewayTimeout)
							return
						}

						if groupSwitchNeeded {
							break attemptLoop
						}
					}
				}

				if !decision.RetrySameEndpoint {
					// 获取失败状态码并设置到端点，用于 UI 显示
					failStatusCode := GetStatusCodeFromError(err, resp)
					if failStatusCode == 0 {
						failStatusCode = getDefaultStatusCodeForFinalStatus(decision.FinalStatus)
					}
					// 设置端点的失败代码和原因，用于 UI 显示
					failReason := decision.Reason
					if err != nil && failReason == "" {
						failReason = err.Error()
					}
					rh.endpointManager.SetEndpointLastRequestFail(epKey, GetStatusCodeFromError(err, resp), failReason)

					if decision.SwitchEndpoint {
						// 渠道内端点切换时标记当前端点为请求失败，防止后续重新选择到此端点
						rh.endpointManager.ClearPreferredEndpoint(ep)
						if route == nil || claudeRouteFailure(err).Scope == routing.ScopeEndpoint {
							ep.MarkRequestFailed(err)
						}
						// 通知前端状态变化（使用防抖机制避免频繁刷新）
						rh.endpointManager.NotifyEndpointStatusChange()

						// 移除渠道内端点冷却，使用 triedEndpoints 追踪
						nextName := ""
						if i+1 < len(endpoints) && endpoints[i+1] != nil {
							nextName = endpoints[i+1].Config.Name
						}
						slog.Info(fmt.Sprintf("🔀 [切换端点] [%s] channel=%s %s -> %s reason=%s",
							connID, routeGroup, ep.Config.Name, nextName, decision.Reason))
						break // 尝试下一个端点
					} else {
						// 🚀 [状态机重构] Phase 4: 最终失败处理
						// 获取失败原因
						failureReason := lifecycleManager.MapErrorTypeToFailureReason(errorCtx.ErrorType)

						// 使用新的FailRequest方法标记最终失败（修复：添加HTTP状态码）
						failRequest(lifecycleManager, failureReason, ExtractUpstreamErrorMessage(err), err, resp)
						rh.endpointManager.ClearEndpointsRequestFailure([]string{epKey})
						WriteUpstreamErrorResponse(w, err, ExtractUpstreamErrorMessage(err), failStatusCode)
						return
					}
				}

				// 🚀 [状态机重构] Phase 4: 重试状态管理
				if decision.RetrySameEndpoint && attempt < retryMgr.GetMaxAttempts() {
					// 更新为重试状态
					lifecycleManager.UpdateStatus("retry", globalAttemptCount, 0)

					// 使用统一延迟
					if decision.Delay > 0 {
						if route != nil {
							if err := waitRouteRetry(ctx, route, decision.Delay); err != nil {
								if ctx.Err() != nil {
									lifecycleManager.CancelRequest("client disconnected during retry delay", nil)
									return
								}
								rh.writeRegularTerminalFailure(w, r, lifecycleManager, stringSetKeys(triedEndpoints), lastErr, retryBudgetStopReason(route, lifecycleManager), http.StatusGatewayTimeout, route)
								return
							}
							continue
						}
						select {
						case <-ctx.Done():
							lifecycleManager.CancelRequest("client disconnected during retry delay", nil)
							statusCode := getDefaultStatusCodeForFinalStatus("cancelled")
							*r = *r.WithContext(context.WithValue(r.Context(), "final_status_code", statusCode))
							rh.endpointManager.ClearEndpointsRequestFailure(stringSetKeys(triedEndpoints))
							http.Error(w, "Client closed request", statusCode)
							return
						case <-time.After(decision.Delay):
						}
					}
				}
			}

			// 如果需要组切换，跳出端点循环
			if groupSwitchNeeded {
				break
			}
		}

		// 如果需要组切换，重新开始外层循环
		if groupSwitchNeeded {
			continue
		}

		// 命中路由的请求：当前阶段的端点都失败了，进入下一阶段；
		// 不做 auto_wait 恢复重试，也不触发跨渠道全局故障转移
		if route != nil {
			if route.advance() {
				continue
			}
			rh.writeRouteExhausted(w, r, lifecycleManager, stringSetKeys(triedEndpoints), lastErr, route, connID)
			return
		}

		// [auto_wait策略特殊处理] 在跨渠道故障转移前，检查渠道内是否有已恢复的端点
		// 仅当策略为 auto_wait 时才执行此逻辑
		if len(endpoints) > 0 && retryMgr.IsAutoWaitStrategy() {
			// 获取已尝试端点的 key 列表
			triedKeys := make([]string, 0, len(triedEndpoints))
			for key := range triedEndpoints {
				triedKeys = append(triedKeys, key)
			}

			// 检查是否有已恢复的端点（非流路径的第二个端点来源）
			recoveredEndpoints := filterClaudeModelEndpoints(rh.forwarder, retryMgr.GetRecoveredEndpointsInChannel(triedKeys), bodyBytes)
			recoveredEndpoints, _ = filterCredentialGroupDailyCostLimits(ctx, rh.usageTracker, recoveredEndpoints)
			if len(recoveredEndpoints) > 0 {
				slog.Info(fmt.Sprintf("🔄 [auto_wait恢复重试] [%s] 发现 %d 个已恢复端点，按优先级顺序重试",
					connID, len(recoveredEndpoints)))

				// 对已恢复的端点进行一轮重试（每个端点只尝试一次）
				for _, ep := range recoveredEndpoints {
					// 检查取消
					select {
					case <-ctx.Done():
						lifecycleManager.CancelRequest("client disconnected", nil)
						statusCode := getDefaultStatusCodeForFinalStatus("cancelled")
						*r = *r.WithContext(context.WithValue(r.Context(), "final_status_code", statusCode))
						http.Error(w, "Client closed request", statusCode)
						return
					default:
					}

					epKey := endpoint.EndpointKeyForConfig(ep.Config)
					lifecycleManager.SetEndpoint(ep.Config.Name, endpointDisplayGroupName(ep), ep.Config.Channel)
					*r = *r.WithContext(context.WithValue(r.Context(), "selected_endpoint", ep.Config.Name))

					globalAttemptCount := lifecycleManager.IncrementAttempt()
					slog.Info(fmt.Sprintf("🔄 [auto_wait恢复重试] [%s] 尝试已恢复端点: %s (优先级: %d)",
						connID, ep.Config.Name, ep.Config.Priority))

					// 执行请求
					resp, err := rh.executeRequest(ctx, r, bodyBytes, ep, lifecycleManager, nil)
					if err != nil && ctx.Err() != nil {
						lifecycleManager.CancelRequest("client disconnected during recovery retry", nil)
						statusCode := getDefaultStatusCodeForFinalStatus("cancelled")
						*r = *r.WithContext(context.WithValue(r.Context(), "final_status_code", statusCode))
						rh.endpointManager.ClearEndpointsRequestFailure(stringSetKeys(triedEndpoints))
						http.Error(w, "Client closed request", statusCode)
						return
					}

					if err == nil && IsSuccessStatus(resp.StatusCode) {
						slog.Info(fmt.Sprintf("✅ [auto_wait恢复重试成功] [%s] 端点 %s 重试成功",
							connID, ep.Config.Name))
						lifecycleManager.UpdateStatus("processing", globalAttemptCount, resp.StatusCode)
						rh.processSuccessResponse(ctx, w, resp, lifecycleManager, ep, r)
						return
					}

					// 重试失败：非 2xx 响应要保留状态码和正文，耗尽后透传的才是这次真实的上游响应
					if err == nil && resp != nil {
						err = newEndpointErrorFromResponse(resp, ep.Config.URL+r.URL.Path)
					} else if resp != nil {
						if closeErr := resp.Body.Close(); closeErr != nil {
							slog.Warn(fmt.Sprintf("⚠️ [auto_wait响应体关闭失败] [%s] 端点: %s, Close错误: %v",
								connID, ep.Config.Name, closeErr))
						}
					}
					lastErr = err
					slog.Warn(fmt.Sprintf("⚠️ [auto_wait恢复重试失败] [%s] 端点 %s 重试失败: %v",
						connID, epKey, err))
				}

				slog.Info(fmt.Sprintf("⚠️ [auto_wait恢复重试结束] [%s] 所有恢复端点重试完毕，继续跨渠道故障转移",
					connID))
			}
		}

		// 所有端点都失败了，尝试触发请求级别故障转移
		if len(endpoints) > 0 {
			lastEndpoint := endpoints[len(endpoints)-1]

			// 跨渠道切换时，将本次请求中失败过的端点统一进入冷却，避免下一次请求立即重复撞同一批端点
			failedEndpointNames := endpointKeys(endpoints)
			excludeChannels := stringSetKeys(triedChannels)

			// 使用带循环计数的故障转移方法
			newChannel, err := rh.endpointManager.TriggerRequestFailoverWithLoopCount(
				failedEndpointNames,
				excludeChannels,
				"all_retries_exhausted",
				loopCount,
			)

			if err == nil && newChannel != "" {
				failedChannel := currentChannel

				// 检测是否开始了新一轮循环
				// 修复: 增加 failedChannel == newChannel 备用检查，解决 triedChannels 检查失效的 bug
				// 当只有一个渠道时，故障转移返回的 newChannel 会与 failedChannel 相同，表示进入循环重试
				newLoopCount, alreadyTried, isSameChannel := nextFailoverLoopState(loopCount, failedChannel, newChannel, triedChannels, triedEndpoints)
				if newLoopCount != loopCount {
					// 开始新一轮：清空已尝试渠道和端点，增加循环计数
					slog.Info(fmt.Sprintf("🔄 [循环轮次] [%s] 开始第 %d 轮循环，清空已尝试列表 (alreadyTried=%v, isSameChannel=%v)",
						connID, newLoopCount, alreadyTried, isSameChannel))
				}

				slog.Warn(fmt.Sprintf("🔄 [渠道间故障转移] [%s] from_channel=%s to_channel=%s last_endpoint=%s failed_endpoints=%d reason=%s loop=%d",
					connID, failedChannel, newChannel, lastEndpoint.Config.Name, len(failedEndpointNames), "all_retries_exhausted", newLoopCount))

				// 更新 loopCount 供下一轮使用
				loopCount = newLoopCount

				// 故障转移成功，重新获取端点列表继续处理
				groupSwitchNeeded = true
				continue
			} else if err != nil {
				// 故障转移失败时，根据恢复策略决定是否立即返回错误
				slog.Warn(fmt.Sprintf("⚠️ [渠道间故障转移失败] [%s] last_endpoint=%s err=%v loop=%d",
					connID, lastEndpoint.Config.Name, err, loopCount))

				// 检查是否是"没有可用渠道"或"达到最大循环轮数"的错误
				// 这些情况下不应该继续挂起等待，应该直接返回错误
				shouldTerminate, isLoopLimitError, errStr := failoverTermination(err)
				if shouldTerminate {
					rh.writeFailoverTermination(w, r, lifecycleManager, failedEndpointNames, lastErr, errStr, isLoopLimitError, connID)
					return
				}
			}
		}

		// 故障转移失败或无可用端点，终止处理
		break
	}

	// 🚀 [状态机重构] Phase 4: 最终失败处理（不挂起）
	if lifecycleManager.GetAttemptCount() == 0 && lastAdmissionErr != nil {
		rh.writeRegularTerminalFailure(w, r, lifecycleManager, stringSetKeys(triedEndpoints), lastAdmissionErr, lastAdmissionErr.Error(), http.StatusBadGateway)
		return
	}
	rh.writeRegularEndpointExhausted(w, r, lifecycleManager, stringSetKeys(triedEndpoints), lastErr, connID)
}

// executeRequest 执行单个请求；route 非空时按路由阶段的上游模型改写 body
func (rh *RegularHandler) executeRequest(ctx context.Context, r *http.Request, bodyBytes []byte, endpoint *endpoint.Endpoint, lifecycleManager RequestLifecycleManager, route *routeRun) (*http.Response, error) {
	// 先读取统一隐私正文，再做模型改写（只动顶层 model 字段）
	bodyBytes = outboundBody(ctx, endpoint, bodyBytes)
	bodyBytes = rewriteBodyForRoute(rh.forwarder, lifecycleManager, bodyBytes, endpoint, route)

	// 创建目标请求
	targetURL := endpoint.Config.URL + r.URL.Path
	if r.URL.RawQuery != "" {
		targetURL += "?" + r.URL.RawQuery
	}

	req, err := http.NewRequestWithContext(ctx, r.Method, targetURL, bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}

	// 复制和修改头部
	rh.forwarder.CopyHeaders(r, req, endpoint)

	client, err := rh.forwarder.NewClient(endpoint.Config.Timeout)
	if err != nil {
		return nil, fmt.Errorf("failed to create transport: %w", err)
	}

	// 执行请求
	return rh.forwarder.sendClaude(ctx, r, req, endpoint, bodyBytes, client)
}

// processSuccessResponse 处理成功响应
//
// 🔧 [P0-R1 修复] 改为"先读 body 后写 header"流程：
//   - 旧流程：CopyResponseHeaders → WriteHeader(200) → ReadAll(body) → 失败时已无法回退
//     上游 body 中途断开 → 客户端收到 200 + 半截 JSON → "Unterminated string" / "Expected '}'"
//   - 新流程：ProcessResponseBody → 完整 body 校验通过后再 WriteHeader + Write
//     失败时通过 WriteUpstreamErrorResponse 透传上游错误信息，状态码可控
//
// 性能权衡：丧失 first-byte 优势，但非流式场景本就要等完整 body，影响可忽略
func (rh *RegularHandler) processSuccessResponse(_ context.Context, w http.ResponseWriter, resp *http.Response, lifecycleManager RequestLifecycleManager, ep *endpoint.Endpoint, r *http.Request) {
	endpointName := ""
	if ep != nil {
		endpointName = ep.Config.Name
	}
	defer func() {
		if err := resp.Body.Close(); err != nil {
			slog.Warn("Failed to close response body", "request_id", lifecycleManager.GetRequestID(), "error", err)
		}
	}()

	connID := lifecycleManager.GetRequestID()

	// 🔧 [P0-R1 修复] 第一步：先完整读取并解压上游响应体
	// 在写任何响应头给客户端之前完成读取，确保上游中断时不会污染客户端
	responseBytes, err := rh.responseProcessor.ProcessResponseBody(resp)
	if err != nil {
		lifecycleManager.HandleError(fmt.Errorf("failed to process response: %w", err))
		slog.Error("Failed to process response body", "request_id", connID, "error", err)
		// 上游 HTTP 层已响应过（2xx），只是正文没读完：追踪记它的真实状态码；
		// 此时尚未 WriteHeader，客户端收到的是本地 502。
		lifecycleManager.FailRequestWithUpstreamStatus("response_read_error", err.Error(), resp.StatusCode)
		WriteUpstreamErrorResponse(w, nil, err.Error(), http.StatusBadGateway)
		return
	}

	// 🔧 [P0-R1 修复] 第二步：body 完整读取成功后再复制响应头并写状态码
	rh.responseProcessor.CopyResponseHeaders(resp, w)
	w.WriteHeader(resp.StatusCode)

	// 写入响应体到客户端
	if _, err := w.Write(responseBytes); err != nil {
		lifecycleManager.HandleError(fmt.Errorf("failed to write response: %w", err))
		slog.Error("Failed to write response to client", "request_id", connID, "error", err)
		// 🔧 [修复] 2025-12-11: 写入失败时必须终结请求，否则会滞留在内存热池
		lifecycleManager.FailRequestWithUpstreamStatus("response_write_error", err.Error(), resp.StatusCode)
		return
	}
	lifecycleManager.MarkOutputSent()

	// ✅ 同步Token解析：简化逻辑，避免协程控制问题
	slog.Debug(fmt.Sprintf("🔄 [Token解析] [%s] 开始Token解析", connID))

	// 🔍 [路径过滤] 跳过count_tokens端点的Token解析
	if r.URL.Path == "/v1/messages/count_tokens" {
		slog.Debug(fmt.Sprintf("🔍 [路径过滤] [%s] 跳过count_tokens端点的Token解析", connID))
		// count_tokens端点不需要Token解析，直接完成请求
		lifecycleManager.CompleteRequestWithUpstreamStatus(nil, resp.StatusCode)
		rh.endpointManager.MarkEndpointRequestSuccess(ep)
		return
	}

	// 对于常规请求，同步解析Token信息（如果存在）
	tokenUsage, modelName := rh.tokenAnalyzer.AnalyzeResponseForTokensUnified(responseBytes, connID, endpointName)

	// 使用生命周期管理器完成请求
	if tokenUsage != nil {
		// 设置模型名称并完成请求
		// 使用对比方法，检测并警告模型不一致情况
		if modelName != "unknown" && modelName != "" {
			lifecycleManager.SetModelWithComparison(modelName, "常规响应解析")
		}
		lifecycleManager.CompleteRequestWithUpstreamStatus(tokenUsage, resp.StatusCode)
		rh.endpointManager.MarkEndpointRequestSuccess(ep)
		slog.Info(fmt.Sprintf("✅ [常规请求Token完成] [%s] 端点: %s, 模型: %s, 输入: %d, 输出: %d",
			connID, endpointName, modelName, tokenUsage.InputTokens, tokenUsage.OutputTokens))
	} else {
		// 处理非Token响应
		lifecycleManager.HandleNonTokenResponseWithUpstreamStatus(string(responseBytes), resp.StatusCode)
		rh.endpointManager.MarkEndpointRequestSuccess(ep)
		slog.Info(fmt.Sprintf("✅ [常规请求完成] [%s] 端点: %s, 响应类型: %s",
			connID, endpointName, modelName))
	}
}

// tryExtractTokensFromHttpError 尝试从HTTP错误响应中提取Token信息
// 注意：此方法必须在响应体关闭前调用
func (rh *RegularHandler) tryExtractTokensFromHttpError(resp *http.Response, lifecycleManager RequestLifecycleManager, endpointName string) {
	if resp == nil || resp.Body == nil {
		return
	}

	// ✅ 只对可能包含Token信息的错误码进行解析
	if resp.StatusCode != 429 && resp.StatusCode != 413 && resp.StatusCode < 500 {
		return
	}

	// ✅ 同步解析，确保在响应体关闭前完成
	defer func() {
		if r := recover(); r != nil {
			slog.Warn(fmt.Sprintf("⚠️ [错误响应解析恢复] 解析过程中出现异常: %v", r))
		}
	}()

	responseBytes, err := rh.responseProcessor.ProcessResponseBody(resp)
	if err != nil || len(responseBytes) == 0 {
		return
	}

	tokenUsage, modelName := rh.tokenAnalyzer.AnalyzeResponseForTokensUnified(responseBytes, lifecycleManager.GetRequestID(), endpointName)
	if tokenUsage != nil {
		// ✅ 修复：将解析到的模型信息设置到生命周期管理器
		if modelName != "" && modelName != "unknown" {
			lifecycleManager.SetModel(modelName)
		}

		lifecycleManager.RecordTokensForFailedRequest(tokenUsage, fmt.Sprintf("http_%d", resp.StatusCode))
		slog.Info(fmt.Sprintf("💾 [HTTP错误Token记录] [%s] 端点: %s, 状态码: %d, 模型: %s",
			lifecycleManager.GetRequestID(), endpointName, resp.StatusCode, modelName))
	}
}

// UpdateConfig 更新常规处理器配置
// 支持运行时配置热更新，确保设置变更能立即生效
func (rh *RegularHandler) UpdateConfig(cfg *config.Config) {
	rh.config = cfg
}
