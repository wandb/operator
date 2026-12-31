package preflight

import (
	"context"
	"fmt"

	apiv2 "github.com/wandb/operator/api/v2"
)

func RunEmailSelectionCheck(_ context.Context, spec *apiv2.WeightsAndBiasesSpec, _ Env) Result {
	if spec.Wandb.Notifications == nil || spec.Wandb.Notifications.Email == nil {
		return Result{
			Check:   EmailSelectionCheck,
			Outcome: OutcomeSkipped,
			Message: "email notifications are not configured",
		}
	}

	email := spec.Wandb.Notifications.Email
	switch {
	case email.Sink == nil && email.SMTP == nil:
		return emailSelectionFailure("configure exactly one of sink or smtp")
	case email.Sink != nil && email.SMTP != nil:
		return emailSelectionFailure("configure exactly one of sink or smtp")
	case email.Sink != nil:
		if message := invalidEmailValueOrSecret("sink", *email.Sink); message != "" {
			return emailSelectionFailure(message)
		}
		return emailSelectionPass(VariantEmailSink)
	default:
		fields := []struct {
			name  string
			value apiv2.ValueOrSecret
		}{
			{name: "smtp.host", value: email.SMTP.Host},
			{name: "smtp.port", value: email.SMTP.Port},
			{name: "smtp.username", value: email.SMTP.Username},
			{name: "smtp.password", value: email.SMTP.Password},
		}
		for _, field := range fields {
			if message := invalidEmailValueOrSecret(field.name, field.value); message != "" {
				return emailSelectionFailure(message)
			}
		}
		return emailSelectionPass(VariantEmailSMTP)
	}
}

func invalidEmailValueOrSecret(field string, value apiv2.ValueOrSecret) string {
	if value.IsZero() {
		return field + " requires a value or Secret reference"
	}
	if value.Value != "" && value.SecretKeyRef() != nil {
		return field + " must set exactly one of value or valueFrom"
	}
	if value.ValueFrom != nil && value.ValueFrom.SecretKeyRef == nil {
		return field + ".valueFrom requires secretKeyRef"
	}
	return ""
}

func emailSelectionPass(variant VariantName) Result {
	return Result{
		Check:   EmailSelectionCheck,
		Outcome: OutcomePass,
		Message: "selected email configuration: " + string(variant),
	}
}

func emailSelectionFailure(message string) Result {
	return Result{
		Check:   EmailSelectionCheck,
		Outcome: OutcomeFail,
		Message: fmt.Sprintf("spec.wandb.notifications.email: %s", message),
	}
}
