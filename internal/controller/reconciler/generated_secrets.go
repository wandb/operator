package reconciler

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"

	apiv2 "github.com/wandb/operator/api/v2"
	corev1 "k8s.io/api/core/v1"
	ctrlclient "sigs.k8s.io/controller-runtime/pkg/client"
)

// Hash only generated credentials actually consumed by this workload. Infra
// credentials can rotate independently without requiring schema migrations.
func generatedSecretChecksum(ctx context.Context, client ctrlclient.Client, wandb *apiv2.WeightsAndBiases, envs []corev1.EnvVar) (string, error) {
	values := map[string][]byte{}
	for _, env := range envs {
		if env.ValueFrom == nil || env.ValueFrom.SecretKeyRef == nil {
			continue
		}
		ref := env.ValueFrom.SecretKeyRef
		for _, generated := range wandb.Status.GeneratedSecrets {
			if ref.Name != generated.Name || ref.Key != generated.Key {
				continue
			}
			var secret corev1.Secret
			if err := client.Get(ctx, ctrlclient.ObjectKey{Namespace: wandb.Namespace, Name: ref.Name}, &secret); err != nil {
				return "", err
			}
			value, ok := secret.Data[ref.Key]
			if !ok {
				return "", fmt.Errorf("generated secret %q is missing key %q", ref.Name, ref.Key)
			}
			values[ref.Name+"/"+ref.Key] = value
		}
	}
	data, err := json.Marshal(values)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", sha256.Sum256(data)), nil
}
