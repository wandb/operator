package common

import (
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
)

// SetInstanceController replaces the renderer's installation reference on new
// in-memory manifests. Adopting live objects requires a separate UID check.
func SetInstanceController(owner client.Object, scheme *runtime.Scheme, desired ...client.Object) error {
	for _, obj := range desired {
		if IsNil(obj) {
			continue
		}
		obj.SetOwnerReferences(nil)
		if err := controllerutil.SetControllerReference(owner, obj, scheme); err != nil {
			return err
		}
	}
	return nil
}
