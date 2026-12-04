package preflight

import (
	"context"
	"fmt"
	"strings"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"oras.land/oras-go/v2/registry/remote/credentials"
)

// RunImagePullSecretsCheck verifies that every configured image-pull Secret is usable by Kubernetes and ORAS.
func RunImagePullSecretsCheck(ctx context.Context, references *[]corev1.LocalObjectReference, env Env) Result {
	if env.Reader == nil {
		return NewResult(ImagePullSecretsCheck, OutcomeSkipped, "cluster reads are not available")
	}
	if references == nil || len(*references) == 0 {
		return NewResult(ImagePullSecretsCheck, OutcomePass, "no image-pull Secrets are configured")
	}
	if env.Namespace == "" {
		return NewResult(ImagePullSecretsCheck, OutcomeFail,
			"spec.global.imagePullSecrets is configured but the CR has no namespace")
	}

	reads := map[types.NamespacedName]secretRead{}
	var problems, unreadable []string
	for i, reference := range *references {
		path := fmt.Sprintf("spec.global.imagePullSecrets[%d]", i)
		if reference.Name == "" {
			problems = append(problems, path+" does not name a Secret")
			continue
		}

		name := types.NamespacedName{Namespace: env.Namespace, Name: reference.Name}
		read, ok := reads[name]
		if !ok {
			secret := &corev1.Secret{}
			read = secretRead{secret: secret, err: env.Reader.Get(ctx, name, secret)}
			reads[name] = read
		}
		if read.err != nil {
			if apierrors.IsNotFound(read.err) {
				problems = append(problems, fmt.Sprintf("%s references missing Secret %s", path, name.String()))
			} else {
				unreadable = append(unreadable, fmt.Sprintf("read Secret %s for %s: %v", name.String(), path, read.err))
			}
			continue
		}

		if read.secret.Type != corev1.SecretTypeDockerConfigJson {
			problems = append(problems, fmt.Sprintf("Secret %s has type %q, want %q",
				name.String(), read.secret.Type, corev1.SecretTypeDockerConfigJson))
			continue
		}
		config, ok := read.secret.Data[corev1.DockerConfigJsonKey]
		if !ok || len(config) == 0 {
			problems = append(problems, fmt.Sprintf("Secret %s has no non-empty %q key",
				name.String(), corev1.DockerConfigJsonKey))
			continue
		}
		if _, err := credentials.NewMemoryStoreFromDockerConfig(config); err != nil {
			problems = append(problems, fmt.Sprintf("Secret %s key %q is not valid Docker configuration JSON: %v",
				name.String(), corev1.DockerConfigJsonKey, err))
		}
	}

	problems = uniqueSorted(problems)
	unreadable = uniqueSorted(unreadable)
	if len(problems) > 0 {
		message := "invalid image-pull Secrets: " + strings.Join(problems, "; ")
		if len(unreadable) > 0 {
			message += "; could not verify: " + strings.Join(unreadable, "; ")
		}
		return NewResult(ImagePullSecretsCheck, OutcomeFail, message)
	}
	if len(unreadable) > 0 {
		return NewResult(ImagePullSecretsCheck, OutcomeUnknown,
			"could not verify image-pull Secrets: "+strings.Join(unreadable, "; "))
	}
	return NewResult(ImagePullSecretsCheck, OutcomePass,
		fmt.Sprintf("verified %d image-pull Secret reference(s) across %d Secret(s)", len(*references), len(reads)))
}
