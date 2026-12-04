package preflight

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	apiv2 "github.com/wandb/operator/api/v2"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
)

var (
	valueOrSecretType     = reflect.TypeOf(apiv2.ValueOrSecret{})
	envVarType            = reflect.TypeOf(corev1.EnvVar{})
	secretKeySelectorType = reflect.TypeOf(corev1.SecretKeySelector{})
	gatewaySecretRefType  = reflect.TypeOf(apiv2.SecretRef{})
)

type secretReference struct {
	path      string
	namespace string
	name      string
	keys      []secretKeyRequirement
}

type secretKeyRequirement struct {
	name        string
	optional    bool
	requireUTF8 bool
}

// RunReferencedSecretsCheck verifies every Secret named by the CR without exposing Secret values.
func RunReferencedSecretsCheck(ctx context.Context, spec *apiv2.WeightsAndBiasesSpec, env Env) Result {
	if env.Reader == nil {
		return NewResult(ReferencedSecretsCheck, OutcomeSkipped, "cluster reads are not available")
	}

	references := collectSecretReferences(spec)
	if len(references) == 0 {
		return NewResult(ReferencedSecretsCheck, OutcomePass, "the CR contains no Secret references")
	}

	problems, unreadable, secretCount := validateSecretReferences(ctx, env, references)
	if len(problems) > 0 {
		message := "invalid Secret references: " + strings.Join(problems, "; ")
		if len(unreadable) > 0 {
			message += "; could not verify: " + strings.Join(unreadable, "; ")
		}
		return NewResult(ReferencedSecretsCheck, OutcomeFail, message)
	}
	if len(unreadable) > 0 {
		return NewResult(ReferencedSecretsCheck, OutcomeUnknown,
			"could not verify Secret references: "+strings.Join(unreadable, "; "))
	}
	return NewResult(ReferencedSecretsCheck, OutcomePass,
		fmt.Sprintf("verified %d Secret reference(s) across %d Secret(s)", len(references), secretCount))
}

func collectSecretReferences(spec *apiv2.WeightsAndBiasesSpec) []secretReference {
	if spec == nil {
		return nil
	}

	var references []secretReference
	includeTLSSecrets := spec.Networking.TLS == nil || spec.Networking.TLS.CertManager == nil
	walkSecretReferences(reflect.ValueOf(*spec), "spec", includeTLSSecrets, &references)

	for i, ref := range spec.Global.ImagePullSecrets {
		references = append(references, secretReference{
			path: fmt.Sprintf("spec.global.imagePullSecrets[%d]", i),
			name: ref.Name,
			keys: []secretKeyRequirement{{name: corev1.DockerConfigJsonKey}},
		})
	}
	if includeTLSSecrets && spec.Networking.TLS != nil && spec.Networking.TLS.SecretName != "" {
		references = append(references, tlsSecretReference(
			"spec.networking.tls.secretName", "", spec.Networking.TLS.SecretName))
	}

	sort.Slice(references, func(i, j int) bool {
		if references[i].path != references[j].path {
			return references[i].path < references[j].path
		}
		if references[i].namespace != references[j].namespace {
			return references[i].namespace < references[j].namespace
		}
		return references[i].name < references[j].name
	})
	return references
}

func walkSecretReferences(value reflect.Value, path string, includeTLSSecrets bool, references *[]secretReference) {
	for value.IsValid() && (value.Kind() == reflect.Pointer || value.Kind() == reflect.Interface) {
		if value.IsNil() {
			return
		}
		value = value.Elem()
	}
	if !value.IsValid() || !value.CanInterface() {
		return
	}

	switch value.Type() {
	case valueOrSecretType:
		valueOrSecret := value.Interface().(apiv2.ValueOrSecret)
		if selector := valueOrSecret.SecretKeyRef(); selector != nil {
			*references = append(*references, selectorSecretReference(path, *selector))
		}
		return
	case envVarType:
		envVar := value.Interface().(corev1.EnvVar)
		if envVar.ValueFrom != nil && envVar.ValueFrom.SecretKeyRef != nil {
			*references = append(*references,
				selectorSecretReference(path+".valueFrom.secretKeyRef", *envVar.ValueFrom.SecretKeyRef))
		}
		return
	case secretKeySelectorType:
		*references = append(*references,
			selectorSecretReference(path, value.Interface().(corev1.SecretKeySelector)))
		return
	case gatewaySecretRefType:
		if includeTLSSecrets {
			ref := value.Interface().(apiv2.SecretRef)
			*references = append(*references, tlsSecretReference(path, ref.Namespace, ref.Name))
		}
		return
	}

	switch value.Kind() {
	case reflect.Struct:
		valueType := value.Type()
		for i := 0; i < value.NumField(); i++ {
			field := valueType.Field(i)
			if field.PkgPath != "" {
				continue
			}
			name, inline, skip := jsonFieldName(field)
			if skip {
				continue
			}
			childPath := path
			if !inline {
				childPath = joinSecretPath(path, name)
			}
			walkSecretReferences(value.Field(i), childPath, includeTLSSecrets, references)
		}
	case reflect.Map:
		if value.Type().Key().Kind() != reflect.String {
			return
		}
		keys := value.MapKeys()
		sort.Slice(keys, func(i, j int) bool { return keys[i].String() < keys[j].String() })
		for _, key := range keys {
			walkSecretReferences(value.MapIndex(key), joinSecretPath(path, key.String()), includeTLSSecrets, references)
		}
	case reflect.Slice, reflect.Array:
		for i := 0; i < value.Len(); i++ {
			walkSecretReferences(value.Index(i), fmt.Sprintf("%s[%d]", path, i), includeTLSSecrets, references)
		}
	}
}

func jsonFieldName(field reflect.StructField) (name string, inline, skip bool) {
	parts := strings.Split(field.Tag.Get("json"), ",")
	if parts[0] == "-" {
		return "", false, true
	}
	name = parts[0]
	if name == "" {
		name = field.Name
	}
	for _, option := range parts[1:] {
		if option == "inline" {
			return name, true, false
		}
	}
	return name, false, false
}

func joinSecretPath(path, field string) string {
	if path == "" {
		return field
	}
	return path + "." + field
}

func selectorSecretReference(path string, selector corev1.SecretKeySelector) secretReference {
	return secretReference{
		path: path,
		name: selector.Name,
		keys: []secretKeyRequirement{{
			name:        selector.Key,
			optional:    selector.Optional != nil && *selector.Optional,
			requireUTF8: true,
		}},
	}
}

func tlsSecretReference(path, namespace, name string) secretReference {
	return secretReference{
		path:      path,
		namespace: namespace,
		name:      name,
		keys: []secretKeyRequirement{
			{name: corev1.TLSCertKey},
			{name: corev1.TLSPrivateKeyKey},
		},
	}
}

type secretRead struct {
	secret *corev1.Secret
	err    error
}

func validateSecretReferences(ctx context.Context, env Env, references []secretReference) (problems, unreadable []string, secretCount int) {
	reads := map[types.NamespacedName]secretRead{}
	for _, ref := range references {
		namespace := ref.namespace
		if namespace == "" {
			namespace = env.Namespace
		}
		switch {
		case ref.name == "":
			problems = append(problems, fmt.Sprintf("%s does not name a Secret", ref.path))
			continue
		case namespace == "":
			problems = append(problems, fmt.Sprintf("%s references Secret %q but the CR has no namespace", ref.path, ref.name))
			continue
		}

		name := types.NamespacedName{Namespace: namespace, Name: ref.name}
		read, ok := reads[name]
		if !ok {
			secret := &corev1.Secret{}
			read = secretRead{secret: secret, err: env.Reader.Get(ctx, name, secret)}
			reads[name] = read
		}
		if read.err != nil {
			if apierrors.IsNotFound(read.err) {
				problems = append(problems,
					fmt.Sprintf("%s references missing Secret %s", ref.path, name.String()))
			} else {
				unreadable = append(unreadable,
					fmt.Sprintf("read Secret %s for %s: %v", name.String(), ref.path, read.err))
			}
			continue
		}

		for _, key := range ref.keys {
			if key.name == "" {
				problems = append(problems,
					fmt.Sprintf("%s does not specify a key in Secret %s", ref.path, name.String()))
				continue
			}
			value, exists := read.secret.Data[key.name]
			if !exists {
				if !key.optional {
					problems = append(problems,
						fmt.Sprintf("Secret %s has no key %q required by %s", name.String(), key.name, ref.path))
				}
				continue
			}
			if key.requireUTF8 && !utf8.Valid(value) {
				problems = append(problems,
					fmt.Sprintf("Secret %s key %q used by %s is not valid UTF-8", name.String(), key.name, ref.path))
			}
		}
	}

	return uniqueSorted(problems), uniqueSorted(unreadable), len(reads)
}

func uniqueSorted(values []string) []string {
	sort.Strings(values)
	return slices.Compact(values)
}
