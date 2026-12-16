package reconciler

import (
	"fmt"
	"strconv"
	"strings"

	mococonstants "github.com/cybozu-go/moco/pkg/constants"
	v2 "github.com/wandb/operator/api/v2"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/utils/ptr"
)

// For a claim without a recorded UID or provider owner, the template name
// alone cannot distinguish a beta volume from a future scale-out collision.
func mysqlTemplateClaim(db *v2.MySQLInstance, sts *appsv1.StatefulSet, pvc *corev1.PersistentVolumeClaim) (bool, error) {
	ordinal, err := strconv.ParseInt(pvc.Name[strings.LastIndexByte(pvc.Name, '-')+1:], 10, 32)
	if err != nil || ordinal >= int64(ptr.Deref(sts.Spec.Replicas, 1)) {
		return false, nil
	}
	selector := sts.Spec.Selector
	match, err := metav1.LabelSelectorAsSelector(selector)
	if err != nil || selector == nil || selector.MatchLabels[mococonstants.LabelAppName] != mococonstants.AppNameMySQL ||
		selector.MatchLabels[mococonstants.LabelAppInstance] != db.Name ||
		selector.MatchLabels[mococonstants.LabelAppCreatedBy] != mococonstants.AppCreator ||
		!match.Matches(labels.Set(pvc.Labels)) {
		return false, fmt.Errorf("cannot verify MySQL claim %s against StatefulSet %s", pvc.Name, sts.Name)
	}
	return true, nil
}
