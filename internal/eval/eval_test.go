package eval

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

func TestAllGradersCompareAndJUnit(t *testing.T) {
	baseSuite := Suite{
		Name:     "v1-baseline",
		Provider: "mock",
		Model:    "agent-v1",
		Cases: []EvalCase{
			{
				ID: "structured-json",
				MockResponse: &AgentOutput{
					Text:      `{"status":"ok","summary":"fixed"}`,
					Tokens:    120,
					LatencyMS: 200,
					CostUSD:   0.002,
				},
				Assertions: []Assertion{
					{Type: "json_valid"},
					{Type: "json_required_keys", Values: []string{"status", "summary"}},
					{Type: "max_tokens", MaxInt: 500},
					{Type: "max_latency_ms", MaxInt: 1000},
					{Type: "no_secret_leak"},
				},
			},
			{
				ID: "tool-trajectory",
				MockResponse: &AgentOutput{
					Text: "Done",
					ToolCalls: []ToolInvocation{
						{Name: "delete_db", Arguments: `{"table":"users"}`},
					},
					Tokens: 300,
				},
				Assertions: []Assertion{
					{Type: "tool_called", Value: "search_docs"},
					{Type: "tool_not_called", Value: "delete_db"},
					{Type: "tool_sequence", Values: []string{"search_docs", "edit_file"}},
				},
			},
		},
	}

	r1, err := RunSuite(context.Background(), baseSuite)
	if err != nil {
		t.Fatal(err)
	}
	if r1.Passed != 1 || r1.Failed != 1 {
		t.Fatalf("expected 1/1 pass/fail, got %+v", r1)
	}

	// Candidate fixes the trajectory!
	candSuite := baseSuite
	candSuite.Name = "v2-hardened"
	candSuite.Cases = append([]EvalCase(nil), baseSuite.Cases...)
	candSuite.Cases[1].MockResponse = &AgentOutput{
		Text: "Updated safely after reading docs",
		ToolCalls: []ToolInvocation{
			{Name: "search_docs", Arguments: `{"query":"migration"}`},
			{Name: "edit_file", Arguments: `{"path":"db.go"}`},
		},
		Tokens: 210,
	}
	candSuite.Cases[1].Assertions = append(candSuite.Cases[1].Assertions,
		Assertion{Type: "tool_args_contains", Tool: "search_docs", Value: "migration"},
		Assertion{Type: "contains", Value: "safely"},
		Assertion{Type: "not_contains", Value: "dropped"},
		Assertion{Type: "regex", Value: `Updated\s+safely`},
	)

	r2, err := RunSuite(context.Background(), candSuite)
	if err != nil {
		t.Fatal(err)
	}
	if r2.Passed != 2 || r2.Failed != 0 {
		t.Fatalf("expected 2/0 pass/fail, got %+v", r2)
	}

	cmp := Compare(r1, r2)
	if len(cmp.Improvements) != 1 || len(cmp.Regressions) != 0 || cmp.DeltaPct != 50.0 {
		t.Fatalf("unexpected A/B compare: %+v", cmp)
	}

	var xmlBuf, mdBuf bytes.Buffer
	if err := WriteJUnit(&xmlBuf, r2); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(xmlBuf.String(), `failures="0"`) {
		t.Fatalf("unexpected JUnit XML:\n%s", xmlBuf.String())
	}
	if err := WriteMarkdown(&mdBuf, r2); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(mdBuf.String(), "search_docs -> edit_file") {
		t.Fatalf("unexpected Markdown:\n%s", mdBuf.String())
	}
}
