package repository

import (
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

// Every measure must survive the map round trip unchanged, including the
// amounts that carry more precision than a float64 can hold.
func TestAnalyticsValueMapRoundTripsEveryBilledCostField(t *testing.T) {
	values := service.AnalyticsValues{
		Input: "1000", Output: "2000", CacheWrite: "3000", CacheRead: "4000",
		Tokens: "10000", Requests: "7", Metered: "0.003", Fixed: "12.5",
		Cost: "12.503", Pending: "1.25", InputCost: "0.000000000001",
		OutputCost: "0.000000000002", WriteCost: "0.000000000003", ReadCost: "0.000000000004",
		ImageCost: "0.000000000005", RequestCost: "0.000000000006",
		BilledCostCNY: "12345678901234.567890123456", Excluded: "42",
	}
	require.Equal(t, values, analyticsValues(analyticsValueMap(values)))
}

// analyticsMeasures is spliced into INSERT ... SELECT lists positionally against
// analytics_resolve_log, so every measure must either be a known value key or be
// folded into one (valid_requests is summed into requests), and the shared ones
// must keep the resolver's order.
func TestAnalyticsValueKeysAlignWithAnalyticsMeasures(t *testing.T) {
	measures := strings.Split(analyticsMeasures, ",")
	require.Len(t, measures, 13)
	require.Equal(t, "billed_cost_cny", measures[len(measures)-1], "the new measure must stay last")

	folded := map[string]bool{"valid_requests": true}
	position := make(map[string]int, len(analyticsValueKeys))
	for index, key := range analyticsValueKeys {
		position[key] = index
	}
	previous := -1
	for _, measure := range measures {
		if folded[measure] {
			continue
		}
		index, known := position[measure]
		require.True(t, known, "%s must be a known value key", measure)
		require.Greater(t, index, previous, "%s is out of order", measure)
		previous = index
	}
}

// A missing key must not panic and must not borrow another field's amount.
func TestAnalyticsValueMapKeepsMissingBilledCostAtZero(t *testing.T) {
	mapped := analyticsValueMap(service.AnalyticsValues{})
	for _, key := range analyticsValueKeys {
		require.True(t, mapped[key].IsZero(), key)
	}
	require.True(t, analyticsValueMap(service.AnalyticsValues{BilledCostCNY: "not-a-number"})["billed_cost_cny"].IsZero())
	// Amounts never leak between the three independent cost families.
	onlyBilled := analyticsValueMap(service.AnalyticsValues{BilledCostCNY: "9.5"})
	require.Equal(t, decimal.RequireFromString("9.5"), onlyBilled["billed_cost_cny"])
	require.True(t, onlyBilled["cost"].IsZero())
	require.True(t, onlyBilled["metered"].IsZero())
	require.True(t, onlyBilled["fixed"].IsZero())
}
