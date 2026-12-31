package engine

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/AdamAkhlaq/womm/internal/config"
	"github.com/AdamAkhlaq/womm/internal/fingerprint"
	"github.com/AdamAkhlaq/womm/internal/schedule"
)

func someFingerprint(t *testing.T) *fingerprint.Check {
	t.Helper()

	made, err := fingerprint.OfCheck(&fingerprint.CheckInput{
		Definition: fingerprint.CheckDefinition{Run: "true", Timeout: 1}, Files: fingerprint.Files{}, Setup: fingerprint.NoSetup(),
		Machine: fingerprint.Machine{OS: "linux", Arch: "amd64"},
	})
	if err != nil {
		t.Fatal(err)
	}

	return &made
}

func TestCheckFingerprint(t *testing.T) {
	t.Parallel()

	made := someFingerprint(t)

	has := Fingerprinted(made)
	if got, err := has.Get(); err != nil || got != *made {
		t.Errorf("Get = %v, %v, want %v", got, err, *made)
	}

	for name, test := range map[string]struct {
		none CheckFingerprint
		want error
	}{
		"nothing said":      {want: errNoFingerprint},
		"a zero one":        {none: Fingerprinted(&fingerprint.Check{}), want: errNoFingerprint},
		"a reason":          {none: NotFingerprinted(errEnd), want: errEnd},
		"no reason":         {none: NotFingerprinted(nil), want: errNoFingerprint},
		"a reason and both": {none: CheckFingerprint{made: *made, why: errEnd}, want: errEnd},
	} {
		if got, err := test.none.Get(); !errors.Is(err, test.want) || got != (fingerprint.Check{}) {
			t.Errorf("%s: Get = %v, %v, want %v", name, got, err, test.want)
		}
	}
}

func TestFingerprintsAreAskedOnce(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		only    []string
		version string
		touched Touched
		answer  func(checks []string) map[string]CheckFingerprint
		// asked has the names of the checks, and calls what ran until setup.
		asked, calls string
		verdict      Verdict
		// want is why a has none, or nil if it has one.
		want error
	}{
		"all":              {asked: "a b c", calls: "versions-1 untouched fingerprints restore", verdict: RunPassed},
		"only some":        {only: []string{"b"}, asked: "a b", calls: "versions-1 untouched fingerprints restore", verdict: SelectedPassed},
		"after a failure":  {version: "exit 1", calls: "versions-1", verdict: CouldNotRun, want: errNoFingerprint},
		"after a change":   {touched: Touched{CopyFile: ".env"}, calls: "versions-1 untouched", verdict: CouldNotRun, want: errNoFingerprint},
		"nothing answered": {answer: func([]string) map[string]CheckFingerprint { return nil }, asked: "a b c", calls: "versions-1 untouched fingerprints restore", verdict: RunPassed, want: errNoFingerprint},
	} {
		f, _, calls := withCache(t, "true")
		f.Config.Checks = []config.Check{check("a", "true"), check("b", "true", "a"), check("c", "true")}
		f.Config.Parallel, f.Only = new(1), test.only // The calls are written down one after the other.

		if test.version != "" {
			f.Config.Versions = []string{test.version}
		}

		f.Untouched = func(context.Context) (Touched, error) {
			*calls = append(*calls, "untouched")

			return test.touched, nil
		}

		asked := ""
		f.Fingerprints = func(_ context.Context, checks []config.Check, versions []Result) map[string]CheckFingerprint {
			*calls = append(*calls, "fingerprints")

			if len(versions) != 1 || versions[0].State != Passed || len(versions[0].Output) != 64 {
				t.Errorf("%s: the versions are %+v", name, versions)
			}

			names := []string{}
			for i := range checks {
				names = append(names, checks[i].Name)
			}

			asked = strings.Join(names, " ")
			if test.answer != nil {
				return test.answer(names)
			}

			return map[string]CheckFingerprint{"a": Fingerprinted(someFingerprint(t))}
		}

		record := f.run(t.Context())
		if record.Verdict() != test.verdict || asked != test.asked {
			t.Errorf("%s: the verdict is %s and %q were asked for, want %s and %q", name, record.Verdict(), asked, test.verdict, test.asked)
		}

		if before := strings.Join((*calls)[:min(len(*calls), strings.Count(test.calls, " ")+1)], " "); before != test.calls {
			t.Errorf("%s: %q, want %q first", name, *calls, test.calls)
		}

		if slices.Contains(*calls, "fingerprints") != (test.asked != "") {
			t.Errorf("%s: %q", name, *calls)
		}

		got := record.Fingerprints["a"]
		if _, err := got.Get(); !errors.Is(err, test.want) {
			t.Errorf("%s: a has %v, want %v", name, err, test.want)
		}
	}
}

// Nothing that goes wrong there reaches the run.
func TestFingerprintsThatPanic(t *testing.T) {
	t.Parallel()

	f := setUp(t, &config.Config{Checks: []config.Check{check("a", "true"), check("b", "true")}})
	f.Fingerprints = func(context.Context, []config.Check, []Result) map[string]CheckFingerprint { panic("fault") }

	record := f.run(t.Context())
	if record.Verdict() != RunPassed || record.Err != nil || len(record.Fingerprints) != 2 {
		t.Errorf("the verdict is %s, Err = %v and there are %d fingerprints", record.Verdict(), record.Err, len(record.Fingerprints))
	}

	for name, none := range record.Fingerprints {
		_, err := none.Get()
		if fault, ok := errors.AsType[*schedule.PanicError](err); !ok || fault.Value != "fault" {
			t.Errorf("%s has %v, want the panic", name, err)
		}
	}
}

func TestFingerprintsAfterAStop(t *testing.T) {
	t.Parallel()

	f := setUp(t, &config.Config{Checks: []config.Check{check("a", "true")}})
	f.Fingerprints = func(context.Context, []config.Check, []Result) map[string]CheckFingerprint {
		t.Error("somebody asked")

		return nil
	}

	ended, cancel := context.WithCancel(t.Context())
	cancel()

	if record := f.run(ended); !record.Interrupted || record.Fingerprints != nil {
		t.Errorf("the record is %+v", record)
	}
}
