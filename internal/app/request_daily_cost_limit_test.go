package app

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/wsyangzy/Vane/internal/tracking"
)

func TestAddDailyCostLimitMarkerOnlyMarksTheCrossingRequest(t *testing.T) {
	started := time.Date(2026, 11, 30, 14, 56, 49, 0, time.FixedZone("HKT", 8*60*60))
	ended := started.Add(34 * time.Second)
	detail := tracking.RequestDetail{
		RequestID:    "req-crossing",
		Provider:     "codex",
		Channel:      "ZeroCat",
		GroupName:    "稳定",
		StartTime:    started,
		EndTime:      &ended,
		TotalCostUSD: 0.09521204,
	}
	marker := func(record *RequestRecord, used float64) bool {
		return addDailyCostLimitMarker(record, detail, used, 10)
	}
	newRecord := func() RequestRecord {
		return RequestRecord{RouteSnapshot: `{"profile_id":2,"decision":{"kind":"default"}}`}
	}

	beforeLimit := newRecord()
	require.False(t, marker(&beforeLimit, 9.91710096))
	require.NotContains(t, beforeLimit.RouteSnapshot, "daily_cost_limit_reached")

	crossing := newRecord()
	require.True(t, marker(&crossing, 10.012313))
	var snapshot map[string]any
	require.NoError(t, json.Unmarshal([]byte(crossing.RouteSnapshot), &snapshot))
	markerDetails := snapshot["daily_cost_limit_reached"].(map[string]any)
	require.Equal(t, "ZeroCat", markerDetails["channel_name"])
	require.Equal(t, "稳定", markerDetails["group_name"])
	require.InDelta(t, 10.012313, markerDetails["daily_used_usd"], 1e-9)
	require.Equal(t, float64(10), markerDetails["daily_limit_usd"])

	blockedLater := newRecord()
	laterDetail := detail
	laterDetail.TotalCostUSD = 0.02
	require.False(t, addDailyCostLimitMarker(&blockedLater, laterDetail, 10.032313, 10))
	require.NotContains(t, blockedLater.RouteSnapshot, "daily_cost_limit_reached")
}
