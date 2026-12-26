package preflight

import (
	"context"
	"fmt"
	"sort"
	"strings"

	apiv2 "github.com/wandb/operator/api/v2"
)

func RunWandbServiceAccountSelectionCheck(_ context.Context, spec *apiv2.WeightsAndBiasesSpec, _ Env) Result {
	serviceAccount := spec.Wandb.ServiceAccount
	if result := invalidServiceAccountName(WandbServiceAccountSelectionCheck,
		"spec.wandb.serviceAccount.serviceAccountName", serviceAccount.ServiceAccountName); result != nil {
		return *result
	}
	return serviceAccountSelectionPass(WandbServiceAccountSelectionCheck, "W&B", serviceAccountVariant(serviceAccount.Create))
}

func RunManagedClickHouseServiceAccountSelectionCheck(
	_ context.Context,
	spec *apiv2.WeightsAndBiasesSpec,
	_ Env,
) Result {
	selected := map[string]VariantName{}
	if len(spec.ClickHouse) == 0 {
		selected[apiv2.DefaultInstanceName] = VariantServiceAccountCreated
	}
	for name, clickHouse := range spec.ClickHouse {
		if clickHouse.ExternalClickHouse != nil {
			continue
		}
		if clickHouse.ManagedClickHouse == nil {
			selected[name] = VariantServiceAccountCreated
			continue
		}
		serviceAccount := clickHouse.ManagedClickHouse.ServiceAccount
		if result := invalidServiceAccountName(ManagedClickHouseServiceAccountSelectionCheck,
			fmt.Sprintf("spec.clickhouse.%s.managedClickhouse.serviceAccount.serviceAccountName", name),
			serviceAccount.ServiceAccountName); result != nil {
			return *result
		}
		selected[name] = serviceAccountVariant(serviceAccount.Create)
	}
	if len(selected) == 0 {
		return Result{
			Check:   ManagedClickHouseServiceAccountSelectionCheck,
			Outcome: OutcomeSkipped,
			Message: "no managed ClickHouse instance selects a service account",
		}
	}
	return managedClickHouseServiceAccountSelectionPass(selected)
}

func RunManagedKafkaServiceAccountSelectionCheck(_ context.Context, spec *apiv2.WeightsAndBiasesSpec, _ Env) Result {
	serviceAccount := apiv2.ManagedServiceAccountSpec{}
	if spec.Kafka.ManagedKafka != nil {
		serviceAccount = spec.Kafka.ManagedKafka.ServiceAccount
	}
	if result := invalidServiceAccountName(ManagedKafkaServiceAccountSelectionCheck,
		"spec.kafka.managedKafka.serviceAccount.serviceAccountName", serviceAccount.ServiceAccountName); result != nil {
		return *result
	}
	return serviceAccountSelectionPass(ManagedKafkaServiceAccountSelectionCheck, "managed Kafka",
		serviceAccountVariant(serviceAccount.Create))
}

func serviceAccountVariant(create *bool) VariantName {
	if create == nil || *create {
		return VariantServiceAccountCreated
	}
	return VariantServiceAccountExisting
}

func invalidServiceAccountName(check, fieldPath, name string) *Result {
	if strings.TrimSpace(name) == name {
		return nil
	}
	return &Result{
		Check:   check,
		Outcome: OutcomeFail,
		Message: fieldPath + " must not contain leading or trailing whitespace",
	}
}

func serviceAccountSelectionPass(check, component string, variant VariantName) Result {
	return Result{
		Check:   check,
		Outcome: OutcomePass,
		Message: fmt.Sprintf("selected %s service account: %s", component, variant),
	}
}

func managedClickHouseServiceAccountSelectionPass(selected map[string]VariantName) Result {
	instances := make([]string, 0, len(selected))
	for instance := range selected {
		instances = append(instances, instance)
	}
	sort.Strings(instances)
	parts := make([]string, 0, len(instances))
	for _, instance := range instances {
		parts = append(parts, fmt.Sprintf("%s=%s", instance, selected[instance]))
	}
	return Result{
		Check:   ManagedClickHouseServiceAccountSelectionCheck,
		Outcome: OutcomePass,
		Message: "selected managed ClickHouse service accounts: " + strings.Join(parts, ", "),
	}
}
