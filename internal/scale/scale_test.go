package scale

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	autoscalingv1 "k8s.io/api/autoscaling/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/client-go/rest"
)

// api is the part of a Kubernetes API server that matters here: one Deployment's
// scale, with the check of the resource version.
type api struct {
	t        *testing.T
	replicas int32
	version  string
}

func (a *api) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/apis/apps/v1/namespaces/shop/deployments/web/scale" {
		a.t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
	}
	w.Header().Set("Content-Type", "application/json")
	if r.Method == http.MethodPut {
		var update autoscalingv1.Scale
		if err := json.NewDecoder(r.Body).Decode(&update); err != nil {
			a.t.Error(err)
		}
		if update.ResourceVersion != a.version {
			w.WriteHeader(http.StatusConflict)
			_ = json.NewEncoder(w).Encode(apierrors.NewConflict(autoscalingv1.Resource("scale"), "web", nil).Status())
			return
		}
		a.replicas = update.Spec.Replicas
	}
	_ = json.NewEncoder(w).Encode(autoscalingv1.Scale{
		APIVersion: "autoscaling/v1", Kind: "Scale",
		Name: "web", Namespace: "shop", ResourceVersion: a.version,
		Spec: autoscalingv1.ScaleSpec{Replicas: a.replicas},
	})
}

func TestGetAndSet(t *testing.T) {
	fake := &api{t: t, replicas: 3, version: "7"}
	server := httptest.NewServer(fake)
	defer server.Close()
	config := &rest.Config{Host: server.URL, ContentType: "application/json"}
	web, err := New(config, "shop", "web")
	if err != nil {
		t.Fatal(err)
	}

	before, err := web.Get(t.Context())
	if err != nil || before.Replicas != 3 {
		t.Fatalf("got %d replicas, %v, want 3", before.Replicas, err)
	}
	if err := web.Set(t.Context(), before, 5); err != nil || fake.replicas != 5 {
		t.Fatalf("got %d replicas, %v, want 5", fake.replicas, err)
	}

	fake.version = "8" // somebody else changes the Deployment
	if err := web.Set(t.Context(), before, 9); !apierrors.IsConflict(err) {
		t.Errorf("got %v, want a conflict", err)
	}
	if fake.replicas != 5 {
		t.Errorf("a conflict changed the count to %d", fake.replicas)
	}
}
