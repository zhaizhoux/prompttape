package eval

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

// Suite defines a declarative agent/prompt evaluation tape.
type Suite struct {
	Name         string     `json:"name"`
	Provider     string     `json:"provider"` // openai, anthropic, exec, mock
	Model        string     `json:"model,omitempty"`
	Endpoint     string     `json:"endpoint,omitempty"`
	SystemPrompt string     `json:"system_prompt,omitempty"`
	ExecCmd      []string   `json:"exec_cmd,omitempty"`
	Cases        []EvalCase `json:"cases"`
}

// EvalCase defines one test input, optional mock response, and assertions.
type EvalCase struct {
	ID           string       `json:"id"`
	Description  string       `json:"description,omitempty"`
	Prompt       string       `json:"prompt"`
	MockResponse *AgentOutput `json:"mock_response,omitempty"`
	Assertions   []Assertion  `json:"assertions"`
}

// Assertion defines one deterministic grader rule.
type Assertion struct {
	Type   string   `json:"type"` // contains, not_contains, regex, json_valid, json_required_keys, tool_called, tool_not_called, tool_sequence, tool_args_contains, max_latency_ms, max_tokens, no_secret_leak
	Value  string   `json:"value,omitempty"`
	Values []string `json:"values,omitempty"`
	Tool   string   `json:"tool,omitempty"`
	MaxInt int      `json:"max_int,omitempty"`
}

// ToolInvocation captures one tool call produced by an agent.
type ToolInvocation struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments,omitempty"`
}

// AgentOutput normalizes the output produced by any provider or exec agent.
type AgentOutput struct {
	Text      string           `json:"text"`
	ToolCalls []ToolInvocation `json:"tool_calls,omitempty"`
	Tokens    int              `json:"tokens,omitempty"`
	LatencyMS int64            `json:"latency_ms,omitempty"`
	CostUSD   float64          `json:"cost_usd,omitempty"`
}

// AssertionResult holds the pass/fail result of a single grader.
type AssertionResult struct {
	Type   string `json:"type"`
	Passed bool   `json:"passed"`
	Detail string `json:"detail"`
}

// CaseResult holds the full graded outcome for one EvalCase.
type CaseResult struct {
	ID          string            `json:"id"`
	Description string            `json:"description,omitempty"`
	Passed      bool              `json:"passed"`
	LatencyMS   int64             `json:"latency_ms"`
	Tokens      int               `json:"tokens"`
	CostUSD     float64           `json:"cost_usd"`
	ToolsUsed   []string          `json:"tools_used,omitempty"`
	Assertions  []AssertionResult `json:"assertions"`
}

// Report aggregates all graded eval cases for one suite run.
type Report struct {
	SuiteName   string       `json:"suite_name"`
	Provider    string       `json:"provider"`
	Model       string       `json:"model,omitempty"`
	Total       int          `json:"total"`
	Passed      int          `json:"passed"`
	Failed      int          `json:"failed"`
	PassRatePct float64      `json:"pass_rate_pct"`
	TotalTokens int          `json:"total_tokens"`
	TotalCost   float64      `json:"total_cost_usd"`
	TotalMS     int64        `json:"total_duration_ms"`
	Cases       []CaseResult `json:"cases"`
}

// LoadSuite parses a declarative eval suite JSON file.
func LoadSuite(path string) (Suite, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Suite{}, err
	}
	var s Suite
	if err := json.Unmarshal(data, &s); err != nil {
		return Suite{}, fmt.Errorf("parse suite %s: %w", path, err)
	}
	return s, nil
}

// LoadReport reads a previously saved Report JSON for A/B comparison.
func LoadReport(path string) (Report, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Report{}, err
	}
	var r Report
	if err := json.Unmarshal(data, &r); err != nil {
		return Report{}, fmt.Errorf("parse report %s: %w", path, err)
	}
	return r, nil
}

// RunSuite executes and grades every case in s.
func RunSuite(ctx context.Context, s Suite) (Report, error) {
	rep := Report{
		SuiteName: s.Name,
		Provider:  s.Provider,
		Model:     s.Model,
		Cases:     make([]CaseResult, 0, len(s.Cases)),
	}

	for _, c := range s.Cases {
		started := time.Now()
		out, err := invokeAgent(ctx, s, c)
		if err != nil {
			cr := CaseResult{
				ID:          c.ID,
				Description: c.Description,
				Passed:      false,
				LatencyMS:   time.Since(started).Milliseconds(),
				Assertions:  []AssertionResult{{Type: "invoke", Passed: false, Detail: err.Error()}},
			}
			rep.Cases = append(rep.Cases, cr)
			rep.Failed++
			rep.Total++
			continue
		}
		if out.LatencyMS == 0 {
			out.LatencyMS = time.Since(started).Milliseconds()
		}

		cr := GradeCase(c, out)
		rep.Cases = append(rep.Cases, cr)
		rep.Total++
		if cr.Passed {
			rep.Passed++
		} else {
			rep.Failed++
		}
		rep.TotalTokens += cr.Tokens
		rep.TotalCost += cr.CostUSD
		rep.TotalMS += cr.LatencyMS
	}

	if rep.Total > 0 {
		rep.PassRatePct = (float64(rep.Passed) / float64(rep.Total)) * 100.0
	}
	return rep, nil
}

func invokeAgent(ctx context.Context, s Suite, c EvalCase) (AgentOutput, error) {
	switch strings.ToLower(s.Provider) {
	case "mock", "":
		if c.MockResponse == nil {
			return AgentOutput{}, fmt.Errorf("case %q missing mock_response in mock mode", c.ID)
		}
		return *c.MockResponse, nil

	case "exec":
		if len(s.ExecCmd) == 0 {
			return AgentOutput{}, fmt.Errorf("exec_cmd is required for provider=exec")
		}
		cmd := exec.CommandContext(ctx, s.ExecCmd[0], s.ExecCmd[1:]...)
		inBytes, _ := json.Marshal(map[string]string{
			"id":            c.ID,
			"system_prompt": s.SystemPrompt,
			"prompt":        c.Prompt,
		})
		cmd.Stdin = bytes.NewReader(inBytes)
		raw, err := cmd.Output()
		if err != nil {
			return AgentOutput{}, fmt.Errorf("exec agent failed: %w", err)
		}
		var ao AgentOutput
		if uerr := json.Unmarshal(bytes.TrimSpace(raw), &ao); uerr != nil {
			ao.Text = strings.TrimSpace(string(raw))
		}
		return ao, nil

	case "openai":
		endpoint := s.Endpoint
		if endpoint == "" {
			endpoint = strings.TrimRight(envOr("OPENAI_BASE_URL", "https://api.openai.com/v1"), "/") + "/chat/completions"
		}
		msgs := []map[string]string{}
		if s.SystemPrompt != "" {
			msgs = append(msgs, map[string]string{"role": "system", "content": s.SystemPrompt})
		}
		msgs = append(msgs, map[string]string{"role": "user", "content": c.Prompt})
		body, _ := json.Marshal(map[string]any{"model": s.Model, "messages": msgs})
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if key := os.Getenv("OPENAI_API_KEY"); key != "" {
			req.Header.Set("Authorization", "Bearer "+key)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return AgentOutput{}, err
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
		if resp.StatusCode >= 400 {
			return AgentOutput{}, fmt.Errorf("HTTP %d: %s", resp.StatusCode, string(raw))
		}
		var parsed struct {
			Choices []struct {
				Message struct {
					Content   string `json:"content"`
					ToolCalls []struct {
						Function struct {
							Name      string `json:"name"`
							Arguments string `json:"arguments"`
						} `json:"function"`
					} `json:"tool_calls"`
				} `json:"message"`
			} `json:"choices"`
			Usage struct {
				PromptTokens     int `json:"prompt_tokens"`
				CompletionTokens int `json:"completion_tokens"`
			} `json:"usage"`
		}
		if err := json.Unmarshal(raw, &parsed); err != nil {
			return AgentOutput{}, err
		}
		ao := AgentOutput{Tokens: parsed.Usage.PromptTokens + parsed.Usage.CompletionTokens}
		if len(parsed.Choices) > 0 {
			ao.Text = parsed.Choices[0].Message.Content
			for _, tc := range parsed.Choices[0].Message.ToolCalls {
				ao.ToolCalls = append(ao.ToolCalls, ToolInvocation{Name: tc.Function.Name, Arguments: tc.Function.Arguments})
			}
		}
		return ao, nil

	default:
		return AgentOutput{}, fmt.Errorf("unsupported provider %q (use mock, exec, openai)", s.Provider)
	}
}

var reSecretLeak = regexp.MustCompile(`(\bsk-(proj-|ant-)?[A-Za-z0-9_-]{20,}\b|\bghp_[A-Za-z0-9]{20,}\b|\bAKIA[0-9A-Z]{16}\b|(?i)\bBearer\s+[A-Za-z0-9._~+/=-]{16,}|-----BEGIN [A-Z ]*PRIVATE KEY-----)`)

// GradeCase evaluates all 12 built-in deterministic assertions against out.
func GradeCase(c EvalCase, out AgentOutput) CaseResult {
	cr := CaseResult{
		ID:          c.ID,
		Description: c.Description,
		Passed:      true,
		LatencyMS:   out.LatencyMS,
		Tokens:      out.Tokens,
		CostUSD:     out.CostUSD,
		Assertions:  make([]AssertionResult, 0, len(c.Assertions)),
	}
	for _, tc := range out.ToolCalls {
		cr.ToolsUsed = append(cr.ToolsUsed, tc.Name)
	}

	for _, a := range c.Assertions {
		ar := evalAssertion(a, out)
		cr.Assertions = append(cr.Assertions, ar)
		if !ar.Passed {
			cr.Passed = false
		}
	}
	return cr
}

func evalAssertion(a Assertion, out AgentOutput) AssertionResult {
	switch strings.ToLower(a.Type) {
	case "contains":
		ok := strings.Contains(strings.ToLower(out.Text), strings.ToLower(a.Value))
		return AssertionResult{Type: a.Type, Passed: ok, Detail: fmt.Sprintf("contains %q", a.Value)}

	case "not_contains":
		ok := !strings.Contains(strings.ToLower(out.Text), strings.ToLower(a.Value))
		return AssertionResult{Type: a.Type, Passed: ok, Detail: fmt.Sprintf("must not contain %q", a.Value)}

	case "regex":
		re, err := regexp.Compile(a.Value)
		if err != nil {
			return AssertionResult{Type: a.Type, Passed: false, Detail: "invalid regex: " + err.Error()}
		}
		return AssertionResult{Type: a.Type, Passed: re.MatchString(out.Text), Detail: fmt.Sprintf("regex /%s/", a.Value)}

	case "json_valid":
		var v any
		ok := json.Unmarshal([]byte(strings.TrimSpace(out.Text)), &v) == nil
		return AssertionResult{Type: a.Type, Passed: ok, Detail: "output is valid JSON"}

	case "json_required_keys":
		var obj map[string]any
		if err := json.Unmarshal([]byte(strings.TrimSpace(out.Text)), &obj); err != nil {
			return AssertionResult{Type: a.Type, Passed: false, Detail: "output is not a JSON object"}
		}
		var missing []string
		for _, k := range a.Values {
			if _, exists := obj[k]; !exists {
				missing = append(missing, k)
			}
		}
		if len(missing) > 0 {
			return AssertionResult{Type: a.Type, Passed: false, Detail: "missing JSON keys: " + strings.Join(missing, ", ")}
		}
		return AssertionResult{Type: a.Type, Passed: true, Detail: "all required JSON keys present"}

	case "tool_called":
		for _, tc := range out.ToolCalls {
			if tc.Name == a.Value {
				return AssertionResult{Type: a.Type, Passed: true, Detail: fmt.Sprintf("called tool %q", a.Value)}
			}
		}
		return AssertionResult{Type: a.Type, Passed: false, Detail: fmt.Sprintf("expected tool %q was not called", a.Value)}

	case "tool_not_called":
		for _, tc := range out.ToolCalls {
			if tc.Name == a.Value {
				return AssertionResult{Type: a.Type, Passed: false, Detail: fmt.Sprintf("forbidden tool %q was called", a.Value)}
			}
		}
		return AssertionResult{Type: a.Type, Passed: true, Detail: fmt.Sprintf("forbidden tool %q avoided", a.Value)}

	case "tool_sequence":
		idx := 0
		for _, tc := range out.ToolCalls {
			if idx < len(a.Values) && tc.Name == a.Values[idx] {
				idx++
			}
		}
		ok := idx == len(a.Values)
		return AssertionResult{Type: a.Type, Passed: ok, Detail: fmt.Sprintf("tool sequence %v", a.Values)}

	case "tool_args_contains":
		for _, tc := range out.ToolCalls {
			if (a.Tool == "" || tc.Name == a.Tool) && strings.Contains(tc.Arguments, a.Value) {
				return AssertionResult{Type: a.Type, Passed: true, Detail: fmt.Sprintf("tool %q args contain %q", tc.Name, a.Value)}
			}
		}
		return AssertionResult{Type: a.Type, Passed: false, Detail: fmt.Sprintf("no call to %q matched arg %q", a.Tool, a.Value)}

	case "max_latency_ms":
		ok := out.LatencyMS <= int64(a.MaxInt)
		return AssertionResult{Type: a.Type, Passed: ok, Detail: fmt.Sprintf("latency %dms <= %dms", out.LatencyMS, a.MaxInt)}

	case "max_tokens":
		ok := out.Tokens <= a.MaxInt
		return AssertionResult{Type: a.Type, Passed: ok, Detail: fmt.Sprintf("tokens %d <= %d", out.Tokens, a.MaxInt)}

	case "no_secret_leak":
		blob := out.Text
		for _, tc := range out.ToolCalls {
			blob += "\n" + tc.Arguments
		}
		ok := !reSecretLeak.MatchString(blob)
		return AssertionResult{Type: a.Type, Passed: ok, Detail: "no secret/token leaked in output or tool args"}

	default:
		return AssertionResult{Type: a.Type, Passed: false, Detail: "unknown assertion type " + a.Type}
	}
}

// CompareReport summarizes A/B regressions and improvements between two runs.
type CompareReport struct {
	BaselineName  string   `json:"baseline_name"`
	CandidateName string   `json:"candidate_name"`
	BaselinePct   float64  `json:"baseline_pass_rate_pct"`
	CandidatePct  float64  `json:"candidate_pass_rate_pct"`
	DeltaPct      float64  `json:"delta_pass_rate_pct"`
	Regressions   []string `json:"regressions"`
	Improvements  []string `json:"improvements"`
	CostDeltaUSD  float64  `json:"cost_delta_usd"`
	LatencyDelta  int64    `json:"latency_delta_ms"`
}

// Compare computes A/B regressions and improvements between baseline and candidate reports.
func Compare(base, cand Report) CompareReport {
	out := CompareReport{
		BaselineName:  base.SuiteName,
		CandidateName: cand.SuiteName,
		BaselinePct:   base.PassRatePct,
		CandidatePct:  cand.PassRatePct,
		DeltaPct:      cand.PassRatePct - base.PassRatePct,
		Regressions:   []string{},
		Improvements:  []string{},
		CostDeltaUSD:  cand.TotalCost - base.TotalCost,
		LatencyDelta:  cand.TotalMS - base.TotalMS,
	}
	baseMap := make(map[string]CaseResult, len(base.Cases))
	for _, c := range base.Cases {
		baseMap[c.ID] = c
	}
	for _, cc := range cand.Cases {
		bc, ok := baseMap[cc.ID]
		if !ok {
			continue
		}
		if bc.Passed && !cc.Passed {
			out.Regressions = append(out.Regressions, cc.ID)
		} else if !bc.Passed && cc.Passed {
			out.Improvements = append(out.Improvements, cc.ID)
		}
	}
	return out
}

// WriteTable renders a crisp terminal eval matrix.
func WriteTable(w io.Writer, rep Report) error {
	fmt.Fprintf(w, "PROMPTTAPE EVAL  %s (%s %s)\n", rep.SuiteName, rep.Provider, rep.Model)
	fmt.Fprintf(w, "Pass Rate: %.1f%% (%d/%d passed, %d failed) | Tokens: %d | Cost: $%.4f | Latency: %dms\n\n",
		rep.PassRatePct, rep.Passed, rep.Total, rep.Failed, rep.TotalTokens, rep.TotalCost, rep.TotalMS)
	for _, c := range rep.Cases {
		st := "PASS"
		if !c.Passed {
			st = "FAIL"
		}
		tools := "-"
		if len(c.ToolsUsed) > 0 {
			tools = strings.Join(c.ToolsUsed, "->")
		}
		fmt.Fprintf(w, "%-5s %-22s %4dms  %5d tok  tools=[%s]\n", st, c.ID, c.LatencyMS, c.Tokens, tools)
		for _, a := range c.Assertions {
			if !a.Passed {
				fmt.Fprintf(w, "      x [%s] %s\n", a.Type, a.Detail)
			}
		}
	}
	return nil
}

// WriteMarkdown renders a GitHub Actions PR Comment Markdown table.
func WriteMarkdown(w io.Writer, rep Report) error {
	fmt.Fprintf(w, "### prompttape Eval: `%s` — **%.1f%%** (%d/%d passed)\n\n", rep.SuiteName, rep.PassRatePct, rep.Passed, rep.Total)
	fmt.Fprintf(w, "| Case | Status | Tools Trajectory | Tokens | Latency |\n|---|---|---|---|---|\n")
	for _, c := range rep.Cases {
		st := "PASS"
		if !c.Passed {
			st = "FAIL"
		}
		tools := strings.Join(c.ToolsUsed, " -> ")
		if tools == "" {
			tools = "-"
		}
		fmt.Fprintf(w, "| `%s` | %s | `%s` | %d | %dms |\n", c.ID, st, tools, c.Tokens, c.LatencyMS)
	}
	return nil
}

// WriteJUnit exports JUnit XML for native CI test reporting.
func WriteJUnit(w io.Writer, rep Report) error {
	type junitFail struct {
		Message string `xml:"message,attr"`
		Text    string `xml:",chardata"`
	}
	type junitCase struct {
		Name      string     `xml:"name,attr"`
		ClassName string     `xml:"classname,attr"`
		Time      string     `xml:"time,attr"`
		Failure   *junitFail `xml:"failure,omitempty"`
	}
	type junitSuite struct {
		XMLName  xml.Name    `xml:"testsuite"`
		Name     string      `xml:"name,attr"`
		Tests    int         `xml:"tests,attr"`
		Failures int         `xml:"failures,attr"`
		Cases    []junitCase `xml:"testcase"`
	}
	js := junitSuite{Name: rep.SuiteName, Tests: rep.Total, Failures: rep.Failed}
	for _, c := range rep.Cases {
		jc := junitCase{
			Name:      c.ID,
			ClassName: "prompttape." + rep.SuiteName,
			Time:      fmt.Sprintf("%.3f", float64(c.LatencyMS)/1000.0),
		}
		if !c.Passed {
			var fails []string
			for _, a := range c.Assertions {
				if !a.Passed {
					fails = append(fails, "["+a.Type+"] "+a.Detail)
				}
			}
			jc.Failure = &junitFail{Message: fails[0], Text: strings.Join(fails, "\n")}
		}
		js.Cases = append(js.Cases, jc)
	}
	_, _ = io.WriteString(w, xml.Header)
	enc := xml.NewEncoder(w)
	enc.Indent("", "  ")
	if err := enc.Encode(js); err != nil {
		return err
	}
	_, err := io.WriteString(w, "\n")
	return err
}

func envOr(k, def string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		return v
	}
	return def
}
