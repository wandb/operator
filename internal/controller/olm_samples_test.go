package controller

import (
	"os"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"

	wandbv2 "github.com/wandb/operator/api/v2"
)

// The OLM ActionRun sample runs the Application sample's triage command, and a
// run whose output holds no result line ends in InvalidResults.
func TestOLMApplicationSampleTriageEmitsResult(t *testing.T) {
	raw, err := os.ReadFile("../../config/olm/samples/apps_v2_application.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var app wandbv2.Application
	if err := yaml.UnmarshalStrict(raw, &app); err != nil {
		t.Fatal(err)
	}
	triage := app.Spec.Triage
	if triage == nil || len(triage.Command) != 1 || triage.Command[0] != "/bin/echo" {
		t.Fatalf("the sample no longer echoes its result; model its output here: %+v", triage)
	}
	results, err := parseActionJSONL([]byte(strings.Join(triage.Args, " ") + "\n"))
	if err != nil {
		t.Fatalf("sample triage output is not a valid action result: %v", err)
	}
	if len(results) != 1 || results[0].Severity != wandbv2.ActionSeverityPass {
		t.Fatalf("expected one passing result, got %+v", results)
	}
}
