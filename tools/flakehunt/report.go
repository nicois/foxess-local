package main

import (
	"bufio"
	"encoding/json"
	"io"
	"slices"
	"strings"
)

// event is one line of `go test -json` (cmd/test2json).
type event struct {
	Action  string `json:"Action"`
	Package string `json:"Package"`
	Test    string `json:"Test"`
	Output  string `json:"Output"`
}

// failure is one failing test (or, with test empty, a package that
// failed without a failing test: a timeout, a panic, a build error).
type failure struct {
	pkg, test   string
	fails, runs int
	seed        string // the package's -test.shuffle seed, when shuffled
	output      string // the first failure's output
}

type report struct {
	failures []failure
}

const (
	shufflePrefix = "-test.shuffle "
	actionRun     = "run"
	actionPass    = "pass"
	actionFail    = "fail"
	actionOutput  = "output"
)

type key struct{ pkg, test string }

type tally struct {
	fails, runs int
	output      string
}

// collector accumulates a test2json stream.
type collector struct {
	tests     map[key]*tally
	running   map[key]*strings.Builder // output of each test's current run
	pkgOut    map[string]*strings.Builder
	pkgFailed map[string]bool
	seeds     map[string]string
}

// summarise reads a test2json stream and names every failure, worst
// first. A test whose subtest failed is not named itself.
func summarise(r io.Reader) report {
	c := collector{
		tests: map[key]*tally{}, running: map[key]*strings.Builder{},
		pkgOut: map[string]*strings.Builder{}, pkgFailed: map[string]bool{}, seeds: map[string]string{},
	}
	sc := bufio.NewScanner(r)
	sc.Buffer(nil, 1<<24) //nolint:mnd // a test2json line can carry a long output chunk
	for sc.Scan() {
		var e event
		if json.Unmarshal(sc.Bytes(), &e) != nil || e.Package == "" {
			continue
		}
		if e.Test == "" {
			c.packageEvent(e)
		} else {
			c.testEvent(e)
		}
	}
	return collect(c.tests, c.pkgOut, c.pkgFailed, c.seeds)
}

func (c *collector) packageEvent(e event) {
	switch e.Action {
	case actionOutput:
		b := c.pkgOut[e.Package]
		if b == nil {
			b = &strings.Builder{}
			c.pkgOut[e.Package] = b
		}
		_, _ = b.WriteString(e.Output)
		if s, ok := strings.CutPrefix(e.Output, shufflePrefix); ok {
			c.seeds[e.Package] = strings.TrimSpace(s)
		}
	case actionFail:
		c.pkgFailed[e.Package] = true
	}
}

func (c *collector) testEvent(e event) {
	k := key{e.Package, e.Test}
	t := c.tests[k]
	if t == nil {
		t = &tally{}
		c.tests[k] = t
	}
	switch e.Action {
	case actionRun:
		t.runs++
		c.running[k] = &strings.Builder{}
	case actionOutput:
		if b := c.running[k]; b != nil {
			_, _ = b.WriteString(e.Output)
		}
	case actionFail:
		t.fails++
		if t.output == "" && c.running[k] != nil {
			t.output = c.running[k].String()
		}
	}
}

func collect(tests map[key]*tally, pkgOut map[string]*strings.Builder,
	pkgFailed map[string]bool, seeds map[string]string,
) report {
	var rep report
	failedPkg := map[string]bool{}
	for k, t := range tests {
		if t.fails == 0 || hasFailingSubtest(tests, k) {
			continue
		}
		failedPkg[k.pkg] = true
		rep.failures = append(rep.failures, failure{
			pkg: k.pkg, test: k.test, fails: t.fails, runs: t.runs,
			seed: seeds[k.pkg], output: t.output,
		})
	}
	for pkg := range pkgFailed {
		if failedPkg[pkg] {
			continue
		}
		out := ""
		if b := pkgOut[pkg]; b != nil {
			out = b.String()
		}
		rep.failures = append(rep.failures, failure{pkg: pkg, fails: 1, seed: seeds[pkg], output: out})
	}
	slices.SortFunc(rep.failures, func(a, b failure) int {
		if c := b.fails - a.fails; c != 0 {
			return c
		}
		return strings.Compare(a.pkg+" "+a.test, b.pkg+" "+b.test)
	})
	return rep
}

func hasFailingSubtest(tests map[key]*tally, parent key) bool {
	for k, t := range tests {
		if k.pkg == parent.pkg && t.fails > 0 && strings.HasPrefix(k.test, parent.test+"/") {
			return true
		}
	}
	return false
}

// summariseLine is a package's verdict ("ok m/a", "FAIL m/b"), from one
// test2json line, or "".
func summariseLine(line []byte) string {
	var e event
	if json.Unmarshal(line, &e) != nil || e.Test != "" || e.Package == "" {
		return ""
	}
	switch e.Action {
	case actionPass:
		return "ok   " + e.Package
	case actionFail:
		return "FAIL " + e.Package
	}
	return ""
}
