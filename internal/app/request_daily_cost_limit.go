package app

import (
	"context"
	"encoding/json"
	"time"

	claudeendpoint "github.com/wsyangzy/Vane/internal/providers/claude/proxy/endpoint"
	"github.com/wsyangzy/Vane/internal/tracking"
)

func (a *App) requestDailyCostLimit(provider, channelName, groupName string) float64 {
	a.mu.RLock()
	codexManager := a.codexEndpointMgr
	claudeManager := a.endpointManager
	a.mu.RUnlock()

	if provider == "codex" && codexManager != nil {
		for _, endpoint := range codexManager.GetAllEndpoints() {
			channel := codexManager.ChannelByID(endpoint.ChannelID)
			if channel != nil && channel.Name == channelName && endpoint.CredentialGroupName == groupName {
				return endpoint.DailyCostLimitUSD
			}
		}
	}
	if provider == "claude" && claudeManager != nil {
		for _, endpoint := range claudeManager.GetAllEndpoints() {
			if claudeendpoint.ChannelKey(endpoint) == channelName && endpoint.Config.CredentialGroupName == groupName {
				return endpoint.Config.DailyCostLimitUSD
			}
		}
	}
	return 0
}

func (a *App) annotateDailyCostLimitCrossing(ctx context.Context, tracker *tracking.UsageTracker, detail tracking.RequestDetail, record *RequestRecord) {
	if tracker == nil || record == nil || detail.EndTime == nil || detail.TotalCostUSD <= 0 {
		return
	}
	channelName := record.Channel
	if channelName == "" {
		channelName = detail.Channel
	}
	groupName := record.Group
	if groupName == "" {
		groupName = detail.GroupName
	}
	limit := a.requestDailyCostLimit(detail.Provider, channelName, groupName)
	if limit <= 0 {
		return
	}

	a.mu.RLock()
	timezone := ""
	if a.config != nil {
		timezone = a.config.Timezone
	}
	a.mu.RUnlock()
	used, err := tracker.CredentialGroupDailyCostAt(ctx, detail.Provider, channelName, groupName,
		requestTimestampInTimezone(detail.StartTime, timezone))
	if err != nil || used < limit || used-detail.TotalCostUSD >= limit {
		return
	}
	detail.Channel = channelName
	detail.GroupName = groupName
	addDailyCostLimitMarker(record, detail, used, limit)
}

func requestTimestampInTimezone(value time.Time, timezone string) time.Time {
	location := time.Local
	if timezone != "" {
		if configured, err := time.LoadLocation(timezone); err == nil {
			location = configured
		}
	}
	// SQLite may scan the configured local wall time with a UTC location.
	wallTime := value.Format("2006-01-02 15:04:05")
	localized, err := time.ParseInLocation("2006-01-02 15:04:05", wallTime, location)
	if err != nil {
		return value
	}
	return localized
}

func addDailyCostLimitMarker(record *RequestRecord, detail tracking.RequestDetail, used, limit float64) bool {
	if record == nil || detail.EndTime == nil || detail.TotalCostUSD <= 0 || limit <= 0 || used < limit || used-detail.TotalCostUSD >= limit {
		return false
	}

	var snapshot map[string]any
	if err := json.Unmarshal([]byte(record.RouteSnapshot), &snapshot); err != nil || snapshot == nil {
		return false
	}
	if snapshot["daily_cost_limit_reached"] != nil {
		return false
	}
	snapshot["daily_cost_limit_reached"] = map[string]any{
		"reason":          "daily_cost_limit_exceeded",
		"provider":        detail.Provider,
		"channel_name":    detail.Channel,
		"group_name":      detail.GroupName,
		"daily_used_usd":  used,
		"daily_limit_usd": limit,
	}
	encoded, err := json.Marshal(snapshot)
	if err != nil {
		return false
	}
	record.RouteSnapshot = string(encoded)
	return true
}
