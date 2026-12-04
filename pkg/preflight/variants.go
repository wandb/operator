package preflight

import (
	"context"
	"fmt"
)

// VariantGroup identifies a set of mutually exclusive configuration paths.
type VariantGroup string

// VariantName identifies one configuration path within a VariantGroup.
type VariantName string

// CheckVariant associates a check with one mutually exclusive configuration path. Multiple checks may share the
// same group and name when they validate different aspects or vantage points of the same selected path.
type CheckVariant struct {
	Group VariantGroup
	Name  VariantName
}

// Shared variant groups and names live here so independently developed checks cannot drift on string identifiers.
const (
	VariantGroupMySQLBackend                    VariantGroup = "mysqlBackend"
	VariantGroupRedisBackend                    VariantGroup = "redisBackend"
	VariantGroupObjectStoreBackend              VariantGroup = "objectStoreBackend"
	VariantGroupClickHouseBackend               VariantGroup = "clickHouseBackend"
	VariantGroupNetworking                      VariantGroup = "networking"
	VariantGroupNetworkingTLS                   VariantGroup = "networkingTLS"
	VariantGroupWandbServiceAccount             VariantGroup = "wandbServiceAccount"
	VariantGroupManagedClickHouseServiceAccount VariantGroup = "managedClickHouseServiceAccount"
	VariantGroupManagedKafkaServiceAccount      VariantGroup = "managedKafkaServiceAccount"
	VariantGroupTelemetry                       VariantGroup = "telemetry"
	VariantGroupEmail                           VariantGroup = "email"
)

const (
	VariantMySQLManaged  VariantName = "managed"
	VariantMySQLExternal VariantName = "external"

	VariantRedisExternal          VariantName = "external"
	VariantRedisManagedStandalone VariantName = "managedStandalone"
	VariantRedisManagedSentinel   VariantName = "managedSentinel"

	VariantObjectStoreManaged       VariantName = "managed"
	VariantObjectStoreExternalS3    VariantName = "externalS3"
	VariantObjectStoreExternalGCS   VariantName = "externalGCS"
	VariantObjectStoreExternalAzure VariantName = "externalAzure"

	VariantClickHouseManaged               VariantName = "managed"
	VariantClickHouseExternalNonReplicated VariantName = "externalNonReplicated"
	VariantClickHouseExternalReplicated    VariantName = "externalReplicated"

	VariantNetworkingNone            VariantName = "none"
	VariantNetworkingManagedIngress  VariantName = "managedIngress"
	VariantNetworkingExistingIngress VariantName = "existingIngress"
	VariantNetworkingManagedGateway  VariantName = "managedGateway"
	VariantNetworkingExistingGateway VariantName = "existingGateway"

	VariantNetworkingTLSDisabled                 VariantName = "disabled"
	VariantNetworkingTLSExistingSecret           VariantName = "existingSecret"
	VariantNetworkingTLSCertManagerIssuer        VariantName = "certManagerIssuer"
	VariantNetworkingTLSCertManagerClusterIssuer VariantName = "certManagerClusterIssuer"

	VariantServiceAccountCreated  VariantName = "created"
	VariantServiceAccountExisting VariantName = "existing"

	VariantTelemetryOff         VariantName = "off"
	VariantTelemetryForwardHTTP VariantName = "forwardHTTP"
	VariantTelemetryForwardGRPC VariantName = "forwardGRPC"
	VariantTelemetryFull        VariantName = "full"

	VariantEmailSink VariantName = "sink"
	VariantEmailSMTP VariantName = "smtp"
)

// typedVariantCheck adapts a typed check like typedCheck, and skips its run function when the variant is not
// selected. The selector must inspect only the decoded CR field, so local and in-cluster checks make the same
// applicability decision. Invalid or ambiguous configuration belongs in a separate selection check; it must not be
// represented with Covers or DependsOn.
func typedVariantCheck[T any](
	name, crField string,
	checkType CheckType,
	reqs []ResourceReq,
	variant CheckVariant,
	selected func(*T) bool,
	run func(context.Context, *T, Env) Result,
) Check {
	check := typedCheck(name, crField, checkType, reqs, func(ctx context.Context, spec *T, env Env) Result {
		if selected == nil {
			return Result{Check: name, Outcome: OutcomeUnknown, Message: "variant selector is not configured"}
		}
		if !selected(spec) {
			return Result{
				Check:   name,
				Outcome: OutcomeSkipped,
				Message: fmt.Sprintf("variant %q is not selected for group %q", variant.Name, variant.Group),
			}
		}
		return run(ctx, spec, env)
	})
	check.Variant = &variant
	return check
}
