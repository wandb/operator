package preflight

import (
	"context"
	"strings"
	"testing"

	apiv2 "github.com/wandb/operator/api/v2"
)

func TestRunEmailSelectionCheck(t *testing.T) {
	tests := []struct {
		name          string
		notifications *apiv2.NotificationsSpec
		want          Outcome
		wantMessage   string
	}{
		{name: "notifications omitted", want: OutcomeSkipped, wantMessage: "not configured"},
		{name: "email omitted", notifications: &apiv2.NotificationsSpec{},
			want: OutcomeSkipped, wantMessage: "not configured"},
		{name: "email selects neither mode", notifications: emailNotifications(&apiv2.EmailSpec{}),
			want: OutcomeFail, wantMessage: "exactly one"},
		{name: "email selects both modes", notifications: emailNotifications(&apiv2.EmailSpec{
			Sink: emailValuePointer("smtp://mail.example.com:25"), SMTP: validEmailSMTP(),
		}), want: OutcomeFail, wantMessage: "exactly one"},
		{name: "literal sink", notifications: emailNotifications(&apiv2.EmailSpec{
			Sink: emailValuePointer("smtp://mail.example.com:25"),
		}), want: OutcomePass, wantMessage: "sink"},
		{name: "Secret-backed sink", notifications: emailNotifications(&apiv2.EmailSpec{
			Sink: emailSecretPointer("email", "sink"),
		}), want: OutcomePass, wantMessage: "sink"},
		{name: "empty sink", notifications: emailNotifications(&apiv2.EmailSpec{
			Sink: &apiv2.ValueOrSecret{},
		}), want: OutcomeFail, wantMessage: "sink requires"},
		{name: "sink sets literal and Secret", notifications: emailNotifications(&apiv2.EmailSpec{
			Sink: emailLiteralAndSecretPointer("smtp://mail.example.com:25", "email", "sink"),
		}), want: OutcomeFail, wantMessage: "exactly one of value or valueFrom"},
		{name: "SMTP", notifications: emailNotifications(&apiv2.EmailSpec{
			SMTP: validEmailSMTP(),
		}), want: OutcomePass, wantMessage: "smtp"},
		{name: "SMTP missing password", notifications: emailNotifications(&apiv2.EmailSpec{
			SMTP: func() *apiv2.EmailSMTPSpec {
				smtp := validEmailSMTP()
				smtp.Password = apiv2.ValueOrSecret{}
				return smtp
			}(),
		}), want: OutcomeFail, wantMessage: "smtp.password requires"},
		{name: "SMTP malformed valueFrom", notifications: emailNotifications(&apiv2.EmailSpec{
			SMTP: func() *apiv2.EmailSMTPSpec {
				smtp := validEmailSMTP()
				smtp.Host = apiv2.ValueOrSecret{ValueFrom: &apiv2.SecretValueSource{}}
				return smtp
			}(),
		}), want: OutcomeFail, wantMessage: "smtp.host.valueFrom requires secretKeyRef"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			spec := apiv2.WeightsAndBiasesSpec{
				Wandb: apiv2.WandbAppSpec{Notifications: tt.notifications},
			}
			got := RunEmailSelectionCheck(context.Background(), &spec, Env{})
			if got.Check != EmailSelectionCheck {
				t.Errorf("Check = %q, want %q", got.Check, EmailSelectionCheck)
			}
			if got.Outcome != tt.want {
				t.Errorf("Outcome = %q (%s), want %q", got.Outcome, got.Message, tt.want)
			}
			if !strings.Contains(got.Message, tt.wantMessage) {
				t.Errorf("Message = %q, want it to contain %q", got.Message, tt.wantMessage)
			}
		})
	}
}

func TestEmailSelectionCheckIsStatic(t *testing.T) {
	check := Checks[EmailSelectionCheck]
	if check.CRField != "spec" {
		t.Errorf("CRField = %q, want spec", check.CRField)
	}
	if check.Type != TypeStatic {
		t.Errorf("Type = %q, want %q", check.Type, TypeStatic)
	}
	if check.Variant != nil {
		t.Errorf("Variant = %#v; the selection check spans both email variants", check.Variant)
	}
}

func emailNotifications(email *apiv2.EmailSpec) *apiv2.NotificationsSpec {
	return &apiv2.NotificationsSpec{Email: email}
}

func emailValuePointer(value string) *apiv2.ValueOrSecret {
	return &apiv2.ValueOrSecret{Value: value}
}

func emailSecretPointer(name, key string) *apiv2.ValueOrSecret {
	value := apiv2.ValueFromSecret(name, key, false)
	return &value
}

func emailLiteralAndSecretPointer(value, name, key string) *apiv2.ValueOrSecret {
	result := apiv2.ValueFromSecret(name, key, false)
	result.Value = value
	return &result
}

func validEmailSMTP() *apiv2.EmailSMTPSpec {
	return &apiv2.EmailSMTPSpec{
		Host:     apiv2.ValueOrSecret{Value: "mail.example.com"},
		Port:     apiv2.ValueOrSecret{Value: "587"},
		Username: apiv2.ValueFromSecret("smtp", "username", false),
		Password: apiv2.ValueFromSecret("smtp", "password", false),
	}
}
