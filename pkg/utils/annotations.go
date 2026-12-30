package utils

import (
	"maps"

	"github.com/six-group/haproxy-operator/apis/proxy/v1alpha1"
)

func GetPodAnnotations(instance *v1alpha1.Instance) map[string]string {
	r := make(map[string]string, len(instance.Spec.Annotations))
	maps.Copy(r, instance.Spec.Annotations)
	return r
}
