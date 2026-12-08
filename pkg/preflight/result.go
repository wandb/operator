package preflight

// ResultOption adds optional metadata to a Result returned by a preflight check.
// Keep the common path in NewResult's first three arguments and use options only
// for metadata that does not apply to every outcome.
type ResultOption func(*Result)

// NewResult creates a consistently populated result for any preflight check.
// Checks should use this instead of defining check-local result constructors.
func NewResult(check string, outcome Outcome, message string, options ...ResultOption) Result {
	result := Result{
		Check:   check,
		Outcome: outcome,
		Message: message,
	}
	for _, option := range options {
		if option != nil {
			option(&result)
		}
	}
	return result
}

// WithFailureKind classifies a failed result for Covers handling. It should
// only be used with OutcomeFail.
func WithFailureKind(kind FailureKind) ResultOption {
	return func(result *Result) {
		result.Failure = kind
	}
}
