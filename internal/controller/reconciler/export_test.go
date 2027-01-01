package reconciler

// Exercise migration with the real admission handlers without importing the
// webhook package into reconciler, which the webhook itself depends on.
var (
	ReconcileStoreAndBroker  = reconcileStoreAndBroker
	ServiceFixture           = serviceFixture
	MigrateLegacyAnnotations = migrateLegacyAnnotations
)
