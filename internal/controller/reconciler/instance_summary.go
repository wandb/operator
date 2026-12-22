package reconciler

import (
	"strings"

	v2 "github.com/wandb/operator/api/v2"
)

// Kind/key is an internal index. Only the per-service summary is persisted.
func summaryGroup(w *v2.WeightsAndBiases, kind string) *map[string]v2.InstanceSummary {
	switch kind {
	case "MySQLInstance":
		return &w.Status.MySQLStatus
	case "RedisInstance":
		return &w.Status.RedisStatus
	case "ObjectStoreInstance":
		return &w.Status.ObjectStoreStatus
	case "ClickHouseInstance":
		return &w.Status.ClickHouseStatus
	default:
		panic("unknown instance kind " + kind)
	}
}

// InstanceSummaries preserves the singleton shape of spec.kafka and status.kafkaStatus.
func InstanceSummaries(w *v2.WeightsAndBiases, kind string) map[string]v2.InstanceSummary {
	if kind == "BufstreamInstance" {
		if w.Status.KafkaStatus == nil {
			return nil
		}
		return map[string]v2.InstanceSummary{v2.DefaultInstanceName: *w.Status.KafkaStatus}
	}
	return *summaryGroup(w, kind)
}

func summaryFor(w *v2.WeightsAndBiases, id string) v2.InstanceSummary {
	kind, key, _ := strings.Cut(id, "/")
	return InstanceSummaries(w, kind)[key]
}

func setSummary(w *v2.WeightsAndBiases, id string, s v2.InstanceSummary) {
	kind, key, _ := strings.Cut(id, "/")
	if kind == "BufstreamInstance" {
		w.Status.KafkaStatus = &s
		return
	}
	group := summaryGroup(w, kind)
	if *group == nil {
		*group = map[string]v2.InstanceSummary{}
	}
	(*group)[key] = s
}

func registeredInstances(w *v2.WeightsAndBiases) map[string]v2.InstanceSummary {
	out := map[string]v2.InstanceSummary{}
	for _, kind := range []string{"MySQLInstance", "RedisInstance", "ObjectStoreInstance", "ClickHouseInstance", "BufstreamInstance"} {
		for key, s := range InstanceSummaries(w, kind) {
			if s.Ref != (v2.InstanceReference{}) {
				out[kind+"/"+key] = s
			}
		}
	}
	return out
}
