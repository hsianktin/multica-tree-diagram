package agentquota

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"
)

const (
	stepFunCostURL = "https://co.air-outer.com/desk/v2/open/cost"
	stepFunTimeout = 3 * time.Second
)

type costQuota struct {
	Total        *float64 `json:"total,omitempty"`
	Used         *float64 `json:"used,omitempty"`
	Remaining    *float64 `json:"remaining,omitempty"`
	Currency     string   `json:"cost_currency"`
	Period       string   `json:"period_key"`
	Unlimited    bool     `json:"unlimited"`
	TotalCalls   *int64   `json:"total_calls,omitempty"`
	SuccessCalls *int64   `json:"success_calls,omitempty"`
	FailedCalls  *int64   `json:"failed_calls,omitempty"`
}

func fetchStepFun(ctx context.Context, endpoint, key string) (*costQuota, error) {
	ctx, cancel := context.WithTimeout(ctx, stepFunTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, errors.New("StepFun quota request could not be created")
	}
	req.Header.Set("Authorization", "Bearer "+key)
	resp, err := quotaClient.Do(req)
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return nil, errors.New("StepFun quota request timed out")
		}
		return nil, errors.New("StepFun quota service unreachable")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("StepFun quota service returned %d", resp.StatusCode)
	}

	var payload struct {
		Data struct {
			Usage *costQuota `json:"usage_summary"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&payload); err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return nil, errors.New("StepFun quota request timed out")
		}
		return nil, errors.New("StepFun sent unreadable quota data")
	}

	usage := payload.Data.Usage
	if usage == nil {
		return nil, nil
	}
	usage.Remaining = nil
	if !usage.Unlimited && usage.Total != nil && usage.Used != nil {
		remaining := *usage.Total - *usage.Used
		usage.Remaining = &remaining
	}
	return usage, nil
}
