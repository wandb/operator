/*
Copyright 2025.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package v1

import (
	"testing"

	"github.com/stretchr/testify/require"

	appsv2 "github.com/wandb/operator/api/v2"
)

func TestConvertRoundTripPreservesClickHouseHTTPScheme(t *testing.T) {
	tests := []struct {
		name   string
		scheme appsv2.ValueOrSecret
	}{
		{name: "literal", scheme: appsv2.ValueOrSecret{Value: "https"}},
		{name: "Secret reference", scheme: appsv2.ValueFromSecret("clickhouse", "http-scheme", false)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			firstV2 := convertedV1ClickHouse(t, legacyClickHouseHTTPValues())
			firstV2.Spec.ClickHouse[appsv2.DefaultInstanceName].ExternalClickHouse.HTTPScheme = tt.scheme

			spoke := &WeightsAndBiases{}
			require.NoError(t, spoke.ConvertFrom(firstV2))
			require.Contains(t, spoke.Annotations, V2RoundTripAnnotation)

			secondV2 := &appsv2.WeightsAndBiases{}
			require.NoError(t, spoke.ConvertTo(secondV2))
			conn := secondV2.Spec.ClickHouse[appsv2.DefaultInstanceName].ExternalClickHouse
			require.NotNil(t, conn)
			require.Equal(t, tt.scheme, conn.HTTPScheme)
			require.NotContains(t, secondV2.Annotations, V2RoundTripAnnotation)
		})
	}
}

func TestConvertRoundTripPreservesClickHouseHTTPSchemeWithActiveValues(t *testing.T) {
	values := legacyClickHouseHTTPValues()
	firstV2 := convertedV1ClickHouse(t, values)
	want := appsv2.ValueFromSecret("clickhouse", "http-scheme", false)
	firstV2.Spec.ClickHouse[appsv2.DefaultInstanceName].ExternalClickHouse.HTTPScheme = want

	spoke := &WeightsAndBiases{}
	require.NoError(t, spoke.ConvertFrom(firstV2))
	withConversionReader(t, activeSpecSecret(t, spoke.Namespace, spoke.Name, values))

	secondV2 := &appsv2.WeightsAndBiases{}
	require.NoError(t, spoke.ConvertTo(secondV2))
	conn := secondV2.Spec.ClickHouse[appsv2.DefaultInstanceName].ExternalClickHouse
	require.NotNil(t, conn)
	require.Equal(t, want, conn.HTTPScheme)
}

func convertedV1ClickHouse(t *testing.T, values map[string]interface{}) *appsv2.WeightsAndBiases {
	t.Helper()
	dst := &appsv2.WeightsAndBiases{}
	require.NoError(t, newV1(values).ConvertTo(dst))
	require.NotNil(t, dst.Spec.ClickHouse[appsv2.DefaultInstanceName].ExternalClickHouse)
	return dst
}

func legacyClickHouseHTTPValues() map[string]interface{} {
	return map[string]interface{}{
		"global": map[string]interface{}{
			"clickhouse": map[string]interface{}{
				"host": map[string]interface{}{
					"valueFrom": map[string]interface{}{
						"secretKeyRef": map[string]interface{}{
							"name": "clickhouse",
							"key":  "host",
						},
					},
				},
			},
		},
	}
}
