package main

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"
)

func TestCLIDemoAndRunSuite(t *testing.T) {
	var out, errBuf bytes.Buffer
	if code := run([]string{"version"}, &out, &errBuf); code != 0 || !strings.Contains(out.String(), "prompttape 0.1.0") {
		t.Fatalf("version failed: code=%d out=%q", code, out.String())
	}

	out.Reset()
	if code := run([]string{"demo"}, &out, &errBuf); code != 0 {
		t.Fatalf("demo failed: code=%d err=%s", code, errBuf.String())
	}
	for _, want := range []string{"40.0%", "100.0%", "+60.0%", "Regressions:  0"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("expected demo output to contain %q:\n%s", want, out.String())
		}
	}

	// Verify running example suite + saving JSON report + comparing with self (0 regressions)
	repPath := filepath.Join(t.TempDir(), "r.json")
	out.Reset()
	if code := run([]string{"run", "--save-report", repPath, "../../examples/evals.json"}, &out, &errBuf); code != 0 {
		t.Fatalf("run examples/evals.json failed: code=%d err=%s\nout=%s", code, errBuf.String(), out.String())
	}
	out.Reset()
	if code := run([]string{"compare", repPath, repPath}, &out, &errBuf); code != 0 || !strings.Contains(out.String(), "Regressions:  0") {
		t.Fatalf("compare failed: code=%d out=%s", code, out.String())
	}
}
