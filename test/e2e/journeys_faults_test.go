//go:build e2e

package e2e

import (
	"context"
	"testing"
	"time"
)

// TestJ09_ProviderCascade tests J09 part A: a dead primary provider cascades
// to a live secondary.
//
// The faults profile (agentd-faults on :8767) configures gateway.order as
// [dead, secondary] — see devenv/agentd/config.faults.yaml. "dead" points at
// http://localhost:9999/v1, where nothing listens, so the router's cascade
// (internal/gateway/routing/router_cascade.go's generateOnce) must fail over
// to "secondary" (litellm → mockllm) and still return a usable completion.
//
// There is no HTTP surface for the router's internal AIResponse.ProviderUsed
// field, and no response header carrying it, so the assertion is behavioural:
// the request SUCCEEDS against a profile whose first-choice provider cannot
// possibly answer. A regression that stopped cascading would surface as a
// models.ErrLLMUnreachable failure here rather than a silent fallback.
//
// The differential half of the journey is TestJ09_BreakerOpens, which runs
// against a profile where every provider is dead — so a success here is
// attributable to the cascade, not to a lenient gateway.
// TestJ09_ProviderCascade tests J09 part A: a dead primary provider cascades
// to a live secondary.
func TestJ09_ProviderCascade(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping e2e test in short mode")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	harness := NewHarness(faultsBaseURL, "faults")
	if err := harness.WaitForHealthy(ctx, 15*time.Second); err != nil {
		t.Fatalf("J09 [boot] faults profile not healthy on %s: %v", faultsBaseURL, err)
	}
	client := NewAPIClient(faultsBaseURL, harness.client)

	// A status_check intent is answered by StatusSummarizer from the store,
	// so the only LLM call on this path is the intent classification itself —
	// exactly one gateway round trip, which is what the cascade covers.
	resp, err := client.ChatCompletions(ctx, "What is the current status of things?", nil)
	if err != nil {
		t.Fatalf("J09 [chat] request failed: %v", err)
	}
	if resp.StatusCode != 200 {
		_ = resp.Body.Close()
		t.Fatalf("J09 [chat] returned %d, want 200", resp.StatusCode)
	}
	chatResp, err := DecodeChatCompletion(resp)
	if err != nil {
		t.Fatalf("J09 [chat] decode failed: %v", err)
	}
	if len(chatResp.Choices) == 0 {
		t.Fatalf("J09 [chat] response had no choices — cascade produced no completion")
	}
	content := chatResp.Choices[0].Message.Content
	if content == "" {
		t.Fatalf("J09 [chat] empty assistant content; cascade did not reach a live provider")
	}

	// A cascade success must not have recorded a breaker failure: only
	// total cascade exhaustion (decideTerminalError wrapping
	// models.ErrLLMUnreachable) counts. Asserting CLOSED here distinguishes
	// "fell over to the secondary" from "failed everywhere".
	status := j09ReadStatus(ctx, t, client)
	if status.Breaker == nil {
		t.Fatalf("J09 [breaker] system/status carried no breaker snapshot")
	}
	if status.Breaker.State != BreakerClosed {
		t.Fatalf("J09 [breaker] state = %s after a successful cascade, want %s (failover tripped the breaker?)",
			status.Breaker.State, BreakerClosed)
	}

	t.Logf("J09-A: dead primary cascaded to a live secondary; breaker %s with %d failure(s)",
		status.Breaker.State, status.Breaker.FailureCount)
}

func j09ReadStatus(ctx context.Context, t *testing.T, client *APIClient) *SystemStatusReport {
	t.Helper()

	resp, err := client.SystemStatus(ctx)
	if err != nil {
		t.Fatalf("J09 [system/status] request failed: %v", err)
	}
	status, err := DecodeSystemStatus(resp)
	if err != nil {
		t.Fatalf("J09 [system/status] decode failed: %v", err)
	}
	return status
}
