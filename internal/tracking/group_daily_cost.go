package tracking

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// CredentialGroupDailyCost returns the settled cost for one credential group
// in the application's configured timezone, plus the next natural-day reset.
func (ut *UsageTracker) CredentialGroupDailyCost(
	ctx context.Context,
	provider string,
	channel string,
	groupName string,
) (float64, time.Time, error) {
	if ut == nil {
		return 0, time.Time{}, fmt.Errorf("usage tracker is not initialized")
	}
	provider = strings.TrimSpace(provider)
	channel = strings.TrimSpace(channel)
	groupName = strings.TrimSpace(groupName)
	if provider == "" || channel == "" || groupName == "" {
		return 0, time.Time{}, fmt.Errorf("provider, channel and group name are required")
	}

	now := ut.now()
	location := now.Location()
	dayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, location)
	resetAt := dayStart.AddDate(0, 0, 1)
	dayEnd := resetAt.Add(-time.Nanosecond)
	opts := &QueryOptions{
		StartDate: &dayStart,
		EndDate:   &dayEnd,
		Provider:  provider,
		Channel:   channel,
		GroupName: groupName,
	}

	totals, err := ut.QueryUsageStatsTotals(ctx, opts)
	if err != nil {
		return 0, resetAt, err
	}
	usedUSD := 0.0
	if totals != nil {
		usedUSD = totals.TotalCostUSD
	}
	for _, request := range ut.getFilteredHotPoolRequests(opts) {
		usedUSD += request.TotalCostUSD
	}
	return usedUSD, resetAt, nil
}

// CredentialGroupDailyCostAt returns the group's settled and hot-pool cost
// from the configured local day's start through the supplied timestamp.
func (ut *UsageTracker) CredentialGroupDailyCostAt(
	ctx context.Context,
	provider string,
	channel string,
	groupName string,
	at time.Time,
) (float64, error) {
	if ut == nil {
		return 0, fmt.Errorf("usage tracker is not initialized")
	}
	provider = strings.TrimSpace(provider)
	channel = strings.TrimSpace(channel)
	groupName = strings.TrimSpace(groupName)
	if provider == "" || channel == "" || groupName == "" || at.IsZero() {
		return 0, fmt.Errorf("provider, channel, group and timestamp are required")
	}

	location := ut.now().Location()
	at = at.In(location)
	dayStart := time.Date(at.Year(), at.Month(), at.Day(), 0, 0, 0, 0, location)
	totals, err := ut.QueryUsageStatsTotalsWithHotPool(ctx, &QueryOptions{
		StartDate: &dayStart,
		EndDate:   &at,
		Provider:  provider,
		Channel:   channel,
		GroupName: groupName,
	})
	if err != nil {
		return 0, err
	}
	return totals.TotalCostUSD, nil
}
