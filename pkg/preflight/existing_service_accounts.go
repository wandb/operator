package preflight

import (
	"context"
	"fmt"
	"strings"

	apiv2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/infra/managed/clickhouse/altinity"
	"github.com/wandb/operator/internal/controller/infra/managed/kafka/bufstream"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
)

const defaultWandbServiceAccountName = "wandb-app"

func usesExistingServiceAccount(create *bool) bool {
	return create != nil && !*create
}

// RunWandbExistingServiceAccountCheck verifies the application identity selected with create: false.
func RunWandbExistingServiceAccountCheck(
	ctx context.Context,
	serviceAccount *apiv2.ServiceAccountSpec,
	env Env,
) Result {
	name := serviceAccount.ServiceAccountName
	if name == "" {
		name = defaultWandbServiceAccountName
	}
	return runExistingServiceAccountCheck(ctx, WandbExistingServiceAccountCheck,
		"spec.wandb.serviceAccount", env.Namespace, name, env)
}

// RunManagedClickHouseExistingServiceAccountCheck verifies one managed ClickHouse identity selected with create: false.
func RunManagedClickHouseExistingServiceAccountCheck(
	ctx context.Context,
	managed *apiv2.ManagedClickHouseSpec,
	env Env,
) Result {
	namespace := managed.Namespace
	if namespace == "" {
		namespace = env.Namespace
	}

	name := managed.ServiceAccount.ServiceAccountName
	if name == "" {
		name = managed.Name
	}
	if name == "" {
		instance, ok := clickHouseInstanceFromFieldPath(env.FieldPath)
		if !ok || env.CRName == "" {
			return NewResult(ManagedClickHouseExistingServiceAccountCheck, OutcomeFail,
				"cannot determine the default managed ClickHouse ServiceAccount name from CR metadata")
		}
		name = altinity.DefaultSpecName(env.CRName, instance)
	}

	return runExistingServiceAccountCheck(ctx, ManagedClickHouseExistingServiceAccountCheck,
		serviceAccountFieldPath(env.FieldPath, "spec.clickhouse.*.managedClickhouse"), namespace, name, env)
}

// RunManagedKafkaExistingServiceAccountCheck verifies the Bufstream identity selected with create: false.
func RunManagedKafkaExistingServiceAccountCheck(
	ctx context.Context,
	managed *apiv2.ManagedKafkaSpec,
	env Env,
) Result {
	namespace := managed.Namespace
	if namespace == "" {
		namespace = env.Namespace
	}

	name := managed.ServiceAccount.ServiceAccountName
	if name == "" {
		name = managed.Name
	}
	if name == "" {
		if env.CRName == "" {
			return NewResult(ManagedKafkaExistingServiceAccountCheck, OutcomeFail,
				"cannot determine the default managed Kafka ServiceAccount name from CR metadata")
		}
		name = bufstream.DefaultSpecName(env.CRName, apiv2.DefaultInstanceName)
	}

	return runExistingServiceAccountCheck(ctx, ManagedKafkaExistingServiceAccountCheck,
		serviceAccountFieldPath(env.FieldPath, "spec.kafka.managedKafka"), namespace, name, env)
}

func runExistingServiceAccountCheck(
	ctx context.Context,
	check string,
	fieldPath string,
	namespace string,
	name string,
	env Env,
) Result {
	if env.Reader == nil {
		return NewResult(check, OutcomeSkipped, "cluster reads are not available")
	}
	if namespace == "" {
		return NewResult(check, OutcomeFail, fieldPath+" selects an existing ServiceAccount but its namespace is empty")
	}
	if name == "" {
		return NewResult(check, OutcomeFail, fieldPath+" selects an existing ServiceAccount but its name is empty")
	}
	if strings.TrimSpace(name) != name {
		return NewResult(check, OutcomeFail, fieldPath+".serviceAccountName must not contain leading or trailing whitespace")
	}

	key := types.NamespacedName{Namespace: namespace, Name: name}
	serviceAccount := &corev1.ServiceAccount{}
	if err := env.Reader.Get(ctx, key, serviceAccount); err != nil {
		if apierrors.IsNotFound(err) {
			return NewResult(check, OutcomeFail,
				fmt.Sprintf("%s references missing ServiceAccount %s", fieldPath, key.String()))
		}
		return NewResult(check, OutcomeUnknown,
			fmt.Sprintf("read ServiceAccount %s for %s: %v", key.String(), fieldPath, err))
	}

	return NewResult(check, OutcomePass, fmt.Sprintf("ServiceAccount %s exists", key.String()))
}

func clickHouseInstanceFromFieldPath(fieldPath string) (string, bool) {
	const prefix = "spec.clickhouse."
	const suffix = ".managedClickhouse"
	if !strings.HasPrefix(fieldPath, prefix) || !strings.HasSuffix(fieldPath, suffix) {
		return "", false
	}
	instance := strings.TrimSuffix(strings.TrimPrefix(fieldPath, prefix), suffix)
	return instance, instance != ""
}

func serviceAccountFieldPath(fieldPath, fallback string) string {
	if fieldPath == "" {
		fieldPath = fallback
	}
	return fieldPath + ".serviceAccount"
}
