package preflight

import "testing"

func TestNewResult(t *testing.T) {
	got := NewResult("exampleCheck", OutcomePass, "configuration is valid")
	want := Result{
		Check:   "exampleCheck",
		Outcome: OutcomePass,
		Message: "configuration is valid",
	}
	if got != want {
		t.Fatalf("NewResult() = %#v, want %#v", got, want)
	}
}

func TestNewResultWithFailureKind(t *testing.T) {
	got := NewResult(
		"exampleCheck",
		OutcomeFail,
		"service is unreachable",
		WithFailureKind(FailureUnreachable),
	)
	if got.Failure != FailureUnreachable {
		t.Fatalf("NewResult().Failure = %q, want %q", got.Failure, FailureUnreachable)
	}
}

func TestNewResultIgnoresNilOptions(t *testing.T) {
	got := NewResult("exampleCheck", OutcomeSkipped, "not selected", nil)
	if got.Check != "exampleCheck" || got.Outcome != OutcomeSkipped || got.Message != "not selected" {
		t.Fatalf("NewResult() = %#v", got)
	}
}
