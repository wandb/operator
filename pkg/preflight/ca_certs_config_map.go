package preflight

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
)

// RunCACertsConfigMapCheck verifies that the configured namespaced ConfigMap contains usable CA bundles.
func RunCACertsConfigMapCheck(ctx context.Context, configMapName *string, env Env) Result {
	if configMapName == nil || *configMapName == "" {
		return NewResult(CACertsConfigMapCheck, OutcomePass, "no CA certificate ConfigMap is configured")
	}
	if strings.TrimSpace(*configMapName) != *configMapName {
		return NewResult(CACertsConfigMapCheck, OutcomeFail,
			"spec.global.caCertsConfigMap must not contain leading or trailing whitespace")
	}
	if env.Reader == nil {
		return NewResult(CACertsConfigMapCheck, OutcomeSkipped, "cluster reads are not available")
	}
	if env.Namespace == "" {
		return NewResult(CACertsConfigMapCheck, OutcomeFail,
			"spec.global.caCertsConfigMap is configured but the CR has no namespace")
	}

	name := types.NamespacedName{Namespace: env.Namespace, Name: *configMapName}
	configMap := &corev1.ConfigMap{}
	if err := env.Reader.Get(ctx, name, configMap); err != nil {
		if apierrors.IsNotFound(err) {
			return NewResult(CACertsConfigMapCheck, OutcomeFail,
				fmt.Sprintf("spec.global.caCertsConfigMap references missing ConfigMap %s", name.String()))
		}
		return NewResult(CACertsConfigMapCheck, OutcomeUnknown,
			fmt.Sprintf("read ConfigMap %s: %v", name.String(), err))
	}

	entries := configMapCAEntries(configMap)
	if len(entries) == 0 {
		return NewResult(CACertsConfigMapCheck, OutcomeFail,
			fmt.Sprintf("ConfigMap %s contains no CA certificate entries", name.String()))
	}

	now := time.Now()
	total := 0
	var problems, notes []string
	for _, entry := range entries {
		if !strings.HasSuffix(entry.key, ".crt") {
			problems = append(problems, fmt.Sprintf("key %q does not end in .crt and will not be discovered", entry.key))
		}

		valid, outOfDate, problem := checkCABundle(entry.value, now)
		total += valid
		if problem != "" {
			problems = append(problems, fmt.Sprintf("key %q %s", entry.key, problem))
		}
		for _, note := range outOfDate {
			notes = append(notes, fmt.Sprintf("key %q %s", entry.key, note))
		}
	}

	if len(problems) > 0 {
		return NewResult(CACertsConfigMapCheck, OutcomeFail,
			fmt.Sprintf("invalid CA certificate ConfigMap %s: %s", name.String(), strings.Join(problems, "; ")))
	}

	message := fmt.Sprintf("verified %d currently valid CA certificate(s) in %d ConfigMap entry(s)", total, len(entries))
	if len(notes) > 0 {
		message += "; ignored: " + strings.Join(notes, "; ")
	}
	return NewResult(CACertsConfigMapCheck, OutcomePass, message)
}

type configMapCAEntry struct {
	key   string
	value string
}

func configMapCAEntries(configMap *corev1.ConfigMap) []configMapCAEntry {
	entries := make([]configMapCAEntry, 0, len(configMap.Data)+len(configMap.BinaryData))
	for key, value := range configMap.Data {
		entries = append(entries, configMapCAEntry{key: key, value: value})
	}
	for key, value := range configMap.BinaryData {
		entries = append(entries, configMapCAEntry{key: key, value: string(value)})
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].key < entries[j].key })
	return entries
}
