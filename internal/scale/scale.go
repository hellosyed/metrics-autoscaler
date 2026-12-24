// Package scale reads and changes the replica count of a Deployment through its scale
// subresource. That way the autoscaler needs no right to change anything else about
// the Deployment, such as its image.
package scale

import (
	"context"

	autoscalingv1 "k8s.io/api/autoscaling/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	appsv1 "k8s.io/client-go/kubernetes/typed/apps/v1"
	"k8s.io/client-go/rest"
)

// Deployment is the Deployment to scale.
type Deployment struct {
	name   string
	client appsv1.DeploymentInterface
}

// Scale is the replica count at the time it was read.
type Scale struct {
	Replicas int32
	object   *autoscalingv1.Scale
}

// New returns the Deployment with this name.
func New(config *rest.Config, namespace, name string) (*Deployment, error) {
	client, err := kubernetes.NewForConfig(config)
	if err != nil {
		return nil, err
	}
	return &Deployment{name: name, client: client.AppsV1().Deployments(namespace)}, nil
}

// Get reads the replica count that the Deployment asks for.
func (d *Deployment) Get(ctx context.Context) (Scale, error) {
	object, err := d.client.GetScale(ctx, d.name, metav1.GetOptions{})
	if err != nil {
		return Scale{}, err
	}
	return Scale{Replicas: object.Spec.Replicas, object: object}, nil
}

// Set changes the replica count. The update carries the resource version from Get, so
// it fails if anybody changed the Deployment in between.
func (d *Deployment) Set(ctx context.Context, from Scale, replicas int32) error {
	object := from.object.DeepCopy()
	object.Spec.Replicas = replicas
	_, err := d.client.UpdateScale(ctx, d.name, object, metav1.UpdateOptions{})
	return err
}
