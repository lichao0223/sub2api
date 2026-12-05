package repository

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

func TestAnalyticsBatchFailureRetriesTimeoutsSooner(t *testing.T) {
	for _, err := range []error{context.DeadlineExceeded, &pq.Error{Code: "57014", Message: "canceling statement due to user request"}} {
		message, retry := analyticsBatchFailure(err)
		require.Equal(t, 5*time.Minute, retry)
		require.Contains(t, message, "5分钟后自动重试")
		require.NotContains(t, message, "pq:")
	}
	message, retry := analyticsBatchFailure(errors.New("invalid price"))
	require.Equal(t, "invalid price", message)
	require.Equal(t, time.Hour, retry)
}

func TestAnalyticsExchangeRateRejectsInvalidValues(t *testing.T) {
	// NaN/Inf do not parse, zero and negatives are unusable, values that round
	// to zero or round up past NUMERIC(20,8) cannot be stored faithfully.
	for _, raw := range []string{
		"NaN", "Inf", "-Inf", "abc", "", "  ", "0", "0.000000001", "-7.2", "-0.000000001",
		"1000000000000",
	} {
		rate, ok := analyticsExchangeRate(raw)
		require.False(t, ok, raw)
		require.True(t, rate.IsZero(), raw)
	}
	for raw, want := range map[string]string{
		"7.2":                  "7.20000000",
		" 7.25 ":               "7.25000000",
		"0.00000001":           "0.00000001",
		"999999999999":         "999999999999.00000000",
		"999999999999.9999999": "999999999999.99999990",
		"6.999999994":          "6.99999999",
	} {
		rate, ok := analyticsExchangeRate(raw)
		require.True(t, ok, raw)
		require.Equal(t, want, rate.StringFixed(8), raw)
	}
}

// The browser must receive the exact decimal string, never a float approximation.
func TestAnalyticsBilledCostStaysDecimalStringInJSON(t *testing.T) {
	raw, err := json.Marshal(service.AnalyticsValues{BilledCostCNY: "3073.549244774400"})
	require.NoError(t, err)
	var decoded map[string]any
	require.NoError(t, json.Unmarshal(raw, &decoded))
	require.Equal(t, "3073.549244774400", decoded["billed_cost_cny"], "a float would drop the tail digits")

	// Values beyond float64's ~15 significant digits must survive untouched.
	exact := "12345678901234.567890123456"
	require.Equal(t, exact, decimal.RequireFromString(exact).String())
}
