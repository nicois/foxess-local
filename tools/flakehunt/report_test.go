package main

import (
	"strings"
	"testing"
)

// events builds a test2json stream from compact lines.
func events(lines ...string) *strings.Reader {
	return strings.NewReader(strings.Join(lines, "\n") + "\n")
}

func TestSummariseNamesFailingTestWithOutputAndSeed(t *testing.T) {
	r := summarise(events(
		`{"Action":"output","Package":"m/a","Output":"-test.shuffle 1234\n"}`,
		`{"Action":"run","Package":"m/a","Test":"TestOK"}`,
		`{"Action":"pass","Package":"m/a","Test":"TestOK"}`,
		`{"Action":"run","Package":"m/a","Test":"TestFlaky"}`,
		`{"Action":"pass","Package":"m/a","Test":"TestFlaky"}`,
		`{"Action":"run","Package":"m/a","Test":"TestFlaky"}`,
		`{"Action":"output","Package":"m/a","Test":"TestFlaky","Output":"    a_test.go:9: got 1, want 2\n"}`,
		`{"Action":"fail","Package":"m/a","Test":"TestFlaky"}`,
		`{"Action":"run","Package":"m/a","Test":"TestFlaky"}`,
		`{"Action":"pass","Package":"m/a","Test":"TestFlaky"}`,
		`{"Action":"fail","Package":"m/a"}`,
	))
	if len(r.failures) != 1 {
		t.Fatalf("failures = %+v, want just TestFlaky", r.failures)
	}
	f := r.failures[0]
	if f.pkg != "m/a" || f.test != "TestFlaky" || f.fails != 1 || f.runs != 3 {
		t.Errorf("failure = %+v, want m/a TestFlaky 1 of 3", f)
	}
	if !strings.Contains(f.output, "got 1, want 2") {
		t.Errorf("output = %q, want the failure's own lines", f.output)
	}
	if f.seed != "1234" {
		t.Errorf("seed = %q, want the package's shuffle seed", f.seed)
	}
}

// A subtest failure also fails its parent: name the subtest, not both.
func TestSummariseReportsTheSubtestNotItsParent(t *testing.T) {
	r := summarise(events(
		`{"Action":"run","Package":"m/a","Test":"TestP"}`,
		`{"Action":"run","Package":"m/a","Test":"TestP/case_2"}`,
		`{"Action":"fail","Package":"m/a","Test":"TestP/case_2"}`,
		`{"Action":"fail","Package":"m/a","Test":"TestP"}`,
	))
	if len(r.failures) != 1 || r.failures[0].test != "TestP/case_2" {
		t.Fatalf("failures = %+v, want only TestP/case_2", r.failures)
	}
}

// A package that dies (a timeout, a panic) without a failing test still
// fails the hunt, and names what was running.
func TestSummariseReportsAPackageTimeoutWithTheRunningTest(t *testing.T) {
	r := summarise(events(
		`{"Action":"run","Package":"m/b","Test":"TestSlow"}`,
		`{"Action":"output","Package":"m/b","Output":"panic: test timed out after 10m0s\n"}`,
		`{"Action":"output","Package":"m/b","Output":"\trunning tests:\n"}`,
		`{"Action":"output","Package":"m/b","Output":"\t\tTestSlow (8s)\n"}`,
		`{"Action":"fail","Package":"m/b"}`,
	))
	if len(r.failures) != 1 {
		t.Fatalf("failures = %+v, want the package", r.failures)
	}
	f := r.failures[0]
	if f.test != "" || !strings.Contains(f.output, "TestSlow (8s)") {
		t.Errorf("failure = %+v, want a package failure naming TestSlow", f)
	}
}

func TestSummariseIgnoresNonJSONLines(t *testing.T) {
	r := summarise(events(
		`# m/c [build output]`,
		`{"Action":"pass","Package":"m/c"}`,
	))
	if len(r.failures) != 0 {
		t.Errorf("failures = %+v, want none", r.failures)
	}
}

func TestSummariseLineGivesPackageVerdicts(t *testing.T) {
	for line, want := range map[string]string{
		`{"Action":"pass","Package":"m/a"}`:                "ok   m/a",
		`{"Action":"fail","Package":"m/b"}`:                "FAIL m/b",
		`{"Action":"fail","Package":"m/b","Test":"TestX"}`: "",
		`{"Action":"output","Package":"m/a"}`:              "",
		`not json`:                                         "",
	} {
		if got := summariseLine([]byte(line)); got != want {
			t.Errorf("summariseLine(%s) = %q, want %q", line, got, want)
		}
	}
}

func TestExcerptShowsATimeoutsRunningTests(t *testing.T) {
	out := strings.Repeat("noise\n", 50) + "panic: test timed out after 1h0m0s\n\trunning tests:\n\t\tTestSlow (8s)\n" +
		strings.Repeat("goroutine stack\n", 100)
	got := strings.Join(excerpt(failure{pkg: "m/b", output: out}, 10), "\n")
	if !strings.Contains(got, "TestSlow (8s)") || strings.Contains(got, "noise") {
		t.Errorf("excerpt = %q, want it to start at the panic and name TestSlow", got)
	}
}

func TestReplayRunsTheSubtestInTheSameOrder(t *testing.T) {
	got := replay(failure{pkg: "m/a", test: "TestP/case_2", seed: "99"}, options{count: 5, cpu: "1,4", race: true})
	want := "go test -race -run '^TestP$/^case_2$' -shuffle 99 -count 5 -cpu 1,4 m/a"
	if got != want {
		t.Errorf("replay = %q, want %q", got, want)
	}
}
