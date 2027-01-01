// Command client sends sample HTTP+JSON requests against a running Release
// Gatekeeper server (started with `go run .` from the demo/ directory).
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/dustinheestand/godi/demo/wire"
)

// defaultCommitSHA matches the deterministic real git commit seeded by `go run .`.
const defaultCommitSHA = "4bdaa4375bc522a5bd001855cf63b7c764c566d5"

func main() {
	baseURL := flag.String("url", "http://127.0.0.1:8080", "base URL of a running Release Gatekeeper server")
	commitSHA := flag.String("commit", defaultCommitSHA, "git commit SHA to send to POST /webhooks/git-tag")
	flag.Parse()

	client := &http.Client{Timeout: 10 * time.Second}
	ctx := context.Background()
	base := strings.TrimRight(*baseURL, "/")

	releaseHeaders := map[string]string{
		"X-Caller-Subject": "releng-bot",
		"X-Caller-Team":    "release",
		"X-Caller-Bot":     "true",
	}

	// 1. POST /v1/dry-run (valid JSON, blocked in prod by live freeze.json on disk)
	status, body := postJSON(ctx, client, base+"/v1/dry-run",
		`{"change":{"author":"alice","artifacts":["api@v2.4.0","worker@v2.4.0","web@v2.4.0"]},"target_track":"prod"}`,
		releaseHeaders,
	)
	var dryResp wire.DryRunResponse
	mustDecode(body, &dryResp)
	fmt.Printf("POST /v1/dry-run                   -> %d allowed=%v env=%s trust=%s blockers=%d\n",
		status, dryResp.Decision.Allowed, dryResp.Decision.TargetEnv, dryResp.Decision.InitiatorTrust,
		len(dryResp.Decision.BlockingReasons))

	// 2. POST /v1/dry-run (bad inbound wire value -> 400 Bad Request from boundary Source)
	status, body = postJSON(ctx, client, base+"/v1/dry-run",
		`{"change":{"author":"alice","artifacts":["api@v2.4.0"]},"target_track":"production"}`,
		releaseHeaders,
	)
	var badResp wire.ErrorResponse
	mustDecode(body, &badResp)
	fmt.Printf("POST /v1/dry-run (bad env)         -> %d error=%q\n", status, badResp.Error)

	// 3. POST /v1/releases/{ticket_id}/promote (path param + omitted destination.env -> HTTP+JSON ticket route)
	status, body = postJSON(ctx, client, base+"/v1/releases/REL-9001/promote",
		`{"release":{"initiator":"alice","bundle":{"refs":["api@v2.4.0","worker@v2.4.0","web@v2.4.0"]}}}`,
		releaseHeaders,
	)
	var promResp wire.PromoteResponse
	mustDecode(body, &promResp)
	if status == http.StatusOK && promResp.Receipt != nil {
		fmt.Printf("POST /v1/releases/REL-9001/promote -> %d allowed=%v env=%s (ticket-routed) receipt=%s version=%d\n",
			status, promResp.Decision.Allowed, promResp.Receipt.Env, promResp.Receipt.PromotionID, promResp.Receipt.LedgerVersion)
	} else {
		fmt.Printf("POST /v1/releases/REL-9001/promote -> %d body=%s\n", status, strings.TrimSpace(string(body)))
	}

	// 4. POST /webhooks/git-tag (webhook JSON + real `git show` + directory HTTP RPC + Ed25519 + freeze.json + JSONL write)
	webhookBody := fmt.Sprintf(
		`{"ref":"refs/tags/prod/v2.4.0","head_commit":{"id":%q},"artifacts":["api@v2.4.0","worker@v2.4.0","web@v2.4.0"],"repository":"acme/payments","pusher":{"name":"ci-bot"}}`,
		*commitSHA,
	)
	status, body = postJSON(ctx, client, base+"/webhooks/git-tag",
		webhookBody,
		map[string]string{
			"X-Caller-Subject":   "sre-alice",
			"X-Caller-Team":      "oncall",
			"X-Webhook-Delivery": "CI-9002",
		},
	)
	var ciResp wire.PromoteResponse
	mustDecode(body, &ciResp)
	if status == http.StatusOK && ciResp.Receipt != nil {
		fmt.Printf("POST /webhooks/git-tag             -> %d allowed=%v env=%s (oncall override) resolvedAuthor=%s receipt=%s version=%d\n",
			status, ciResp.Decision.Allowed, ciResp.Receipt.Env, ciResp.Decision.Initiator, ciResp.Receipt.PromotionID, ciResp.Receipt.LedgerVersion)
	} else {
		fmt.Printf("POST /webhooks/git-tag             -> %d body=%s\n", status, strings.TrimSpace(string(body)))
	}

	// 5. POST /v1/deployments/batch-check (3-lifetime scope hierarchy: 1 request author -> N env deployments -> M artifacts)
	status, body = postJSON(ctx, client, base+"/v1/deployments/batch-check",
		`{"author":"alice","deployments":[{"env":"staging","artifacts":["api@v2.4.0","worker@v2.4.0"]},{"env":"prod","artifacts":["api@v2.4.0","web@v2.4.0"]}]}`,
		releaseHeaders,
	)
	var batchResp wire.BatchCheckResponse
	mustDecode(body, &batchResp)
	fmt.Printf("POST /v1/deployments/batch-check   -> %d allowed=%v deployments=%d trust=%s\n",
		status, batchResp.Result.Allowed, len(batchResp.Result.Deployments), batchResp.Result.InitiatorTrust)
}

func postJSON(ctx context.Context, client *http.Client, url, payload string, headers map[string]string) (int, []byte) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, strings.NewReader(payload))
	if err != nil {
		log.Fatalf("build request %s: %v", url, err)
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := client.Do(req)
	if err != nil {
		log.Fatalf("POST %s failed (%v) — is the server running? Start it with: go run .", url, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		log.Fatalf("read response from %s: %v", url, err)
	}
	return resp.StatusCode, body
}

func mustDecode(data []byte, dst any) {
	if err := json.Unmarshal(data, dst); err != nil {
		log.Fatalf("decode JSON %q: %v", string(data), err)
	}
}
